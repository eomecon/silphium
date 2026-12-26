package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
	"github.com/eomecon/silphium/internal/transport/cli"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// stripANSI removes the styling a printed line carries, so a test can look for
// its text rather than the exact escape codes the terminal does not display.
func stripANSI(s string) string { return ansi.Strip(s) }

// fakeStore is the in-memory slice of cli.Store a turn needs. No database, no
// network: the point of the offline test is the transport, not the store.
type fakeStore struct {
	mu    sync.Mutex
	turns []store.Turn
	seq   int
}

func (s *fakeStore) Config() store.Config                    { return store.Config{} }
func (s *fakeStore) Health(context.Context) error            { return nil }
func (s *fakeStore) Version(context.Context) (string, error) { return "fake", nil }
func (s *fakeStore) SchemaStatus(context.Context) (store.SchemaStatus, error) {
	return store.SchemaStatus{}, nil
}

func (s *fakeStore) CreateSession(context.Context, string, string) (store.Session, error) {
	return store.Session{ID: "session:1"}, nil
}

func (s *fakeStore) LatestSession(context.Context) (store.Session, error) {
	return store.Session{ID: "session:1"}, nil
}

// The session-identity methods are stubs: this round the TUI never renames or
// deletes a session, and the fake only has to satisfy cli.Store.
func (s *fakeStore) SessionByRef(context.Context, string) (store.Session, error) {
	return store.Session{ID: "session:1"}, nil
}

func (s *fakeStore) SetSessionTitle(context.Context, string, string) error { return nil }
func (s *fakeStore) DeleteSession(context.Context, string) error           { return nil }

func (s *fakeStore) Sessions(_ context.Context, limit int) ([]store.SessionSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 20
	}
	out := make([]store.SessionSummary, 0, len(s.turns))
	// Group turns by session
	bySession := make(map[string]int)
	for _, turn := range s.turns {
		bySession[turn.SessionID]++
	}
	for id, turns := range bySession {
		out = append(out, store.SessionSummary{
			ID:           id,
			Title:        "测试会话",
			LastActiveAt: time.Now(),
			Turns:        turns,
		})
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *fakeStore) Turns(_ context.Context, sessionID string) ([]store.Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]store.Turn, 0, len(s.turns))
	for _, turn := range s.turns {
		if turn.SessionID == sessionID {
			out = append(out, turn)
		}
	}
	return out, nil
}

