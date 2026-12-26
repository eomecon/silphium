// Package cli is the terminal transport. It owns every user-facing line and
// every prompt; core and store never write to stdout.
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/eomecon/silphium/internal/compact"
	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/store"
)

// ErrSchemaMissing means the database is reachable but the schema is not there.
// It is the sentinel for errors.Is; the error actually returned is
// *SchemaMissingError, which also names what is missing and in which database.
var ErrSchemaMissing = errors.New("schema 未应用，先运行 make schema")

// SchemaMissingError is returned when the schema check fails. It keeps the
// status and the connection it was read from, so the message can say both what
// is missing and which endpoint/namespace/database lacks it: a `make schema`
// that wrote to another database otherwise looks exactly like a successful one.
type SchemaMissingError struct {
	Endpoint  string
	Namespace string
	Database  string
	Status    store.SchemaStatus
}

// NewSchemaMissingError pairs a failed status with the connection that produced
// it. cfg is the resolved config, so empty fields never reach the message.
func NewSchemaMissingError(cfg store.Config, status store.SchemaStatus) *SchemaMissingError {
	return &SchemaMissingError{
		Endpoint:  cfg.Endpoint,
		Namespace: cfg.Namespace,
		Database:  cfg.Database,
		Status:    status,
	}
}

// Error renders the shared description: missing items, database, repair command.
func (e *SchemaMissingError) Error() string {
	return e.Status.Describe(e.Endpoint, e.Namespace, e.Database)
}

// Is keeps errors.Is(err, ErrSchemaMissing) true for callers that only care
// that the schema is the problem.
func (e *SchemaMissingError) Is(target error) bool { return target == ErrSchemaMissing }

// ErrInterrupted means the user pressed Ctrl-C. Whoever started the chat maps it
// to a non-zero exit code; the transport has already told the user how to
// resume, so it prints nothing more.
var ErrInterrupted = errors.New("对话已中断")

// DefaultMaxTurns is the fallback replay window, counted in turns: one user line
// or one reply each.
//
// The context is bounded by a token budget (internal/compact,
// SILPHIUM_CONTEXT_BUDGET) and compacted when it overflows. This window matters
// in two places only: echo mode, which has no summarizer, and the last rung of
// the failure ladder, where a summary cannot be stored at all. Down to the turn
// count it is still the old behaviour: exact, cheap, and wrong in general — one
// pasted file weighs as much as fifty short lines — which is why it is no longer
// the default path.
const DefaultMaxTurns = 20

// Store is the slice of store.Store the terminal needs. Keeping it an interface
// lets the CLI be tested without a database and lets a TUI arrive with the same
// wiring.
type Store interface {
	Config() store.Config
	Health(ctx context.Context) error
	Version(ctx context.Context) (string, error)
	SchemaStatus(ctx context.Context) (store.SchemaStatus, error)
	CreateSession(ctx context.Context, title string, path string) (store.Session, error)
	LatestSession(ctx context.Context) (store.Session, error)
	Turns(ctx context.Context, sessionID string) ([]store.Turn, error)
	ContextTurns(ctx context.Context, sessionID string, n int) ([]store.Turn, error)
	// ReplayTurns is the whole replayable session: compaction needs the oldest
	// turns, not the newest N, because they are what a rolling summary absorbs.
	ReplayTurns(ctx context.Context, sessionID string) ([]store.Turn, error)
	AppendTurn(ctx context.Context, sessionID, role, content string, interrupted bool) (store.Turn, error)
	// SetTurnMemories records the memories that were in this turn's prompt, on
	// the turn and on any task_run it dispatched. The set is only known after
	// the core assembled the prompt, hence a separate write.
	SetTurnMemories(ctx context.Context, turnID string, memories []string) error
	// SessionByRef resolves what a human types (id, "session:id", or a unique
	// prefix) to one session.
	SessionByRef(ctx context.Context, ref string) (store.Session, error)
	SetSessionTitle(ctx context.Context, id, title string) error
	// DeleteSession removes a session row. Only a session that never had a
	// turn is deleted: history is append-only.
	DeleteSession(ctx context.Context, id string) error
	// Sessions returns the session list, most recently active first.
	Sessions(ctx context.Context, limit int) ([]store.SessionSummary, error)
}

