// Package tui is the interactive terminal transport: one inline Bubble Tea
// program, rendered under the terminal's own scrollback.
//
// It is the `silphium chat` branch for a real terminal, over the same core and
// the same wiring as the line mode (internal/transport/cli): the session, the
// compaction, the memory extraction and the tool registry all arrive through
// cli.App. Nothing in internal/core is modified for the TUI to exist.
package tui

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/eomecon/silphium/internal/transport/cli"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// quitWindow is how long "press Ctrl+C again to quit" stays armed.
const quitWindow = 3 * time.Second

// Options is what the caller knows before the program starts.
type Options struct {
	// App is the shared wiring. Its Out must be Writer.
	App *cli.App
	// Writer is the io.Writer handed to App.Out, kept here so the model can
	// switch it between live area and scrollback.
	Writer *Writer
	// Model and Budget feed the status row. Budget 0 hides the token estimate.
	Model  string
	Budget int
	// Session is the session the TUI talks in.
	Session string
	// Farewell settles the session on exit: it deletes a session nobody spoke
	// in and returns the lines that lead back into a real one. It is a function
	// (not a call) because the program only learns it has to say goodbye when
	// the user quits.
	Farewell func(context.Context) []string
}

// runFinishedMsg settles one turn. It carries only the failure: the user line
// was printed when the turn was submitted, and this message prints the answer
// once, which is what keeps a turn to exactly two prints.
type runFinishedMsg struct {
	err error
}

// commandFinishedMsg settles one slash command.
type commandFinishedMsg struct{}

// Model is the single tea.Model of the program. There is deliberately no nested
// Elm loop: the live area, the history block and the approval prompt are
// functions over Model state, the way Crush does it, because nested loops turn
// message routing and focus handling into a knot.
type Model struct {
	app       *cli.App
	w         *Writer
	sessionID string
	model     string
	budget    int

	input textarea.Model
	width int

	// status is what the live status row shows.
	status status
	// spinFrame is the index into taichiFrames. It only advances while a spin
	// tick is in flight, so it stays where it was across an idle stretch.
	spinFrame int
	// spinning is true while a tick chain is in flight. It is what keeps a
	// second chain from starting (two chains interleave and double the frame
	// rate) and what tells Update whether to reschedule after a spinMsg.
	spinning bool

	// running is true from the moment a turn is submitted until it settles.
	running bool
	// cancel cancels the running turn; nil when idle.
	cancel func()
	// runText is everything the run has printed so far, in order.
	runText strings.Builder

	// commandRunning guards the slash-command path: its output goes to
	// scrollback, so a turn may not start while it runs.
	commandRunning bool
	// cmdText buffers command output until whole lines are available.
	cmdText strings.Builder

	// quitArmed is set by the first idle Ctrl+C.
	quitArmed time.Time

	// farewell settles the session on exit. nil means the caller did not ask
	// for it (tests), and quit prints nothing extra.
	farewell func(context.Context) []string
	// quitting empties the live area on the way out, so the farewell lines end
	// the pane instead of a prompt for a program that is already gone.
	quitting bool

	// pending is the stack of dispatch confirmations waiting for an answer.
	pending []*pendingApproval
	// reason is what the user has typed as a refusal reason.
	reason strings.Builder

	// completions is the filtered command list shown when the input starts
	// with "/". completionIndex is the selected row; completionScroll is the
	// first visible row when the list overflows completionMaxVisible.
	completions      []string
	completionIndex  int
	completionScroll int
	showCompletions  bool

	// send is the program's Send, used by the approver from the core's
	// goroutine. Guarded because it is read off the Update goroutine.
	mu   sync.Mutex
	send func(tea.Msg)

	// print puts a block into scrollback. It is a field so tests can count
	// prints without a terminal; the default is tea.Println.
	print func(args ...any) tea.Cmd
}

// inputPrompt is the label on the first line of the input box. It is four
// display columns wide: two Chinese characters plus the space after them.
const inputPrompt = "你> "

// inputPromptWidth is inputPrompt counted in display columns, which is what
// the textarea has to reserve on every line. len("你> ") would be 5 bytes, one
// more than the cells the prompt really takes, and the text on every line
// would sit a column left of where the cursor thinks it is.
var inputPromptWidth = ansi.StringWidth(inputPrompt)

