package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/core"
)

// fakeMemories records what the commands asked for.
type fakeMemories struct {
	candidates []core.Item
	adopted    []core.Item
	hits       []core.Item
	stale      []core.Item

	lastRecall  core.Query
	adoptedIDs  []string
	droppedIDs  []string
	proposals   []core.Candidate
	proposeSeen chan core.Candidate
	staleAge    time.Duration
}

func (m *fakeMemories) Candidates(context.Context, int) ([]core.Item, error) {
	return m.candidates, nil
}

func (m *fakeMemories) Adopted(context.Context, int) ([]core.Item, error) {
	return m.adopted, nil
}

func (m *fakeMemories) Recall(_ context.Context, q core.Query) ([]core.Item, error) {
	m.lastRecall = q
	return m.hits, nil
}

func (m *fakeMemories) Propose(_ context.Context, c core.Candidate) (string, error) {
	m.proposals = append(m.proposals, c)
	if m.proposeSeen != nil {
		m.proposeSeen <- c
	}
	return "memory:new", nil
}

func (m *fakeMemories) Adopt(_ context.Context, id string) error {
	m.adoptedIDs = append(m.adoptedIDs, id)
	return nil
}

func (m *fakeMemories) Drop(_ context.Context, id string) error {
	m.droppedIDs = append(m.droppedIDs, id)
	return nil
}

func (m *fakeMemories) Get(_ context.Context, id string) (core.Item, error) {
	for _, item := range m.adopted {
		if item.ID == id {
			return item, nil
		}
	}
	return core.Item{}, fmt.Errorf("not found: %s", id)
}

func (m *fakeMemories) Edit(_ context.Context, id, newContent string) (string, error) {
	return "memory:edited", nil
}

func (m *fakeMemories) Merge(_ context.Context, ids []string, mergedContent string) (string, error) {
	return "memory:merged", nil
}

func (m *fakeMemories) Forget(_ context.Context, id string) error {
	return nil
}

func (m *fakeMemories) Restore(_ context.Context, id string) error {
	return nil
}

func (m *fakeMemories) Pin(_ context.Context, id string) error {
	return nil
}

func (m *fakeMemories) Unpin(_ context.Context, id string) error {
	return nil
}

func (m *fakeMemories) StaleSuggest(_ context.Context, age time.Duration) ([]core.Item, error) {
	m.staleAge = age
	return m.stale, nil
}

func item(id, scope, typ, status, content string, seq int) core.Item {
	return core.Item{
		ID: id, Scope: scope, Type: typ, Status: status, Content: content,
		SourceTurn: "turn:t" + id, SourceSession: "session:s1", SourceSeq: seq,
	}
}

func newMemoApp(t *testing.T, mem *fakeMemories) (*App, *syncBuffer) {
	t.Helper()
	app, _, _, _ := newTestApp(t)
	out := &syncBuffer{}
	app.Out = out
	app.Memories = mem
	return app, out
}

func TestMemoAdoptAndDropByIndex(t *testing.T) {
	mem := &fakeMemories{candidates: []core.Item{
		item("memory:a", "person", "preference", "candidate", "中文文档统一使用中文标点", 3),
		item("memory:b", "project", "decision", "candidate", "发布只在周四进行", 5),
	}}
	app, out := newMemoApp(t, mem)
	ctx := context.Background()

	app.command(ctx, "/memo")
	got := out.String()
	for _, want := range []string{"候选（2）", "1.", "2.", "中文文档统一使用中文标点", "session:s1 第 3 轮", "memory:a"} {
		if !strings.Contains(got, want) {
			t.Fatalf("/memo output missing %q:\n%s", want, got)
		}
	}

	app.command(ctx, "/adopt 2")
	if len(mem.adoptedIDs) != 1 || mem.adoptedIDs[0] != "memory:b" {
		t.Fatalf("adopted = %v", mem.adoptedIDs)
	}
	if !strings.Contains(out.String(), "已入册 memory:b") {
		t.Fatalf("adopt output:\n%s", out.String())
	}

	// The list is consumed: a second action needs a fresh /memo.
	app.command(ctx, "/adopt 1")
	if len(mem.adoptedIDs) != 1 {
		t.Fatalf("adopted twice without a fresh list: %v", mem.adoptedIDs)
	}

	app.command(ctx, "/memo")
	app.command(ctx, "/drop 1")
	if len(mem.droppedIDs) != 1 || mem.droppedIDs[0] != "memory:a" {
		t.Fatalf("dropped = %v", mem.droppedIDs)
	}
}

func TestAdoptIndexValidation(t *testing.T) {
	mem := &fakeMemories{candidates: []core.Item{
		item("memory:a", "person", "fact", "candidate", "一句", 1),
	}}
	app, out := newMemoApp(t, mem)
	ctx := context.Background()

	app.command(ctx, "/adopt 1")
	if !strings.Contains(out.String(), "先 /memo") {
		t.Fatalf("adopt without a list:\n%s", out.String())
	}
	app.command(ctx, "/memo")
	app.command(ctx, "/adopt 9")
	if len(mem.adoptedIDs) != 0 || !strings.Contains(out.String(), "编号要在 1 到 1 之间") {
		t.Fatalf("out-of-range adopt: %v\n%s", mem.adoptedIDs, out.String())
	}
	app.command(ctx, "/adopt abc")
	if len(mem.adoptedIDs) != 0 {
		t.Fatalf("non-numeric adopt went through: %v", mem.adoptedIDs)
	}
}

