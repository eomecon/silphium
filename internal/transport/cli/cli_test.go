package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/compact"
	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
)

// fakeStore keeps turns in memory. AppendTurn honours ctx, so a write on a
// cancelled context fails exactly like the real store does: that is how the
// cancellation test proves the partial reply is saved on a detached context.
type fakeStore struct {
	mu        sync.Mutex
	sessions  []store.Session
	turns     []store.Turn
	summaries []compact.Summary
	seq       int
	// summaryVersion is the fake's session.compact_version.
	summaryVersion int
	// cfg and status are what Doctor reads. Tests that care about the schema
	// verdict set them; the zero values keep every other test schema-ready on
	// the default connection.
	cfg    store.Config
	status store.SchemaStatus
}

func newFakeStore() *fakeStore {
	return &fakeStore{cfg: store.Config{Endpoint: "ws://127.0.0.1:20180", Namespace: "silphium", Database: "main"}}
}

func (s *fakeStore) Config() store.Config                    { return s.cfg }
func (s *fakeStore) Health(context.Context) error            { return nil }
func (s *fakeStore) Version(context.Context) (string, error) { return "fake", nil }
func (s *fakeStore) SchemaStatus(context.Context) (store.SchemaStatus, error) {
	return s.status, nil
}

func (s *fakeStore) CreateSession(_ context.Context, title string, path string) (store.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if title == "" {
		title = "新会话"
	}
	session := store.Session{ID: fmt.Sprintf("session:%d", len(s.sessions)), Title: title, Path: path}
	s.sessions = append(s.sessions, session)
	return session, nil
}

func (s *fakeStore) LatestSession(context.Context) (store.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sessions) == 0 {
		return store.Session{}, store.ErrNoSession
	}
	return s.sessions[len(s.sessions)-1], nil
}

func (s *fakeStore) SessionByRef(_ context.Context, ref string) (store.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	want := "session:" + strings.TrimPrefix(ref, "session:")
	for _, session := range s.sessions {
		if session.ID == want {
			return session, nil
		}
	}
	return store.Session{}, fmt.Errorf("没有会话匹配 %q", ref)
}

func (s *fakeStore) SetSessionTitle(_ context.Context, id, title string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.sessions {
		if s.sessions[i].ID == id {
			s.sessions[i].Title = title
			return nil
		}
	}
	return store.ErrSessionNotFound
}

func (s *fakeStore) DeleteSession(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.sessions {
		if s.sessions[i].ID == id {
			s.sessions = append(s.sessions[:i], s.sessions[i+1:]...)
			return nil
		}
	}
	return store.ErrSessionNotFound
}