func (s *fakeStore) ContextTurns(ctx context.Context, sessionID string, _ int) ([]store.Turn, error) {
	turns, err := s.Turns(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	replay := make([]store.Turn, 0, len(turns))
	for _, turn := range turns {
		if !turn.Interrupted {
			replay = append(replay, turn)
		}
	}
	return replay, nil
}

func (s *fakeStore) ReplayTurns(ctx context.Context, sessionID string) ([]store.Turn, error) {
	return s.ContextTurns(ctx, sessionID, 0)
}

func (s *fakeStore) AppendTurn(_ context.Context, sessionID, role, content string, interrupted bool) (store.Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	turn := store.Turn{
		ID:          fmt.Sprintf("turn:%d", s.seq),
		SessionID:   sessionID,
		Seq:         s.seq,
		Role:        role,
		Content:     content,
		Interrupted: interrupted,
	}
	s.turns = append(s.turns, turn)
	return turn, nil
}

func (s *fakeStore) SetTurnMemories(_ context.Context, turnID string, memories []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.turns {
		if s.turns[i].ID == turnID {
			s.turns[i].Memories = append([]string(nil), memories...)
			return nil
		}
	}
	return nil
}

// harness drives the model the way the program does: writer messages and the
// run's settling message both arrive through one queue, in send order.
type harness struct {
	t       *testing.T
	model   *Model
	writer  *Writer
	queue   chan tea.Msg
	printed []string
	streams int
}

func newHarness(t *testing.T, app *cli.App, coreOverride core.Core) *harness {
	t.Helper()
	w := NewWriter()
	app.Out = w
	if coreOverride != nil {
		app.Core = coreOverride
	}
	m := New(Options{App: app, Writer: w, Session: "session:1"})
	h := &harness{t: t, model: m, writer: w, queue: make(chan tea.Msg, 4096)}
	m.print = func(args ...any) tea.Cmd {
		h.printed = append(h.printed, fmt.Sprint(args...))
		return nil
	}
	w.Attach(func(msg tea.Msg) { h.queue <- msg })
	m.Attach(func(msg tea.Msg) { h.queue <- msg })
	return h
}

// submit types text and presses Enter, returning the turn's command.
func (h *harness) submit(text string) tea.Cmd {
	h.t.Helper()
	h.model.input.SetValue(text)
	_, cmd := h.model.Update(enterKey())
	if cmd == nil {
		h.t.Fatal("Enter 没有产生任何命令")
	}
	return cmd
}

// run executes the turn command and feeds every message back through Update,
// counting the stream frames the model actually received.
//
// A turn is a tea.Batch (the spinner tick plus the run itself), so the command
// is flattened the way the program's own batch handling does: every command in
// it runs concurrently and its message comes back through the queue.
func (h *harness) run(cmd tea.Cmd) {
	h.t.Helper()
	h.start(cmd)

	for {
		select {
		case msg := <-h.queue:
			if _, ok := msg.(runFinishedMsg); ok {
				// Everything the run wrote was flushed before this message, so
				// a non-blocking drain completes the picture.
				for {
					select {
					case queued := <-h.queue:
						h.dispatch(queued)
						continue
					default:
					}
					break
				}
				h.dispatch(msg)
				return
			}
			h.dispatch(msg)
		case <-time.After(10 * time.Second):
			h.t.Fatal("这一轮没有在 10 秒内结束")
		}
	}
}

// start runs one command in the background, flattening a batch into its parts.
func (h *harness) start(cmd tea.Cmd) {
	h.t.Helper()
	go func() {
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, part := range batch {
				if part != nil {
					h.start(part)
				}
			}
			return
		}
		if msg != nil {
			h.queue <- msg
		}
	}()
}

func (h *harness) dispatch(msg tea.Msg) {
	if _, ok := msg.(streamFlushMsg); ok {
		h.streams++
	}
	h.model.Update(msg)
}

// TestTurnPrintsOnceAndThrottles is the streaming contract: 2000 deltas become
// at most one frame per flush window (measured, not a fixed count), the text
// arrives complete, and the turn reaches the scrollback as exactly two prints:
// the user line at submit, the answer at settle.
func TestTurnPrintsOnceAndThrottles(t *testing.T) {
	st := &fakeStore{}
	echo := core.NewEcho()
	echo.ChunkRunes = 1
	echo.Delay = 150 * time.Microsecond
	app := &cli.App{Store: st, Core: echo}
	h := newHarness(t, app, nil)

	answer := strings.Repeat("字", 2000)
	cmd := h.submit(answer)
	start := time.Now()
	h.run(cmd)
	elapsed := time.Since(start)

	maxFrames := int(elapsed/flushInterval) + 2 // 每窗口最多一帧，末尾 Flush 再补一帧
	t.Logf("2000 个 delta → %d 帧 streamFlushMsg（耗时 %s，上限 %d）", h.streams, elapsed, maxFrames)
	if h.streams == 0 {
		t.Fatal("一次回答没有任何 streamFlushMsg")
	}
	if h.streams > maxFrames {
		t.Fatalf("2000 个 delta 触发了 %d 帧，超过上限 %d（耗时 %s）", h.streams, maxFrames, elapsed)
	}
	if h.model.runText.Len() != 0 {
		t.Fatalf("轮结束之后流式缓冲区没有清空，还剩 %d 字节", h.model.runText.Len())
	}
	if len(h.printed) != 2 {
		t.Fatalf("Println 调用了 %d 次，期望 2 次（提交时的用户行 + 结算时的回答）", len(h.printed))
	}
	if !strings.Contains(stripANSI(h.printed[0]), "你> ") || !strings.Contains(h.printed[0], answer) {
		t.Fatalf("第一次打印不是提交的用户行: %q", h.printed[0])
	}
	if strings.Contains(stripANSI(h.printed[1]), "你> ") {
		t.Fatalf("回答块重复了用户行: %q", h.printed[1])
	}
	if h.printed[1] != answer {
		t.Fatal("整轮内容不完整：打印出来的回答块里找不到 2000 字回答原文")
	}
}