// Memories is the slice of the memory layer the terminal needs: listing,
// confirmation, retiring, and writing what the extractor proposed. Keeping it an
// interface lets the commands be tested without a database.
type Memories interface {
	Candidates(ctx context.Context, limit int) ([]core.Item, error)
	Adopted(ctx context.Context, limit int) ([]core.Item, error)
	Recall(ctx context.Context, q core.Query) ([]core.Item, error)
	Propose(ctx context.Context, c core.Candidate) (string, error)
	Adopt(ctx context.Context, id string) error
	Drop(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (core.Item, error)
	Edit(ctx context.Context, id, newContent string) (string, error)
	Merge(ctx context.Context, ids []string, mergedContent string) (string, error)
	Forget(ctx context.Context, id string) error
	Restore(ctx context.Context, id string) error
	Pin(ctx context.Context, id string) error
	Unpin(ctx context.Context, id string) error
	StaleSuggest(ctx context.Context, age time.Duration) ([]core.Item, error)
	Tidy(ctx context.Context, ids []string, scope, typ, content string) (string, error)
}

// Merger rewrites a cluster of near-duplicate memories into one statement.
// /mem tidy uses it; nil means no model is configured and merging is skipped.
type Merger interface {
	Merge(ctx context.Context, contents []string, scope, typ string) (string, bool)
}

// Extractor proposes memory candidates for one finished exchange.
type Extractor interface {
	Candidates(ctx context.Context, userText, reply string) []core.Candidate
}

// App wires one store and one core to a terminal.
type App struct {
	Store Store
	Core  core.Core
	In    io.Reader
	Out   io.Writer
	// Memories is nil when the session runs without memory commands.
	Memories Memories
	// Extractor is nil when nothing should be proposed in the background.
	Extractor Extractor
	// Merger rewrites a near-duplicate cluster for /mem tidy. nil (echo mode)
	// leaves tidy as a report only.
	Merger Merger
	// Compactor keeps the context inside the token budget. nil keeps the old
	// behaviour: replay the newest MaxTurns and drop the rest.
	Compactor *compact.Compactor
	// MaxTurns bounds how many past turns are replayed when there is no
	// compactor, and is the last-resort window when a summary cannot be stored.
	MaxTurns int
	// Model and Endpoint are shown in the banner and in failure hints. Both are
	// empty when the core does not call a model (echo).
	Model    string
	Endpoint string

	// DBRunner is the database-backed runner for exec_task. It is nil when
	// tools are not wired (echo mode).
	DBRunner interface {
		SetContext(sessionID, turnID string)
	}
	// Observer receives sanitized model call captures when debug logging is on.
	Observer llm.Observer

	// lines is the session's line source while Chat is running. The dispatch
	// prompt draws from it too, so that piped input reaches both in order.
	lines <-chan string

	// sessionID is the session Chat is running in, so a slash command such as
	// /compact can act on the same conversation.
	sessionID string
	// sessionTitle is the title openSession loaded. It is what decides whether
	// the first user turn may name the session, so the check never costs a
	// second read.
	sessionTitle string
	// sessionPath is the project directory openSession loaded, passed to the
	// core as environment context.
	sessionPath string

	// lastCandidates is the list /memo printed, so /adopt <n> means the row the
	// user just read.
	lastCandidates []core.Item

	// lastVersion is the context version (session.compact_version) the last
	// context assembly or forced compaction returned. M3's SetLastSentVersion
	// writes it after a complete reply; M1 only records it in memory.
	lastVersion int
}

// maxTurns resolves the replay window.
func (a *App) maxTurns() int {
	if a.MaxTurns > 0 {
		return a.MaxTurns
	}
	return DefaultMaxTurns
}

// SessionID returns the session the chat loop is running in. It is empty before
// Chat starts, so callers that need it (the search_turns default) read it lazily
// through this getter rather than capturing the value up front.
func (a *App) SessionID() string { return a.sessionID }

// Turn is the exported wrapper around turn, so another transport (the TUI) can
// run one exchange through the same wiring: user turn written, context and
// summary assembled, core run, assistant turn persisted, memory extracted.
func (a *App) Turn(ctx context.Context, sessionID, text string) error {
	return a.turn(ctx, sessionID, text)
}

// Command is the exported wrapper around command, so another transport can run
// one slash command against the same session and the same App.Out.
func (a *App) Command(ctx context.Context, line string) { a.command(ctx, line) }

// OpenSession is the exported wrapper around openSession, plus the bookkeeping
// the rest of App reads. Turn takes a session ID explicitly, but /compact and
// the search_turns default resolve the current session, so a transport that
// opens its own session (the TUI) has to come through here: otherwise its slash
// commands would act on no session at all.
func (a *App) OpenSession(ctx context.Context, opts ChatOptions) (store.Session, bool, error) {
	session, resumed, err := a.openSession(ctx, opts)
	if err != nil {
		return session, resumed, err
	}
	a.sessionID = session.ID
	a.sessionTitle = session.Title
	a.sessionPath = session.Path
	return session, resumed, nil
}

// Doctor checks connectivity and whether the schema has been applied.
func (a *App) Doctor(ctx context.Context) error {
	cfg := a.Store.Config()
	_, _ = fmt.Fprintf(a.Out, "地址: %s (ns=%s db=%s)\n", cfg.Endpoint, cfg.Namespace, cfg.Database)

	if err := a.Store.Health(ctx); err != nil {
		return fmt.Errorf("数据库未连通: %w", err)
	}
	_, _ = fmt.Fprintln(a.Out, "连通性: OK")

	if version, err := a.Store.Version(ctx); err == nil {
		_, _ = fmt.Fprintf(a.Out, "服务端版本: %s\n", version)
	}

	status, err := a.Store.SchemaStatus(ctx)
	if err != nil {
		return err
	}
	if !status.Ready() {
		// Return the failure instead of also printing it: main renders the error
		// verbatim, so printing here would show the whole block twice. chat
		// returns the same error type, which is why both commands read alike.
		return NewSchemaMissingError(cfg, status)
	}

	_, _ = fmt.Fprintln(a.Out, status.Describe(cfg.Endpoint, cfg.Namespace, cfg.Database))
	return nil
}

// ChatOptions controls how a chat session starts.
type ChatOptions struct {
	Resume bool
	New    bool
	// Session continues a named session instead of starting a new one: a full
	// record id ("session:abc"), the bare id, or a unique prefix.
	Session string
}

// Validate rejects start options that contradict each other. Naming both
// flags is what makes the message actionable: the user typed two.
func (o ChatOptions) Validate() error {
	switch {
	case o.Resume && o.New:
		return errors.New("--resume 和 --new 只能选一个：--resume 续最近一个会话，--new 明确要开新会话")
	case o.Resume && o.Session != "":
		return errors.New("--resume 和 --session 只能选一个：--resume 续最近一个会话，--session 续你指定的那个")
	case o.New && o.Session != "":
		return errors.New("--new 和 --session 只能选一个：--new 要开新会话，--session 要回到已有会话")
	}
	return nil
}

// Chat runs the interactive loop until EOF or /exit.
func (a *App) Chat(ctx context.Context, opts ChatOptions) error {
	if err := opts.Validate(); err != nil {
		return err
	}

	session, resumed, err := a.openSession(ctx, opts)
	if err != nil {
		return err
	}
	a.sessionID = session.ID
	a.sessionTitle = session.Title
	a.sessionPath = session.Path

	if resumed {
		turns, err := a.Store.Turns(ctx, session.ID)
		if err != nil {
			return err
		}
		if len(turns) == 0 {
			_, _ = fmt.Fprintf(a.Out, "续会话 %s「%s」，还没有内容。\n", session.ID, DisplayTitle(session.Title))
		} else {
			_, _ = fmt.Fprintf(a.Out, "续会话 %s「%s」，已存 %d 轮，最近几条：\n",
				session.ID, DisplayTitle(session.Title), len(turns))
			for _, turn := range tail(turns, 6) {
				_, _ = fmt.Fprintf(a.Out, "%s: %s%s\n", roleLabel(turn.Role), ellipsis(turn.Content, 200), interruptedMark(turn))
			}
		}
		a.printSummaryBanner(ctx)
	} else {
		_, _ = fmt.Fprintf(a.Out, "新会话 %s\n", session.ID)
	}
	if a.Model != "" {
		_, _ = fmt.Fprintf(a.Out, "模型: %s @ %s\n", a.Model, a.Endpoint)
	}
	_, _ = fmt.Fprintln(a.Out, "输入内容回车发送，/exit 退出")
	if a.Memories != nil {
		_, _ = fmt.Fprintln(a.Out, memoryUsage)
	}

	// Reading happens on its own goroutine so the prompt can also react to
	// Ctrl-C: a bare scanner.Scan blocks inside the read syscall, which is why
	// interrupting at the prompt used to look like a hung process.
	lines, readErr := a.readLines(ctx)
	a.lines = lines

	for {
		_, _ = fmt.Fprint(a.Out, "你> ")
		select {
		case <-ctx.Done():
			_, _ = fmt.Fprintln(a.Out)
			a.interruptedHint()
			a.printFarewell(ctx)
			return ErrInterrupted

		case line, ok := <-lines:
			if !ok {
				_, _ = fmt.Fprintln(a.Out)
				err := <-readErr
				a.printFarewell(ctx)
				if err != nil {
					return fmt.Errorf("读取输入失败: %w", err)
				}
				return nil
			}

			line = strings.TrimSpace(line)
			switch line {
			case "":
				continue
			case "/exit", "/quit":
				a.printFarewell(ctx)
				return nil
			}
			if strings.HasPrefix(line, "/") {
				a.command(ctx, line)
				continue
			}

			if err := a.turn(ctx, session.ID, line); err != nil {
				_, _ = fmt.Fprintf(a.Out, "出错: %v\n", err)
				a.reachabilityHint(err)
			}
			if ctx.Err() != nil {
				// The interrupt cancelled the whole session context, so no further
				// turn can run; the partial reply is already stored. Leave with a
				// non-zero code and say how to continue.
				a.interruptedHint()
				a.printFarewell(ctx)
				return ErrInterrupted
			}
		}
	}
}

// defaultSessionTitle is what a fresh session is called until its first user
// turn names it. Only that value is replaced: a title the user set later stays.
const defaultSessionTitle = "新会话"

// titleWidth is the display-column budget of an auto title: wide enough to tell
// two conversations apart in a list, short enough to read in one line.
const titleWidth = 40

// DisplayTitle never shows an empty title; a session with no title reads as a
// fresh one rather than as「」.
func DisplayTitle(title string) string {
	if strings.TrimSpace(title) == "" {
		return defaultSessionTitle
	}
	return title
}

// nameFromFirstTurn titles the session with what the user actually asked, the
// cheapest label there is: no model call, and it works offline. A failure is a
// warning, never an error: a missing label must not cost a conversation.
func (a *App) nameFromFirstTurn(ctx context.Context, sessionID, text string) {
	if a.sessionTitle != "" && a.sessionTitle != defaultSessionTitle {
		return
	}
	title := titleFromInput(text)
	if title == "" {
		return
	}
	// The turn this follows may already be running on a cancelled context.
	if err := a.Store.SetSessionTitle(context.WithoutCancel(ctx), sessionID, title); err != nil {
		_, _ = fmt.Fprintf(a.Out, "警告: 会话标题没写入（%v），不影响对话。\n", err)
		return
	}
	a.sessionTitle = title
}

// titleFromInput flattens the first user line into a single-line title of at
// most titleWidth display columns, CJK counted as two. Overlong input keeps
// titleWidth-1 columns and an ellipsis, so the title itself never exceeds the
// budget.
func titleFromInput(text string) string {
	flat := strings.Join(strings.Fields(text), " ")
	if flat == "" {
		return ""
	}
	if ansi.StringWidth(flat) <= titleWidth {
		return flat
	}
	var b strings.Builder
	width := 0
	for _, r := range flat {
		w := ansi.StringWidth(string(r))
		if width+w > titleWidth-1 {
			break
		}
		b.WriteRune(r)
		width += w
	}
	return b.String() + "…"
}

// Farewell settles the session as a transport exits. A session that never got a
// turn was not a conversation, so it is deleted and no hint is returned.
// Otherwise the two lines that lead back into it are returned for the transport
// to print where its own output lives (the line mode here, scrollback in the
// TUI).
//
// The context is detached: the interrupt path exits precisely because it was
// cancelled, and both the count and the delete still have to happen.
func (a *App) Farewell(ctx context.Context) []string {
	if a.sessionID == "" {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	turns, err := a.Store.Turns(ctx, a.sessionID)
	if err != nil {
		return nil // a label is not worth failing the exit over
	}
	if len(turns) == 0 {
		_ = a.Store.DeleteSession(ctx, a.sessionID)
		return nil
	}
	return []string{
		fmt.Sprintf("会话 %s「%s」· %d 轮", a.sessionID, DisplayTitle(a.sessionTitle), len(turns)),
		fmt.Sprintf("续这次会话：silphium chat --session %s", a.sessionID),
	}
}

// printFarewell writes the exit hint to this transport's output.
func (a *App) printFarewell(ctx context.Context) {
	for _, line := range a.Farewell(ctx) {
		_, _ = fmt.Fprintln(a.Out, line)
	}
}

// interruptedHint tells the user what happened to the half-saved reply; where to
// continue from is the farewell's job, so the two lines never disagree.
func (a *App) interruptedHint() {
	_, _ = fmt.Fprintln(a.Out, "已中断，退出。半截回复按中断态存下了。")
}

// reachabilityHint names the endpoint when a failure already mentions it, which
// is what a stopped gateway looks like. The raw error is worth keeping, but on
// its own it reads like a bug in the program.
func (a *App) reachabilityHint(err error) {
	if a.Endpoint == "" || !strings.Contains(err.Error(), a.Endpoint) {
		return
	}
	_, _ = fmt.Fprintf(a.Out, "提示: 模型网关 %s 连不上，先确认它在跑（SILPHIUM_BASE_URL）。\n", a.Endpoint)
}

// readLines feeds input lines into a channel. The goroutine outlives a
// cancellation only until stdin closes: there is no portable way to interrupt a
// blocking read, and the process is exiting anyway.
func (a *App) readLines(ctx context.Context) (<-chan string, <-chan error) {
	lines := make(chan string)
	errs := make(chan error, 1)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(a.In)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
		errs <- scanner.Err()
	}()
	return lines, errs
}

func (a *App) openSession(ctx context.Context, opts ChatOptions) (store.Session, bool, error) {
	if opts.Session != "" {
		// An existing conversation, named by the user: always a resume, even
		// when it has no turn yet.
		session, err := a.Store.SessionByRef(ctx, opts.Session)
		return session, err == nil, err
	}
	if opts.Resume {
		session, err := a.Store.LatestSession(ctx)
		if errors.Is(err, store.ErrNoSession) {
			session, err = a.Store.CreateSession(ctx, "", "")
			return session, false, err
		}
		return session, err == nil, err
	}
	session, err := a.Store.CreateSession(ctx, "", "")
	return session, false, err
}

// turn writes the user turn, streams the core reply, and writes it back.
//
// The reply is persisted whatever the terminal state was, as long as the core
// produced text: the user already saw those bytes, so dropping them would make
// the stored history disagree with the screen and poison the next prompt. A run
// that did not reach run.end(done) is stored with interrupted set, which keeps
// it out of history assembly.
func (a *App) turn(ctx context.Context, sessionID, text string) error {
	userTurn, err := a.Store.AppendTurn(ctx, sessionID, "user", text, false)
	if err != nil {
		return err
	}
	if userTurn.Seq == 1 {
		a.nameFromFirstTurn(ctx, sessionID, text)
	}

	history, digest, err := a.context(ctx, sessionID, userTurn.ID)
	if err != nil {
		return err
	}

	projectPath := ""
	if sessionID == a.sessionID {
		projectPath = a.sessionPath
	}
	in := core.Input{
		Executor:    llm.ExecutorChatCLI,
		TurnID:      userTurn.ID,
		SessionID:   sessionID,
		ProjectPath: projectPath,
		Text:        text,
		History:     messages(history),
		Summary:     digest,
	}
	// Update the DBRunner context so task_run references this turn.
	if a.DBRunner != nil {
		a.DBRunner.SetContext(sessionID, userTurn.ID)
	}
	coreCtx := ctx
	if a.Observer != nil {
		coreCtx = llm.WithObserver(ctx, a.Observer)
	}
	events, err := a.Core.Run(coreCtx, in)
	if err != nil {
		return err
	}

	var reply strings.Builder
	summary := a.collect(ctx, events, &reply, func(ids []string) {
		// Written as soon as the stream reports it, which is before the first
		// model call: a task_run created during the run copies its turn's
		// memories, so the row has to be filled first. Detached from ctx because
		// this write exists precisely when the run may be cancelled; a failed
		// write is a warning, not a failed turn.
		if err := a.Store.SetTurnMemories(context.WithoutCancel(ctx), userTurn.ID, ids); err != nil {
			_, _ = fmt.Fprintf(a.Out, "警告: 本轮注入的记忆没记录下来（%v），不影响对话。\n", err)
		}
	})
	_, _ = fmt.Fprintln(a.Out)

	// Persist on a context that outlives Ctrl-C: this write exists precisely
	// because the run died, so it must not die with the same cancellation.
	saveCtx := context.WithoutCancel(ctx)
	if reply.Len() > 0 {
		interrupted := summary.outcome != outcomeDone
		assistant, err := a.Store.AppendTurn(saveCtx, sessionID, "assistant", reply.String(), interrupted)
		if err != nil {
			return fmt.Errorf("保存回复失败: %w", err)
		}
		if !interrupted {
			// Only a complete answer is worth mining: a half reply does not say
			// what the model meant to say.
			a.extractInBackground(ctx, text, reply.String(), assistant.ID)
		}
		if interrupted {
			_, _ = fmt.Fprintf(a.Out, "%s：%s。半截回复已存为中断态，不进下一轮上下文。\n",
				summary.label(), summary.reason)
		}
		return nil
	}
	return summary.err()
}

// runOutcome is how one run ended, decided from the event stream alone.
type runOutcome int

const (
	outcomeDone    runOutcome = iota // run.end(done) arrived
	outcomeFailed                    // an error event, or run.end(failed)
	outcomeAborted                   // cancelled, or the stream closed without run.end
)

type runSummary struct {
	outcome runOutcome
	reason  string // short, user facing; empty for a clean run
}

func (s runSummary) label() string {
	switch s.outcome {
	case outcomeDone:
		return "正常结束"
	case outcomeFailed:
		return "运行失败"
	default:
		return "已中断"
	}
}

func (s runSummary) err() error {
	if s.outcome == outcomeDone {
		return errors.New("core 没有返回任何内容")
	}
	return fmt.Errorf("%s：%s", s.label(), s.reason)
}

// collect drains one run and decides its terminal state, streaming text as it
// arrives. Only an explicit run.end(done) counts as a complete run: a channel
// that closes early is a failure, not a short but valid answer, so a half reply
// can never be mistaken for a whole one.
func (a *App) collect(ctx context.Context, events <-chan core.Event, reply *strings.Builder, onInjected func([]string)) runSummary {
	var (
		sawEnd   bool
		endState core.RunState
		failed   bool
		code     string
		message  string
		stopped  bool
	)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return summarize(sawEnd, endState, failed, code, message)
			}
			switch ev.Type {
			case core.EventTextDelta:
				reply.WriteString(ev.Text)
				_, _ = fmt.Fprint(a.Out, ev.Text)
			case core.EventMemoryInjected:
				// Which memories were in the prompt is what the turn row and the
				// evaluation read, so it is recorded; it is not printed — that
				// would be noise on every turn. onInjected is called at once so
				// the write lands before a task_run of this turn can copy it.
				var payload struct {
					IDs []string `json:"ids"`
				}
				if json.Unmarshal(ev.Payload, &payload) != nil || len(payload.IDs) == 0 {
					break
				}
				if onInjected != nil {
					onInjected(payload.IDs)
				}
			case core.EventToolCall:
				// Tools other than exec_task (recall_memory today) are otherwise
				// invisible: the model reads their result and answers, so the
				// terminal shows nothing about what it looked up. One dim line
				// per call keeps that auditable without narrating the output.
				var call struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				}
				if json.Unmarshal(ev.Payload, &call) == nil && call.Name != "" && call.Name != "exec_task" {
					_, _ = fmt.Fprintf(a.Out, "\n\033[2m[工具 %s %s]\033[0m\n", call.Name, call.Arguments)
				}
			case core.EventToolResult:
				var result struct {
					Name string `json:"name"`
					OK   bool   `json:"ok"`
				}
				if json.Unmarshal(ev.Payload, &result) == nil && result.Name != "" && result.Name != "exec_task" {
					if !result.OK {
						_, _ = fmt.Fprint(a.Out, "\033[2m[工具返回失败]\033[0m\n")
					}
				}
			case core.EventPinnedSkipped:
				// Never silent: a pinned convention that the budget could not
				// fit is not in force this turn, and only a human can decide
				// what to unpin.
				var skipped struct {
					Items []struct {
						ID      string `json:"id"`
						Content string `json:"content"`
					} `json:"items"`
				}
				if json.Unmarshal(ev.Payload, &skipped) != nil || len(skipped.Items) == 0 {
					break
				}
				_, _ = fmt.Fprintf(a.Out, "\n以下 pinned 记忆因预算（%d 字符）未注入：\n", core.PinnedBudget())
				for _, item := range skipped.Items {
					_, _ = fmt.Fprintf(a.Out, "  [%s] %s\n", item.ID, item.Content)
				}
				_, _ = fmt.Fprintln(a.Out, "用 /mem unpin <id> 解除某条常驻，或用 /mem edit <id> 缩短正文。")
			case core.EventError:
				failed = true
				code, message = ev.Code, ev.Message
				// Not printed here: the run's terminal line is the single place
				// that reports why it stopped, so the reason never shows twice.
			case core.EventRunEnd:
				sawEnd, endState = true, ev.State
				if ev.State != core.RunDone {
					code, message = ev.Code, ev.Message
				}
			}
		case <-ctx.Done():
			// The caller gave up on this run; stop reading so the partial reply
			// can still be written before the process exits.
			stopped = true
		}
		if stopped {
			return runSummary{outcome: outcomeAborted, reason: "收到中断信号"}
		}
	}
}