func (s *fakeStore) Sessions(_ context.Context, limit int) ([]store.SessionSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 20
	}
	out := make([]store.SessionSummary, 0, len(s.sessions))
	for _, session := range s.sessions {
		turns := 0
		for _, turn := range s.turns {
			if turn.SessionID == session.ID {
				turns++
			}
		}
		out = append(out, store.SessionSummary{
			ID:           session.ID,
			Title:        session.Title,
			CreatedAt:    session.CreatedAt,
			LastActiveAt: session.CreatedAt,
			Turns:        turns,
			Archived:     session.Archived,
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

func (s *fakeStore) ContextTurns(_ context.Context, sessionID string, n int) ([]store.Turn, error) {
	if n <= 0 {
		return nil, errors.New("n 必须大于 0")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	replayable := make([]store.Turn, 0, len(s.turns))
	for _, turn := range s.turns {
		if turn.SessionID == sessionID && !turn.Interrupted {
			replayable = append(replayable, turn)
		}
	}
	if len(replayable) > n {
		replayable = replayable[len(replayable)-n:]
	}
	return replayable, nil
}

func (s *fakeStore) ReplayTurns(_ context.Context, sessionID string) ([]store.Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]store.Turn, 0, len(s.turns))
	for _, turn := range s.turns {
		if turn.SessionID == sessionID && !turn.Interrupted {
			out = append(out, turn)
		}
	}
	return out, nil
}

func (s *fakeStore) LatestSummary(_ context.Context, _ string) (compact.Summary, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.summaries) == 0 {
		return compact.Summary{}, false, nil
	}
	return s.summaries[len(s.summaries)-1], true, nil
}

func (s *fakeStore) AppendSummary(_ context.Context, _ string, sum compact.Summary) (compact.Summary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sum.ID = fmt.Sprintf("conversation_summary:%d", len(s.summaries)+1)
	s.summaries = append(s.summaries, sum)
	return sum, nil
}

// The event-mode Store methods mirror the compact package's fake (compact
// package tests): enough for the CLI tests that drive the event path.
func (s *fakeStore) lockedIndex() int {
	for i := len(s.summaries) - 1; i >= 0; i-- {
		if s.summaries[i].Locked {
			return i
		}
	}
	return -1
}

func (s *fakeStore) legacyTailIndex() int {
	best := -1
	for i := len(s.summaries) - 1; i >= 0; i-- {
		r := s.summaries[i]
		if r.Locked || r.Version != 0 || r.Kind != "legacy" {
			continue
		}
		if best == -1 || r.ToSeq > s.summaries[best].ToSeq {
			best = i
		}
	}
	return best
}

func (s *fakeStore) LockedSummary(_ context.Context, _ string) (compact.Summary, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	li, ti := s.lockedIndex(), s.legacyTailIndex()
	if ti >= 0 && (li < 0 || s.summaries[ti].ToSeq > s.summaries[li].ToSeq) {
		out := s.summaries[ti]
		out.LegacyTailPending = true
		if li >= 0 {
			out.LockedBaseVersion = s.summaries[li].Version
		}
		return out, true, nil
	}
	if li >= 0 {
		out := s.summaries[li]
		out.LockedBaseVersion = out.Version
		return out, true, nil
	}
	return compact.Summary{}, false, nil
}

func (s *fakeStore) LegacyTail(_ context.Context, _ string) (compact.Summary, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ti := s.legacyTailIndex()
	if ti < 0 {
		return compact.Summary{}, false, nil
	}
	return s.summaries[ti], true, nil
}

func (s *fakeStore) AdoptLegacyTail(_ context.Context, _ string, expectLockedVersion, expectSessionVersion int) (compact.LockResult, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.summaryVersion != expectSessionVersion {
		return compact.LockResult{}, false, compact.ErrRecycleConflict
	}
	li, ti := s.lockedIndex(), s.legacyTailIndex()
	if ti < 0 || (li >= 0 && s.summaries[ti].ToSeq <= s.summaries[li].ToSeq) {
		return compact.LockResult{}, false, nil
	}
	if li >= 0 && s.summaries[li].Version != expectLockedVersion {
		return compact.LockResult{}, false, compact.ErrLockConflict
	}
	mx := 0
	for _, r := range s.summaries {
		if r.Version > mx {
			mx = r.Version
		}
	}
	if li >= 0 {
		s.summaries[li].Locked = false
		s.summaries[li].LockedSlot = ""
	}
	s.summaries[ti].Locked = true
	s.summaries[ti].Version = mx + 1
	s.summaries[ti].LockedSlot = "session:t"
	s.summaries[ti].LockedAt = time.Now()
	s.summaryVersion++
	return compact.LockResult{Row: s.summaries[ti], CompactVersion: s.summaryVersion}, true, nil
}

func (s *fakeStore) LockVersion(_ context.Context, _ string, req compact.LockRequest) (compact.LockResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.summaryVersion != req.ExpectSessionVersion {
		return compact.LockResult{}, compact.ErrRecycleConflict
	}
	li := s.lockedIndex()
	if li >= 0 && s.summaries[li].Version != req.ExpectedVersion {
		return compact.LockResult{}, compact.ErrLockConflict
	}
	if li < 0 && (req.ExpectedVersion != 0 || req.ExpectUnlock != 0) {
		return compact.LockResult{}, compact.ErrLockConflict
	}
	mx := 0
	for _, r := range s.summaries {
		if r.Version > mx {
			mx = r.Version
		}
	}
	if li >= 0 {
		s.summaries[li].Locked = false
		s.summaries[li].LockedSlot = ""
	}
	row := req.New
	row.ID = fmt.Sprintf("conversation_summary:%d", len(s.summaries)+1)
	row.Version = mx + 1
	row.Locked = true
	row.LockedSlot = "session:t"
	row.LockedAt = time.Now()
	if row.Kind == "stub" {
		row.InputHash = ""
		row.CacheKey = ""
	}
	s.summaries = append(s.summaries, row)
	s.summaryVersion++
	return compact.LockResult{Row: row, CompactVersion: s.summaryVersion}, nil
}

func (s *fakeStore) SessionVersion(_ context.Context, _ string) (compact.SessionVersion, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return compact.SessionVersion{CompactVersion: s.summaryVersion}, nil
}

func (s *fakeStore) AppendTurn(ctx context.Context, sessionID, role, content string, interrupted bool) (store.Turn, error) {
	if err := ctx.Err(); err != nil {
		return store.Turn{}, err
	}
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

// SetTurnMemories records the injection on a stored turn. The turn keeps the
// ids in the same order the core reported them.
func (s *fakeStore) SetTurnMemories(ctx context.Context, turnID string, memories []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.turns {
		if s.turns[i].ID == turnID {
			s.turns[i].Memories = append([]string(nil), memories...)
			return nil
		}
	}
	return fmt.Errorf("没有 turn %q", turnID)
}

// TestTurnRecordsInjectedMemories: the ids the core reports as entering the
// prompt are recorded on the user turn, in order, so the row can answer "what
// did this turn send" and a task_run of the same turn can copy it.
func TestTurnRecordsInjectedMemories(t *testing.T) {
	app, st, _, session := newTestApp(t)
	app.Core = &scriptCore{script: func(ctx context.Context, out chan<- core.Event) {
		emit(ctx, out, core.Event{Type: core.EventMemoryInjected,
			Payload: json.RawMessage(`{"ids":["memory:a","memory:b"]}`)})
		emit(ctx, out, core.Event{Type: core.EventTextDelta, Text: "答复"})
		emit(ctx, out, core.Event{Type: core.EventRunEnd, State: core.RunDone})
	}}

	if err := app.turn(context.Background(), session.ID, "问题"); err != nil {
		t.Fatalf("turn: %v", err)
	}

	turns, err := st.Turns(context.Background(), session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("stored %d turns, want 2: %+v", len(turns), turns)
	}
	// The record belongs to the turn whose prompt carried the memories, which
	// is the user turn.
	got := turns[0].Memories
	if len(got) != 2 || got[0] != "memory:a" || got[1] != "memory:b" {
		t.Fatalf("user turn memories = %v, want [memory:a memory:b]", got)
	}
	if len(turns[1].Memories) != 0 {
		t.Fatalf("assistant turn carries memories: %v", turns[1].Memories)
	}
}

// TestTurnWithoutInjectionRecordsNothing: a turn with no memory in its prompt
// writes no ids; the field stays empty rather than being touched needlessly.
func TestTurnWithoutInjectionRecordsNothing(t *testing.T) {
	app, st, _, session := newTestApp(t)
	app.Core = &scriptCore{script: func(ctx context.Context, out chan<- core.Event) {
		emit(ctx, out, core.Event{Type: core.EventTextDelta, Text: "答复"})
		emit(ctx, out, core.Event{Type: core.EventRunEnd, State: core.RunDone})
	}}

	if err := app.turn(context.Background(), session.ID, "问题"); err != nil {
		t.Fatalf("turn: %v", err)
	}
	turns, _ := st.Turns(context.Background(), session.ID)
	if len(turns) != 2 || len(turns[0].Memories) != 0 {
		t.Fatalf("turns = %+v, want no memories recorded", turns)
	}
}

// scriptCore runs one scripted event stream and records the Input it was given.
type scriptCore struct {
	script func(ctx context.Context, out chan<- core.Event)
	input  core.Input
}

func (c *scriptCore) Run(ctx context.Context, in core.Input) (<-chan core.Event, error) {
	c.input = in
	out := make(chan core.Event)
	go func() {
		defer close(out)
		c.script(ctx, out)
	}()
	return out, nil
}

// emit sends one event, giving up when the run is cancelled.
func emit(ctx context.Context, out chan<- core.Event, ev core.Event) bool {
	select {
	case out <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

func newTestApp(t *testing.T) (*App, *fakeStore, *bytes.Buffer, store.Session) {
	t.Helper()
	st := newFakeStore()
	out := &bytes.Buffer{}
	session, err := st.CreateSession(context.Background(), "测试会话", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return &App{Store: st, Out: out}, st, out, session
}

// TestTurnKeepsPartialReplyWhenStreamClosesWithoutRunEnd is the first P0 case: a
// core that just stops. The text the user saw must be stored, marked
// interrupted, and kept out of the next prompt.
func TestTurnKeepsPartialReplyWhenStreamClosesWithoutRunEnd(t *testing.T) {
	app, st, out, session := newTestApp(t)
	closing := &scriptCore{script: func(ctx context.Context, out chan<- core.Event) {
		emit(ctx, out, core.Event{Type: core.EventRunStart, State: core.RunRunning})
		emit(ctx, out, core.Event{Type: core.EventTextDelta, Text: "半截"})
		emit(ctx, out, core.Event{Type: core.EventTextDelta, Text: "回复"})
		// No run.end: the channel closes here.
	}}
	app.Core = closing

	if err := app.turn(context.Background(), session.ID, "第一句"); err != nil {
		t.Fatalf("turn: %v", err)
	}

	turns, err := st.Turns(context.Background(), session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("stored %d turns, want 2: %+v", len(turns), turns)
	}
	if turns[0].Role != "user" || turns[0].Content != "第一句" || turns[0].Interrupted {
		t.Fatalf("user turn = %+v", turns[0])
	}
	if turns[1].Role != "assistant" || turns[1].Content != "半截回复" {
		t.Fatalf("assistant turn = %+v", turns[1])
	}
	if !turns[1].Interrupted {
		t.Fatal("assistant turn is not marked interrupted")
	}
	if !strings.Contains(out.String(), "没有收到 run.end") {
		t.Fatalf("output does not explain the interruption: %q", out.String())
	}

	// The half reply must not come back as context for the next turn.
	next := &scriptCore{script: func(ctx context.Context, out chan<- core.Event) {
		emit(ctx, out, core.Event{Type: core.EventTextDelta, Text: "ok"})
		emit(ctx, out, core.Event{Type: core.EventRunEnd, State: core.RunDone})
	}}
	app.Core = next
	if err := app.turn(context.Background(), session.ID, "第二句"); err != nil {
		t.Fatalf("second turn: %v", err)
	}
	if len(next.input.History) != 1 {
		t.Fatalf("history = %+v, want only the first user turn", next.input.History)
	}
	if next.input.History[0].Role != "user" || next.input.History[0].Content != "第一句" {
		t.Fatalf("history = %+v", next.input.History)
	}
}

// TestTurnKeepsPartialReplyWhenCoreSendsErrorEvent is the second P0 case: a core
// that emits text and then an error event with a serialisable code and message.
func TestTurnKeepsPartialReplyWhenCoreSendsErrorEvent(t *testing.T) {
	app, st, out, session := newTestApp(t)
	failing := &scriptCore{script: func(ctx context.Context, out chan<- core.Event) {
		emit(ctx, out, core.Event{Type: core.EventRunStart, State: core.RunRunning})
		emit(ctx, out, core.Event{Type: core.EventTextDelta, Text: "说到一半"})
		emit(ctx, out, core.Event{Type: core.EventError, Code: "upstream", Message: "连接被重置"})
		// A failed run that also never sends run.end.
	}}
	app.Core = failing

	if err := app.turn(context.Background(), session.ID, "讲个长的"); err != nil {
		t.Fatalf("turn: %v", err)
	}

	turns, err := st.Turns(context.Background(), session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("stored %d turns, want 2: %+v", len(turns), turns)
	}
	if !turns[1].Interrupted || turns[1].Content != "说到一半" {
		t.Fatalf("assistant turn = %+v", turns[1])
	}
	// The code and message must survive to the terminal; an error value would not.
	if !strings.Contains(out.String(), "upstream: 连接被重置") {
		t.Fatalf("output lost the error code/message: %q", out.String())
	}

	next := &scriptCore{script: func(ctx context.Context, out chan<- core.Event) {
		emit(ctx, out, core.Event{Type: core.EventTextDelta, Text: "ok"})
		emit(ctx, out, core.Event{Type: core.EventRunEnd, State: core.RunDone})
	}}
	app.Core = next
	if err := app.turn(context.Background(), session.ID, "再来"); err != nil {
		t.Fatalf("second turn: %v", err)
	}
	for _, message := range next.input.History {
		if message.Content == "说到一半" {
			t.Fatalf("interrupted reply leaked into history: %+v", next.input.History)
		}
	}
}

// TestTurnDropsEmptyReplyWhenRunFails: nothing was produced, so there is no reply
// to keep, and the user gets the reason as an error.
func TestTurnDropsEmptyReplyWhenRunFails(t *testing.T) {
	app, st, _, session := newTestApp(t)
	app.Core = &scriptCore{script: func(ctx context.Context, out chan<- core.Event) {
		emit(ctx, out, core.Event{Type: core.EventError, Code: "upstream", Message: "boom"})
	}}

	err := app.turn(context.Background(), session.ID, "第一句")
	if err == nil || !strings.Contains(err.Error(), "upstream: boom") {
		t.Fatalf("turn error = %v, want the core's code and message", err)
	}

	turns, err := st.Turns(context.Background(), session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	if len(turns) != 1 || turns[0].Role != "user" {
		t.Fatalf("turns = %+v, want only the user turn", turns)
	}
}

// TestTurnStoresCompleteReplyOnDone: the ordinary path still stores a reply that
// does reach the next context.
func TestTurnStoresCompleteReplyOnDone(t *testing.T) {
	app, st, _, session := newTestApp(t)
	app.Core = &scriptCore{script: func(ctx context.Context, out chan<- core.Event) {
		emit(ctx, out, core.Event{Type: core.EventRunStart, State: core.RunRunning})
		emit(ctx, out, core.Event{Type: core.EventTextDelta, Text: "完整回复"})
		emit(ctx, out, core.Event{Type: core.EventRunEnd, State: core.RunDone})
	}}

	if err := app.turn(context.Background(), session.ID, "第一句"); err != nil {
		t.Fatalf("turn: %v", err)
	}

	turns, err := st.Turns(context.Background(), session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	if len(turns) != 2 || turns[1].Interrupted || turns[1].Content != "完整回复" {
		t.Fatalf("turns = %+v", turns)
	}

	next := &scriptCore{script: func(ctx context.Context, out chan<- core.Event) {
		emit(ctx, out, core.Event{Type: core.EventTextDelta, Text: "ok"})
		emit(ctx, out, core.Event{Type: core.EventRunEnd, State: core.RunDone})
	}}
	app.Core = next
	if err := app.turn(context.Background(), session.ID, "第二句"); err != nil {
		t.Fatalf("second turn: %v", err)
	}
	if len(next.input.History) != 2 || next.input.History[1].Content != "完整回复" {
		t.Fatalf("history = %+v, want the complete reply included", next.input.History)
	}
}

// TestTurnSavesPartialReplyWhenContextCancelled covers Ctrl-C: the run is
// cancelled mid-stream, and the write must still land.
func TestTurnSavesPartialReplyWhenContextCancelled(t *testing.T) {
	app, st, out, session := newTestApp(t)
	blocking := &scriptCore{script: func(ctx context.Context, out chan<- core.Event) {
		emit(ctx, out, core.Event{Type: core.EventRunStart, State: core.RunRunning})
		emit(ctx, out, core.Event{Type: core.EventTextDelta, Text: "被中断的"})
		<-ctx.Done()
	}}
	app.Core = blocking

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.turn(ctx, session.ID, "长文本") }()

	// Cancel once the delta is out: the reply is already on screen.
	deadline := time.After(2 * time.Second)
	for {
		turns, err := st.Turns(context.Background(), session.ID)
		if err != nil {
			t.Fatalf("Turns: %v", err)
		}
		if len(turns) > 0 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("user turn never landed")
		case <-time.After(5 * time.Millisecond):
		}
	}
	time.Sleep(20 * time.Millisecond) // let the delta reach the transport
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("turn: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("turn did not return after cancellation")
	}

	turns, err := st.Turns(context.Background(), session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("stored %d turns, want 2: %+v", len(turns), turns)
	}
	if !turns[1].Interrupted {
		t.Fatalf("assistant turn = %+v, want interrupted", turns[1])
	}
	if turns[1].Content == "" {
		t.Fatal("partial reply was not saved")
	}
	if !strings.Contains(out.String(), "收到中断信号") {
		t.Fatalf("output does not report the interruption: %q", out.String())
	}
}

func TestSummarizeTerminalStates(t *testing.T) {
	cases := []struct {
		name     string
		sawEnd   bool
		endState core.RunState
		failed   bool
		code     string
		message  string
		want     runOutcome
		reason   string
	}{
		{name: "run.end done", sawEnd: true, endState: core.RunDone, want: outcomeDone},
		{name: "run.end failed", sawEnd: true, endState: core.RunFailed, code: "upstream", message: "boom", want: outcomeFailed, reason: "upstream: boom"},
		{name: "run.end aborted", sawEnd: true, endState: core.RunAborted, code: core.CodeCanceled, message: "context canceled", want: outcomeAborted, reason: "context canceled"},
		{name: "closed without run.end", want: outcomeAborted, reason: "没有收到 run.end"},
		{name: "error event without run.end", failed: true, code: "upstream", message: "boom", want: outcomeFailed, reason: "upstream: boom"},
		{name: "error event then done", sawEnd: true, endState: core.RunDone, failed: true, code: "upstream", message: "boom", want: outcomeFailed, reason: "upstream: boom"},
		{name: "unknown end state", sawEnd: true, endState: core.RunQueued, want: outcomeFailed, reason: "run.end 状态异常"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := summarize(tc.sawEnd, tc.endState, tc.failed, tc.code, tc.message)
			if got.outcome != tc.want {
				t.Fatalf("outcome = %v, want %v", got.outcome, tc.want)
			}
			if tc.reason != "" && !strings.Contains(got.reason, tc.reason) {
				t.Fatalf("reason = %q, want it to contain %q", got.reason, tc.reason)
			}
		})
	}
}

func TestDoctorNamesTheDatabaseAndMissingItems(t *testing.T) {
	st := newFakeStore()
	st.cfg = store.Config{Endpoint: "ws://10.0.0.5:9000", Namespace: "silphium_test", Database: "eval"}
	st.status = store.SchemaStatus{
		MissingIndexes: []string{"turn.turn_content_ft"},
		MissingFields:  []string{"turn.memories"},
	}
	out := &bytes.Buffer{}
	app := &App{Store: st, Out: out}

	err := app.Doctor(context.Background())
	if err == nil {
		t.Fatal("Doctor should return an error when the schema is missing")
	}
	if !errors.Is(err, ErrSchemaMissing) {
		t.Fatalf("errors.Is(err, ErrSchemaMissing) = false, err = %v", err)
	}

	// The error carries the shared description, and main prints it verbatim:
	// doctor must not need a second format for the same facts.
	want := st.status.Describe("ws://10.0.0.5:9000", "silphium_test", "eval")
	if got := err.Error(); got != want {
		t.Fatalf("error text differs from Describe:\ngot:\n%s\nwant:\n%s", got, want)
	}
	for _, text := range []string{"turn.memories", "ws://10.0.0.5:9000", "ns=silphium_test db=eval"} {
		if !strings.Contains(want, text) {
			t.Fatalf("error text missing %q:\n%s", text, want)
		}
	}
	// Doctor itself prints only the connection lines; the verdict goes out as
	// the error, which main prints once.
	if got := out.String(); strings.Contains(got, "缺少") || strings.Contains(got, "schema 未应用") {
		t.Fatalf("doctor printed the verdict and returned it; it would be shown twice:\n%s", got)
	}
}

func TestDoctorReadySaysAppliedWithDatabase(t *testing.T) {
	st := newFakeStore()
	st.cfg = store.Config{Endpoint: "ws://127.0.0.1:20180", Namespace: "silphium", Database: "main"}
	out := &bytes.Buffer{}
	app := &App{Store: st, Out: out}

	if err := app.Doctor(context.Background()); err != nil {
		t.Fatalf("Doctor: %v", err)
	}
	if !strings.Contains(out.String(), "schema: 已应用") ||
		!strings.Contains(out.String(), "ns=silphium db=main") {
		t.Fatalf("ready doctor output missing verdict or database:\n%s", out.String())
	}
}