// New builds the program model.
func New(opts Options) *Model {
	in := textarea.New()
	// The textarea draws its Prompt on every line, which turns a Ctrl+J
	// continuation into a second "你> " and makes one message look like two.
	// SetPromptFunc replaces the field: the first line keeps the label, the
	// rest get blanks of the same width so the words line up in one column.
	in.SetPromptFunc(inputPromptWidth, func(info textarea.PromptInfo) string {
		if info.LineNumber == 0 {
			return inputPrompt
		}
		return strings.Repeat(" ", inputPromptWidth)
	})
	in.Placeholder = "输入内容，Enter 发送，Ctrl+J 换行"
	in.ShowLineNumbers = false
	in.CharLimit = 0
	// The real terminal cursor, not the textarea's styled block: an IME
	// candidate window follows the terminal's own cursor, so a virtual one
	// leaves the candidate box behind while the text moves on.
	in.SetVirtualCursor(false)
	// textarea.New() is six rows tall; the live area only pays for what the
	// user actually typed.
	in.SetHeight(1)
	// Enter sends, so the textarea may not also use it for newlines.
	in.KeyMap.InsertNewline = key.NewBinding(key.WithKeys(newlineKeys...), key.WithHelp("ctrl+j", "换行"))
	m := &Model{
		app:       opts.App,
		w:         opts.Writer,
		sessionID: opts.Session,
		model:     opts.Model,
		budget:    opts.Budget,
		input:     in,
		width:     80,
		status:    statusIdle,
		print:     tea.Println,
		farewell:  opts.Farewell,
	}
	m.resize(80)
	return m
}

// Init focuses the input box and starts the cursor blink.
func (m *Model) Init() tea.Cmd { return m.input.Focus() }

// Update routes every message. Only this method touches state; all IO rides on
// commands, which is why a slow model call never blocks a keystroke.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.resize(msg.Width)
		return m, nil

	case spinMsg:
		// The chain lives here: every frame either schedules the next one or
		// stops. Stopping on idle is the whole point — an unconditional
		// reschedule would keep the process waking up for a row that is not
		// moving.
		m.spinning = false
		if !m.status.spinning() {
			return m, nil
		}
		m.spinFrame = (m.spinFrame + 1) % len(taichiFrames)
		m.spinning = true
		return m, tickSpin()

	case streamFlushMsg:
		return m, m.appendStream(msg.text)

	case printFlushMsg:
		m.cmdText.WriteString(msg.text)
		return m, m.printWholeLines("")

	case runFinishedMsg:
		return m, m.settle(msg)

	case commandFinishedMsg:
		cmd := m.printWholeLines("final")
		m.commandRunning = false
		m.status = statusIdle
		if m.w != nil {
			m.w.Scrollback(false)
		}
		return m, cmd

	case ApprovalRequest:
		// Queue and redraw only. Waiting for the answer here would block the
		// very goroutine that has to deliver it.
		m.pushApproval(msg)
		return m, m.startSpin()

	case tea.KeyPressMsg:
		// A pending dispatch owns the keys: y, n, or a typed reason then Enter.
		if m.handleApprovalKey(msg) {
			return m, nil
		}
		// The completion popup owns the keys while it is showing: arrows
		// navigate, Tab/Enter accept, Esc closes. Only then does the key
		// fall through to the textarea.
		if m.showCompletions {
			switch msg.String() {
			case "up":
				if m.completionIndex > 0 {
					m.completionIndex--
				}
				return m, nil
			case "down":
				if m.completionIndex < len(m.completions)-1 {
					m.completionIndex++
				}
				return m, nil
			case "tab", keySend:
				m.acceptCompletion()
				return m, nil
			case "esc":
				m.closeCompletions()
				return m, nil
			}
		}
		switch msg.String() {
		case keyInterrupt:
			return m, m.interrupt()
		case keyQuit:
			// Ctrl+D is also "delete character forward" in the textarea, so it
			// only quits from an empty input box.
			if strings.TrimSpace(m.input.Value()) == "" {
				return m, m.quit()
			}
		case keySend:
			return m, m.submit()
		}
	}

	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	m.syncInputHeight()
	m.updateCompletions()
	return m, cmd
}