// summarize turns what the stream delivered into a terminal state.
func summarize(sawEnd bool, endState core.RunState, failed bool, code, message string) runSummary {
	if !sawEnd {
		if failed {
			return runSummary{outcome: outcomeFailed, reason: detail(code, message, "core 报错后关闭了流")}
		}
		return runSummary{outcome: outcomeAborted, reason: "流提前关闭，没有收到 run.end"}
	}
	switch {
	case failed:
		return runSummary{outcome: outcomeFailed, reason: detail(code, message, "core 返回了错误事件")}
	case endState == core.RunDone:
		return runSummary{outcome: outcomeDone}
	case endState == core.RunFailed:
		return runSummary{outcome: outcomeFailed, reason: detail(code, message, "run.end 报告 failed")}
	case endState == core.RunAborted:
		return runSummary{outcome: outcomeAborted, reason: detail(code, message, "run.end 报告 aborted")}
	default:
		return runSummary{outcome: outcomeFailed, reason: "run.end 状态异常: " + string(endState)}
	}
}

// detail prefers the core's own code and message over a generic fallback.
func detail(code, message, fallback string) string {
	switch {
	case code == "" && message == "":
		return fallback
	case message == "":
		return code
	case code == "":
		return message
	default:
		return code + ": " + message
	}
}

func messages(turns []store.Turn) []core.Message {
	out := make([]core.Message, 0, len(turns))
	for _, turn := range turns {
		out = append(out, core.Message{Role: turn.Role, Content: turn.Content})
	}
	return out
}

// withoutTurn returns turns without the one whose id matches.
func withoutTurn(turns []store.Turn, id string) []store.Turn {
	if id == "" {
		return turns
	}
	out := turns[:0]
	for _, turn := range turns {
		if turn.ID != id {
			out = append(out, turn)
		}
	}
	return out
}

func tail(turns []store.Turn, n int) []store.Turn {
	if len(turns) <= n {
		return turns
	}
	return turns[len(turns)-n:]
}

func roleLabel(role string) string {
	switch role {
	case "user":
		return "你"
	case "assistant":
		return "silphium"
	default:
		return role
	}
}

// interruptedMark flags an audit row in the resume banner, so a half reply never
// reads as a real answer.
func interruptedMark(turn store.Turn) string {
	if turn.Interrupted {
		return "（中断，未进上下文）"
	}
	return ""
}

func ellipsis(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}