// TestSubmitEchoesTheLineImmediately is the regression this fixed: pressing
// Enter must put the line into scrollback at once, while the answer is still
// being produced — not only when the turn settles. Otherwise a slow or stuck
// model leaves the user looking at an empty answer area with no sign of what
// they sent.
func TestSubmitEchoesTheLineImmediately(t *testing.T) {
	st := &fakeStore{}
	echo := core.NewEcho()
	echo.ChunkRunes = 1
	echo.Delay = time.Millisecond
	app := &cli.App{Store: st, Core: echo}
	h := newHarness(t, app, nil)

	const text = "这一行要立刻出现在 scrollback"
	cmd := h.submit(text)

	// The governing rule: one message before the turn starts.
	if len(h.printed) != 1 {
		t.Fatalf("提交后打印了 %d 次，期望 1 次（用户行）", len(h.printed))
	}
	if !strings.Contains(stripANSI(h.printed[0]), "你> ") || !strings.Contains(h.printed[0], text) {
		t.Fatalf("提交后打印的不是这一行: %q", h.printed[0])
	}
	if h.model.running != true {
		t.Fatal("提交后模型没有处于运行中状态")
	}
	// The box is empty: the line went to scrollback, not stuck in the input.
	if h.model.input.Value() != "" {
		t.Fatalf("提交后输入框仍有 %q", h.model.input.Value())
	}

	h.run(cmd)
	if len(h.printed) != 2 {
		t.Fatalf("结算后打印了 %d 次，期望 2 次", len(h.printed))
	}
	if strings.Contains(stripANSI(h.printed[1]), "你> ") {
		t.Fatalf("回答块重复了用户行: %q", h.printed[1])
	}
}

// TestCommandEchoesTheLine: a slash command is echoed too, so /mem output is
// never a wall of text with no question above it.
func TestCommandEchoesTheLine(t *testing.T) {
	st := &fakeStore{}
	app := &cli.App{Store: st, Core: core.NewEcho(), Memories: &stubMemories{}}
	h := newHarness(t, app, nil)

	cmd := h.submit("/mem")
	if len(h.printed) != 1 || !strings.Contains(stripANSI(h.printed[0]), "你> /mem") {
		t.Fatalf("提交 /mem 后没有先打印命令行: %v", h.printed)
	}
	if cmd == nil {
		t.Fatal("提交 /mem 没有产生命令")
	}
}

// stubMemories satisfies cli.Memories for the command path; the test only
// cares that the line was echoed before the command ran.
type stubMemories struct{}

func (stubMemories) Candidates(context.Context, int) ([]core.Item, error) { return nil, nil }
func (stubMemories) Adopted(context.Context, int) ([]core.Item, error)    { return nil, nil }
func (stubMemories) Recall(context.Context, core.Query) ([]core.Item, error) {
	return nil, nil
}
func (stubMemories) Propose(context.Context, core.Candidate) (string, error) { return "", nil }
func (stubMemories) Adopt(context.Context, string) error                     { return nil }
func (stubMemories) Drop(context.Context, string) error                      { return nil }
func (stubMemories) Get(context.Context, string) (core.Item, error)          { return core.Item{}, nil }
func (stubMemories) Edit(context.Context, string, string) (string, error)    { return "", nil }
func (stubMemories) Merge(context.Context, []string, string) (string, error) { return "", nil }
func (stubMemories) Forget(context.Context, string) error                    { return nil }
func (stubMemories) Restore(context.Context, string) error                   { return nil }
func (stubMemories) Pin(context.Context, string) error                       { return nil }
func (stubMemories) Unpin(context.Context, string) error                     { return nil }
func (stubMemories) Tidy(context.Context, []string, string, string, string) (string, error) {
	return "", nil
}
func (stubMemories) StaleSuggest(context.Context, time.Duration) ([]core.Item, error) {
	return nil, nil
}

