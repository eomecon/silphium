package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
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
	tidied      []tidyCall
}

// tidyCall is one /mem tidy --apply write, recorded for the assertions.
type tidyCall struct {
	ids     []string
	scope   string
	typ     string
	content string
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

func (m *fakeMemories) Tidy(_ context.Context, ids []string, scope, typ, content string) (string, error) {
	m.tidied = append(m.tidied, tidyCall{ids: ids, scope: scope, typ: typ, content: content})
	return "memory:tidied", nil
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

// tidyItems builds a mergeable cluster (three members, over the rune threshold).
func tidyItems(status string) []core.Item {
	base := "发版前要跑一遍 make test，本地手动跑，CI 上的结果不能代替这一步的手工确认和本地验证结论，" +
		"发布流程里默认保留这一步，不要因为流水线绿了就省略本地跑测试"
	return []core.Item{
		item("memory:t1", "person", "preference", status, base+"，别省略", 1),
		item("memory:t2", "person", "preference", status, base+"，不要省略", 2),
		item("memory:t3", "person", "preference", status, base+"，别跳过", 3),
	}
}

// fakeMerger records the clusters it was asked to rewrite.
type fakeMerger struct {
	calls [][]string
	reply string
	ok    bool
}

func (f *fakeMerger) Merge(_ context.Context, contents []string, scope, typ string) (string, bool) {
	f.calls = append(f.calls, contents)
	return f.reply, f.ok
}

// TestMemTidyDefaultsToDryRun: the destructive form has to be asked for. A
// dry-run lists the clusters, calls no model, and writes nothing.
func TestMemTidyDefaultsToDryRun(t *testing.T) {
	mem := &fakeMemories{candidates: tidyItems("candidate")}
	app, out := newMemoApp(t, mem)
	merger := &fakeMerger{ok: true, reply: "合并后的一条"}
	app.Merger = merger

	app.command(context.Background(), "/mem tidy")

	got := out.String()
	for _, want := range []string{"发现 1 个近义簇", "dry-run", "memory:t1", "memory:t2", "memory:t3",
		"合计", "再跑 /mem tidy --apply"} {
		if !strings.Contains(got, want) {
			t.Fatalf("/mem tidy output missing %q:\n%s", want, got)
		}
	}
	if len(merger.calls) != 0 {
		t.Fatalf("dry-run called the model %d times", len(merger.calls))
	}
	if len(mem.tidied) != 0 {
		t.Fatalf("dry-run wrote %d merged rows", len(mem.tidied))
	}
}

// TestMemTidyApplyShowsOldAndNew: --apply merges the cluster and prints the
// side-by-side the design requires.
func TestMemTidyApplyShowsOldAndNew(t *testing.T) {
	mem := &fakeMemories{candidates: tidyItems("candidate")}
	app, out := newMemoApp(t, mem)
	merger := &fakeMerger{ok: true, reply: "发版前要在本地手动跑一遍 make test"}
	app.Merger = merger

	app.command(context.Background(), "/mem tidy --apply")

	if len(merger.calls) != 1 {
		t.Fatalf("model calls = %d, want 1", len(merger.calls))
	}
	if len(merger.calls[0]) != 3 {
		t.Fatalf("cluster passed to the model = %v", merger.calls[0])
	}
	if len(mem.tidied) != 1 {
		t.Fatalf("tidy writes = %d, want 1", len(mem.tidied))
	}
	call := mem.tidied[0]
	if len(call.ids) != 3 || call.scope != "person" || call.typ != "preference" {
		t.Fatalf("tidy call = %+v", call)
	}
	if call.content != "发版前要在本地手动跑一遍 make test" {
		t.Fatalf("merged content = %q", call.content)
	}

	got := out.String()
	for _, want := range []string{"旧 3 条 → 新 1 条", "旧 [memory:t1]", "旧 [memory:t2]",
		"新 [memory:tidied]", "发版前要在本地手动跑一遍 make test", "候选", "/adopt <n> 入册后才生效"} {
		if !strings.Contains(got, want) {
			t.Fatalf("--apply output missing %q:\n%s", want, got)
		}
	}
}

// TestMemTidySkipsWhenTheRewriteFails: a model that cannot rewrite leaves the
// cluster untouched instead of writing a worse row.
func TestMemTidySkipsWhenTheRewriteFails(t *testing.T) {
	mem := &fakeMemories{candidates: tidyItems("candidate")}
	app, out := newMemoApp(t, mem)
	app.Merger = &fakeMerger{ok: false}

	app.command(context.Background(), "/mem tidy --apply")

	if len(mem.tidied) != 0 {
		t.Fatalf("a failed rewrite still wrote %d rows", len(mem.tidied))
	}
	if !strings.Contains(out.String(), "改写失败") {
		t.Fatalf("output:\n%s", out.String())
	}
}

// TestMemTidySeparatesCandidatesFromAdopted: the two statuses never merge in one
// pass, so an adopted cluster stays out of the candidate merge.
func TestMemTidySeparatesCandidatesFromAdopted(t *testing.T) {
	mem := &fakeMemories{
		candidates: tidyItems("candidate"),
		adopted: []core.Item{
			item("memory:a1", "person", "rule", "adopted", "规则一：中文文档用全角标点", 4),
			item("memory:a2", "person", "rule", "adopted", "规则二：提交信息用中文写清楚原因", 5),
			item("memory:a3", "person", "rule", "adopted", "规则三：不要主动 git push", 6),
		},
	}
	app, out := newMemoApp(t, mem)
	app.Merger = &fakeMerger{ok: true, reply: "不该发生"}

	app.command(context.Background(), "/mem tidy --apply")

	got := out.String()
	if !strings.Contains(got, "[candidate] person/preference") {
		t.Fatalf("candidate cluster missing:\n%s", got)
	}
	if strings.Contains(got, "[adopted]") {
		t.Fatalf("rules were clustered:\n%s", got)
	}
	if len(mem.tidied) != 1 {
		t.Fatalf("tidy writes = %d, want 1", len(mem.tidied))
	}
}

// TestProvenanceNamesTheTaskRun: a conclusion's provenance is the run, not the
// conversation; a reader looking it up needs the task_run id.
func TestProvenanceNamesTheTaskRun(t *testing.T) {
	withTask := item("memory:t", "project", "decision", "candidate", "README 改成一行的安装", 7)
	withTask.SourceTask = "task_run:abc"
	got := provenance(withTask)
	if !strings.Contains(got, "task_run:abc") || !strings.Contains(got, "第 7 轮") {
		t.Fatalf("provenance = %q", got)
	}

	taskOnly := item("memory:u", "project", "decision", "candidate", "x", 0)
	taskOnly.SourceTask = "task_run:def"
	if got := provenance(taskOnly); got != "来自 task_run:def" {
		t.Fatalf("provenance = %q", got)
	}
}

func TestPrintSessions(t *testing.T) {
	now := time.Now()
	sessions := []store.SessionSummary{
		{
			ID:           "session:abc123",
			Title:        "docs 分层与 Makefile",
			CreatedAt:    now.Add(-2 * time.Hour),
			LastActiveAt: now.Add(-2 * time.Hour),
			Turns:        12,
			Archived:     false,
		},
		{
			ID:           "session:def456",
			Title:        "向量检索调研",
			CreatedAt:    now.Add(-9 * 24 * time.Hour),
			LastActiveAt: now.Add(-9 * 24 * time.Hour),
			Turns:        3,
			Archived:     true,
		},
	}

	var buf strings.Builder
	PrintSessions(&buf, sessions)
	output := buf.String()

	// Check header
	if !strings.Contains(output, " #  会话") {
		t.Errorf("missing header: %s", output)
	}

	// Check first session
	if !strings.Contains(output, "session:abc123") {
		t.Errorf("missing session ID: %s", output)
	}
	if !strings.Contains(output, "docs 分层与 Makefile") {
		t.Errorf("missing title: %s", output)
	}
	if !strings.Contains(output, "12") {
		t.Errorf("missing turn count: %s", output)
	}
	if !strings.Contains(output, "2 小时前") {
		t.Errorf("missing relative time: %s", output)
	}
	if !strings.Contains(output, "活跃") {
		t.Errorf("missing status: %s", output)
	}

	// Check second session (archived)
	if !strings.Contains(output, "session:def456") {
		t.Errorf("missing second session ID: %s", output)
	}
	if !strings.Contains(output, "9 天前") {
		t.Errorf("missing relative time for second session: %s", output)
	}
	if !strings.Contains(output, "已归档") {
		t.Errorf("missing archived status: %s", output)
	}
}

func TestPrintSessionsEmpty(t *testing.T) {
	var buf strings.Builder
	PrintSessions(&buf, []store.SessionSummary{})
	output := buf.String()

	if !strings.Contains(output, "还没有任何会话") {
		t.Errorf("expected empty message, got: %s", output)
	}
}

func TestTruncateDisplay(t *testing.T) {
	tests := []struct {
		input    string
		maxCols  int
		expected string
	}{
		{"short", 10, "short"},
		{"exactly10c", 10, "exactly10c"},
		{"this is longer than 10", 10, "this is l…"},
		{"中文测试标题超过二十列", 10, "中文测试…"},    // 4 Chinese chars = 8 cols + "…" = 9 cols
		{"混合 mixed 标题", 10, "混合 mixe…"}, // "混合 " = 4 cols + "mixed" = 5 cols = 9 cols + "…" = 10 cols
	}

	for _, tt := range tests {
		result := truncateDisplay(tt.input, tt.maxCols)
		if result != tt.expected {
			t.Errorf("truncateDisplay(%q, %d) = %q, want %q", tt.input, tt.maxCols, result, tt.expected)
		}
	}
}

func TestRelativeTime(t *testing.T) {
	now := time.Now()
	tests := []struct {
		time     time.Time
		expected string
	}{
		{now.Add(-30 * time.Second), "刚刚"},
		{now.Add(-5 * time.Minute), "5 分钟前"},
		{now.Add(-2 * time.Hour), "2 小时前"},
		{now.Add(-3 * 24 * time.Hour), "3 天前"},
	}

	for _, tt := range tests {
		result := relativeTime(tt.time)
		if result != tt.expected {
			t.Errorf("relativeTime(%v) = %q, want %q", tt.time, result, tt.expected)
		}
	}
}

func TestListSessionsCommand(t *testing.T) {
	app, st, out, _ := newTestApp(t)

	// Create a few sessions with turns
	s1, _ := st.CreateSession(context.Background(), "会话一", "")
	if _, err := st.AppendTurn(context.Background(), s1.ID, "user", "问题一", false); err != nil {
		t.Fatalf("append turn: %v", err)
	}
	if _, err := st.AppendTurn(context.Background(), s1.ID, "assistant", "回答一", false); err != nil {
		t.Fatalf("append turn: %v", err)
	}

	s2, _ := st.CreateSession(context.Background(), "会话二", "")
	if _, err := st.AppendTurn(context.Background(), s2.ID, "user", "问题二", false); err != nil {
		t.Fatalf("append turn: %v", err)
	}

	// Run /sessions command
	app.Command(context.Background(), "/sessions")

	output := out.String()

	// Check that output contains session info
	if !strings.Contains(output, " #  会话") {
		t.Errorf("missing header: %s", output)
	}
	if !strings.Contains(output, s1.ID) {
		t.Errorf("missing first session: %s", output)
	}
	if !strings.Contains(output, s2.ID) {
		t.Errorf("missing second session: %s", output)
	}
	if !strings.Contains(output, "2") {
		t.Errorf("missing turn count for first session: %s", output)
	}
	if !strings.Contains(output, "1") {
		t.Errorf("missing turn count for second session: %s", output)
	}
}

// TestPrintPruneResultsDryRun: a dry run names what would go, says nothing was
// written, and never claims a session was released.
func TestPrintPruneResultsDryRun(t *testing.T) {
	results := []store.PruneResult{
		{SessionID: "session:abc123", Title: "docs 分层与 Makefile", Turns: 12},
		{SessionID: "session:def456", Title: "向量检索调研", Turns: 3},
	}
	var buf strings.Builder
	PrintPruneResults(&buf, results, false)
	got := buf.String()

	for _, want := range []string{
		"准备释放 2 个会话",
		"dry-run",
		"session:abc123",
		"docs 分层与 Makefile",
		"12 轮",
		"session:def456",
		"会释放",
		"没有改库，也没有写文件",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("dry-run output missing %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"已释放（", "导出:"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("dry-run output claims %q:\n%s", unwanted, got)
		}
	}
}

// TestPrintPruneResultsApply: a real pass shows the export path, the release
// state, and the reason a session was skipped.
func TestPrintPruneResultsApply(t *testing.T) {
	results := []store.PruneResult{
		{
			SessionID:  "session:abc123",
			Title:      "docs 分层与 Makefile",
			Turns:      12,
			Exported:   "var/archive/session:abc123.jsonl.gz",
			Archived:   true,
			SummaryLen: 84,
			Candidates: 2,
		},
		{
			SessionID: "session:def456",
			Title:     "向量检索调研",
			Turns:     3,
			Error:     "导出失败: 无权限",
		},
	}
	var buf strings.Builder
	PrintPruneResults(&buf, results, true)
	got := buf.String()

	for _, want := range []string{
		"释放 2 个会话",
		"session:abc123",
		"var/archive/session:abc123.jsonl.gz",
		"摘要: 84 字 · 候选 2 条",
		"已释放",
		"session:def456",
		"跳过: 导出失败: 无权限",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("apply output missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "没有改库") {
		t.Fatalf("apply output claims nothing changed:\n%s", got)
	}
}

// TestPrintPruneResultsEmpty: nothing to do is a sentence, not an empty table.
func TestPrintPruneResultsEmpty(t *testing.T) {
	var buf strings.Builder
	PrintPruneResults(&buf, nil, true)
	if !strings.Contains(buf.String(), "没有需要释放的会话") {
		t.Fatalf("output = %q", buf.String())
	}
}