// syncInputHeight grows the box with the message being typed, up to
// maxInputRows, and shrinks it back. A fixed height would leave empty "你> "
// lines in the live area on every frame.
func (m *Model) syncInputHeight() {
	rows := strings.Count(m.input.Value(), "\n") + 1
	if rows > maxInputRows {
		rows = maxInputRows
	}
	if rows != m.input.Height() {
		m.input.SetHeight(rows)
	}
}

// maxInputRows bounds the input box: past this the text scrolls inside it.
const maxInputRows = 6

// View is the live area only: the terminal keeps what was already printed, so a
// frame never clears the screen. AltScreen is never set.
func (m *Model) View() tea.View {
	if m.quitting {
		return tea.NewView("")
	}
	v := tea.NewView(m.liveView())
	// The terminal draws this cursor for real, and an IME candidate window
	// anchors to it, so it has to move with the typed text. The textarea
	// reports it inside its own box; the live area's head sits above that.
	// Cursor() is nil while the input box is blurred, which is the right
	// answer: a frame with no focus has nothing to put a cursor on.
	if cur := m.input.Cursor(); cur != nil {
		cur.Y += m.linesAboveInput()
		v.Cursor = cur
	}
	return v
}

// resize widens the input box to the terminal.
func (m *Model) resize(width int) {
	if width <= 0 {
		return
	}
	m.width = width
	m.input.SetWidth(width)
}

// SetHeader fills the status row facts that exist only after the model wiring
// is built: which model answers, and the token budget in force.
func (m *Model) SetHeader(model string, budget int) {
	m.model, m.budget = model, budget
}

// startSpin begins the frame chain unless one is already running or the row is
// idle. Every transition into an animating state goes through it, which is what
// makes the spinner start on the first frame of work instead of on the first
// frame after it.
func (m *Model) startSpin() tea.Cmd {
	if m.spinning || !m.status.spinning() {
		return nil
	}
	m.spinning = true
	return tickSpin()
}

// setStatus moves the row and starts the spin when the new state animates.
func (m *Model) setStatus(s status) tea.Cmd {
	m.status = s
	return m.startSpin()
}

// appendStream records one flushed chunk and moves the status word with it.
func (m *Model) appendStream(text string) tea.Cmd {
	if text == "" {
		return nil
	}
	m.runText.WriteString(text)
	if m.status == statusApproval {
		return nil // a pending confirmation outranks what the run is doing
	}
	if isToolLine(text) {
		return m.setStatus(statusTool)
	}
	if hasVisibleText(text) {
		return m.setStatus(statusThinking)
	}
	return nil
}

// submit sends the input box: a slash command, /exit, or a turn.
func (m *Model) submit() tea.Cmd {
	text := strings.TrimSpace(m.input.Value())
	if text == "" {
		return nil
	}
	if m.commandRunning || m.running {
		// One thing at a time: the writer has a single destination, and a
		// second run would interleave two answers in one live area. The text
		// stays in the box and the user is told, so nothing is lost silently.
		return m.print(dimStyle.Render("这一轮还没结束，这条没有发出；等它结束后再回车。"))
	}
	m.closeCompletions()
	m.input.Reset()
	m.syncInputHeight()
	// Echo the line into scrollback before anything else starts. Waiting for
	// the turn to settle would hide what was sent for as long as the model
	// takes, which on a slow or stuck model is exactly when the user needs to
	// see it. Sequence (not Batch) keeps the echo ordered ahead of the work.
	echo := m.print(userLine(text))
	switch {
	case text == "/exit" || text == "/quit":
		return tea.Sequence(echo, m.quit())
	case strings.HasPrefix(text, "/"):
		return tea.Sequence(echo, m.runCommand(text))
	default:
		return tea.Sequence(echo, m.runTurn(text))
	}
}