// TestInterruptCancelsRunNotProgram covers Ctrl+C semantics: during a run it
// cancels that run (stored as interrupted) and returns no command, so the
// program stays alive; when idle it arms the quit hint instead of quitting.
func TestInterruptCancelsRunNotProgram(t *testing.T) {
	st := &fakeStore{}
	echo := core.NewEcho()
	echo.ChunkRunes = 1
	echo.Delay = 5 * time.Millisecond
	app := &cli.App{Store: st, Core: echo}
	h := newHarness(t, app, nil)

	h.start(h.submit(strings.Repeat("字", 400)))

	// Wait until the run has actually started producing text.
	deadline := time.After(2 * time.Second)
	for h.streams == 0 {
		select {
		case msg := <-h.queue:
			h.dispatch(msg)
		case <-deadline:
			t.Fatal("运行中没有收到任何流式帧")
		}
	}

	if _, quit := h.model.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}); quit != nil {
		t.Fatal("运行中按 Ctrl+C 返回了命令，程序可能退出")
	}

	settled := make(chan struct{})
	go func() {
		for {
			msg := <-h.queue
			h.dispatch(msg)
			if _, ok := msg.(runFinishedMsg); ok {
				close(settled)
				return
			}
		}
	}()
	select {
	case <-settled:
	case <-time.After(3 * time.Second):
		t.Fatal("Ctrl+C 之后这一轮没有结束")
	}

	if h.model.running {
		t.Fatal("中断之后模型仍标记为运行中")
	}
	turns, err := st.Turns(context.Background(), "session:1")
	if err != nil {
		t.Fatalf("读 turn 失败: %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("存了 %d 条 turn，期望 user + assistant 两条", len(turns))
	}
	if turns[1].Role != "assistant" || !turns[1].Interrupted {
		t.Fatalf("半截回复没有按中断态落库: %+v", turns[1])
	}

	// Idle Ctrl+C: first press arms, second press quits.
	if _, cmd := h.model.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}); cmd != nil {
		t.Fatal("空闲时第一次 Ctrl+C 就退出了程序")
	}
	if _, cmd := h.model.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}); cmd == nil {
		t.Fatal("空闲时第二次 Ctrl+C 没有退出")
	}
}

// TestSubmitIgnoredWhileRunning keeps one answer to one live area: a second
// Enter while a run is in flight must not start another one.
func TestSubmitIgnoredWhileRunning(t *testing.T) {
	st := &fakeStore{}
	echo := core.NewEcho()
	echo.ChunkRunes = 8
	echo.Delay = time.Millisecond
	app := &cli.App{Store: st, Core: echo}
	h := newHarness(t, app, nil)

	cmd := h.submit("第一条")
	go func() { _ = cmd() }()

	h.model.input.SetValue("第二条")
	if _, again := h.model.Update(enterKey()); again != nil {
		t.Fatal("运行中按 Enter 又启动了一轮")
	}
}

// TestTurnErrorIsReportedNotLost covers a store failure: the user sees the
// error in the block instead of a silent drop.
func TestTurnErrorIsReportedNotLost(t *testing.T) {
	st := &failingStore{fakeStore: &fakeStore{}}
	app := &cli.App{Store: st, Core: core.NewEcho()}
	h := newHarness(t, app, nil)

	cmd := h.submit("你好")
	h.run(cmd)

	if len(h.printed) != 2 {
		t.Fatalf("打印了 %d 次，期望 2 次（用户行 + 带错误的回答块）", len(h.printed))
	}
	if !strings.Contains(h.printed[1], "出错:") || !strings.Contains(h.printed[1], "磁盘满了") {
		t.Fatalf("错误没有出现在回答块里: %q", h.printed[1])
	}
}

// failingStore fails the assistant write, the way a full disk would.
type failingStore struct{ *fakeStore }

func (s *failingStore) AppendTurn(ctx context.Context, sessionID, role, content string, interrupted bool) (store.Turn, error) {
	if role == "assistant" {
		return store.Turn{}, errors.New("磁盘满了")
	}
	return s.fakeStore.AppendTurn(ctx, sessionID, role, content, interrupted)
}