func TestMemListsAdoptedWithIDs(t *testing.T) {
	mem := &fakeMemories{adopted: []core.Item{
		item("memory:keep", "person", "preference", "adopted", "中文文档统一使用中文标点", 3),
	}}
	app, out := newMemoApp(t, mem)

	app.command(context.Background(), "/mem")
	got := out.String()
	for _, want := range []string{"已入册（1）", "[memory:keep]", "中文文档统一使用中文标点", "第 3 轮"} {
		if !strings.Contains(got, want) {
			t.Fatalf("/mem output missing %q:\n%s", want, got)
		}
	}
}

func TestMemSearchUsesRecall(t *testing.T) {
	mem := &fakeMemories{hits: []core.Item{
		item("memory:hit", "person", "preference", "adopted", "中文文档统一使用中文标点", 3),
	}}
	app, out := newMemoApp(t, mem)

	app.command(context.Background(), "/mem --search 中文标点")
	if mem.lastRecall.Text != "中文标点" {
		t.Fatalf("recall query = %+v", mem.lastRecall)
	}
	if mem.lastRecall.Limit <= 0 {
		t.Fatalf("recall limit = %d", mem.lastRecall.Limit)
	}
	got := out.String()
	for _, want := range []string{"「中文标点」命中 1 条", "[memory:hit]", "第 3 轮"} {
		if !strings.Contains(got, want) {
			t.Fatalf("search output missing %q:\n%s", want, got)
		}
	}

	out = &syncBuffer{}
	app.Out = out
	app.command(context.Background(), "/mem --search")
	if !strings.Contains(out.String(), "用法") {
		t.Fatalf("empty search term:\n%s", out.String())
	}
}

func TestUnknownCommandPrintsUsage(t *testing.T) {
	app, out := newMemoApp(t, &fakeMemories{})
	app.command(context.Background(), "/nonsense")
	if !strings.Contains(out.String(), "/memo") {
		t.Fatalf("usage not printed:\n%s", out.String())
	}
}

func TestMemoWithoutMemoryLayer(t *testing.T) {
	app, _, out, _ := newTestApp(t)
	app.command(context.Background(), "/memo")
	if !strings.Contains(out.String(), "记忆未启用") {
		t.Fatalf("output = %q", out.String())
	}
}

// fakeExtractor proposes one fixed candidate.
type fakeExtractor struct {
	userText, reply string
	calls           int
}

func (e *fakeExtractor) Candidates(_ context.Context, userText, reply string) []core.Candidate {
	e.calls++
	e.userText, e.reply = userText, reply
	return []core.Candidate{{Scope: "person", Type: "preference", Content: "中文文档统一使用中文标点"}}
}

// TestTurnProposesCandidatesInBackground: a completed turn feeds the extractor,
// and what it proposes is written as a candidate with the assistant turn as its
// source, on a context that outlives the turn.
func TestTurnProposesCandidatesInBackground(t *testing.T) {
	app, st, _, session := newTestApp(t)
	app.Core = &scriptCore{script: func(ctx context.Context, out chan<- core.Event) {
		emit(ctx, out, core.Event{Type: core.EventRunStart, State: core.RunRunning})
		emit(ctx, out, core.Event{Type: core.EventTextDelta, Text: "好的，我记下了"})
		emit(ctx, out, core.Event{Type: core.EventRunEnd, State: core.RunDone})
	}}
	mem := &fakeMemories{proposeSeen: make(chan core.Candidate, 1)}
	ext := &fakeExtractor{}
	app.Memories = mem
	app.Extractor = ext

	if err := app.turn(context.Background(), session.ID, "我们约定所有中文文档用中文标点"); err != nil {
		t.Fatalf("turn: %v", err)
	}

	select {
	case got := <-mem.proposeSeen:
		if got.Scope != "person" || !strings.Contains(got.Content, "中文标点") {
			t.Fatalf("proposed = %+v", got)
		}
		turns, err := st.Turns(context.Background(), session.ID)
		if err != nil {
			t.Fatalf("Turns: %v", err)
		}
		if len(turns) != 2 || got.SourceTurn != turns[1].ID {
			t.Fatalf("source turn = %q, assistant turn = %+v", got.SourceTurn, turns)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no candidate was proposed after a completed turn")
	}
	if ext.userText == "" || !strings.Contains(ext.reply, "记下了") {
		t.Fatalf("extractor got user=%q reply=%q", ext.userText, ext.reply)
	}
}

// TestInterruptedTurnIsNotMined: a half answer says nothing reliable, so it must
// not reach the extractor.
func TestInterruptedTurnIsNotMined(t *testing.T) {
	app, _, _, session := newTestApp(t)
	app.Core = &scriptCore{script: func(ctx context.Context, out chan<- core.Event) {
		emit(ctx, out, core.Event{Type: core.EventTextDelta, Text: "半截"})
		// No run.end: stored as interrupted.
	}}
	seen := make(chan core.Candidate, 1)
	ext := &fakeExtractor{}
	app.Memories = &fakeMemories{proposeSeen: seen}
	app.Extractor = ext

	if err := app.turn(context.Background(), session.ID, "我们约定……"); err != nil {
		t.Fatalf("turn: %v", err)
	}
	select {
	case got := <-seen:
		t.Fatalf("interrupted turn produced a candidate: %+v", got)
	case <-time.After(200 * time.Millisecond):
	}
	if ext.calls != 0 {
		t.Fatalf("extractor ran %d times on an interrupted turn", ext.calls)
	}
}