// runTurn starts one exchange through cli.App.Turn.
//
// The work happens in the command goroutine, so Update stays free to take keys,
// including the Ctrl+C that cancels this very turn. Flush runs before the
// settling message so the last bytes of the answer reach the live area first.
func (m *Model) runTurn(text string) tea.Cmd {
	app, w, session := m.app, m.w, m.sessionID
	ctx, cancel := context.WithCancel(context.Background())
	m.running = true
	m.cancel = cancel
	m.runText.Reset()
	m.status = statusThinking
	if w != nil {
		w.Scrollback(false)
	}
	return tea.Batch(m.startSpin(), func() tea.Msg {
		err := app.Turn(ctx, session, text)
		if w != nil {
			w.Flush()
		}
		cancel()
		return runFinishedMsg{err: err}
	})
}

// settle commits a finished turn's answer to scrollback, once. The user line is
// already there: submit echoed it when Enter was pressed.
func (m *Model) settle(msg runFinishedMsg) tea.Cmd {
	m.running = false
	m.cancel = nil
	m.status = statusIdle

	block := answerBlock{body: m.runText.String()}
	if msg.err != nil {
		block.err = msg.err.Error()
	}
	m.runText.Reset()
	if !block.visible() {
		return nil
	}
	return m.print(block.render())
}

// runCommand runs one slash command. Its output is printed line by line above
// the live area, so it reads like the rest of the scrollback.
func (m *Model) runCommand(line string) tea.Cmd {
	app, w := m.app, m.w
	m.commandRunning = true
	m.cmdText.Reset()
	if strings.HasPrefix(line, "/compact") {
		m.status = statusCompacting
	} else {
		m.status = statusThinking
	}
	if w != nil {
		w.Scrollback(true)
	}
	return tea.Batch(m.startSpin(), func() tea.Msg {
		app.Command(context.Background(), line)
		if w != nil {
			w.Flush()
		}
		return commandFinishedMsg{}
	})
}

// printWholeLines prints the complete lines buffered from command output and
// keeps the unfinished remainder, so a chunk boundary never splits a line.
func (m *Model) printWholeLines(mode string) tea.Cmd {
	buffered := m.cmdText.String()
	if buffered == "" {
		return nil
	}
	var lines []string
	if mode == "final" {
		lines = strings.Split(strings.TrimRight(buffered, "\n"), "\n")
		m.cmdText.Reset()
	} else {
		last := strings.LastIndex(buffered, "\n")
		if last < 0 {
			return nil // nothing complete yet
		}
		lines = strings.Split(buffered[:last], "\n")
		m.cmdText.Reset()
		m.cmdText.WriteString(buffered[last+1:])
	}
	cmds := make([]tea.Cmd, 0, len(lines))
	for _, line := range lines {
		cmds = append(cmds, m.print(line))
	}
	return tea.Batch(cmds...)
}

// interrupt is Ctrl+C. While a turn runs it cancels that run and leaves the
// program alive (the half reply is stored as interrupted, exactly like the CLI).
// When idle it arms the quit hint; a second press within quitWindow quits.
func (m *Model) interrupt() tea.Cmd {
	if m.running {
		if m.cancel != nil {
			m.cancel()
		}
		return nil
	}
	if m.quitArmed.IsZero() || time.Since(m.quitArmed) > quitWindow {
		m.quitArmed = time.Now()
		return nil
	}
	return m.quit()
}

// quit leaves, telling the user about anything still in the input box: an
// unsent message that vanishes without a word reads as if it had been sent.
// It also settles the session: the farewell lines go into scrollback, so the
// command that reopens this conversation survives the program that printed it.
func (m *Model) quit() tea.Cmd {
	m.quitting = true
	cmds := make([]tea.Cmd, 0, 4)
	if strings.TrimSpace(m.input.Value()) != "" {
		cmds = append(cmds, m.print(dimStyle.Render("输入框里的内容已丢弃，未发送。")))
	}
	if m.farewell != nil {
		// Background: quit is the last thing this program does, and a cancelled
		// session context must not cost the delete or the hint.
		for _, line := range m.farewell(context.Background()) {
			cmds = append(cmds, m.print(line))
		}
	}
	cmds = append(cmds, tea.Quit)
	return tea.Sequence(cmds...)
}
