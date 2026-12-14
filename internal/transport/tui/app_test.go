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
)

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

func (s *fakeStore) CreateSession(context.Context, string) (store.Session, error) {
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
func (s *fakeStore) DeleteSession(context.Context, string) error          { return nil }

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
func (h *harness) run(cmd tea.Cmd) {
	h.t.Helper()
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()

	for {
		select {
		case msg := <-h.queue:
			h.dispatch(msg)
		case msg := <-done:
			// Everything the run wrote was flushed before this message, so a
			// non-blocking drain completes the picture.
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
		case <-time.After(10 * time.Second):
			h.t.Fatal("这一轮没有在 10 秒内结束")
		}
	}
}

func (h *harness) dispatch(msg tea.Msg) {
	if _, ok := msg.(streamFlushMsg); ok {
		h.streams++
	}
	h.model.Update(msg)
}

// TestTurnPrintsOnceAndThrottles is the streaming contract: 2000 deltas become
// at most one frame per flush window (measured, not a fixed count), the text
// arrives complete, and the whole turn reaches the
// scrollback in exactly one print.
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
	if len(h.printed) != 1 {
		t.Fatalf("run.end 之后 Println 调用了 %d 次，期望 1 次", len(h.printed))
	}
	block := h.printed[0]
	if n := strings.Count(block, "你> "); n != 1 {
		t.Fatalf("用户行出现了 %d 次，期望 1 次", n)
	}
	if !strings.Contains(block, answer) {
		t.Fatal("整轮内容不完整：打印出来的块里找不到 2000 字回答原文")
	}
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

	cmd := h.submit(strings.Repeat("字", 400))
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()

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

	select {
	case msg := <-done:
		h.dispatch(msg)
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

	if len(h.printed) != 1 {
		t.Fatalf("打印了 %d 次，期望 1 次", len(h.printed))
	}
	if !strings.Contains(h.printed[0], "出错:") || !strings.Contains(h.printed[0], "磁盘满了") {
		t.Fatalf("错误没有出现在历史块里: %q", h.printed[0])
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
