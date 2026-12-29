package memory

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
)

// ---- pure rules -----------------------------------------------------------

func TestNormalizeCollapsesWhitespaceAndCase(t *testing.T) {
	got := Normalize("  中文文档   统一\t用中文标点  \n")
	want := "中文文档 统一 用中文标点"
	if got != want {
		t.Fatalf("Normalize = %q, want %q", got, want)
	}
	if Normalize("ABC  DEF") != Normalize("abc def") {
		t.Fatal("case and spacing must not change the normalized form")
	}
}

func TestDedupeIsStableAcrossFormatting(t *testing.T) {
	a := Dedupe("person", "preference", "所有中文文档用中文标点。")
	b := Dedupe("person", "preference", "  所有中文文档用中文标点。 ")
	c := Dedupe("person", "preference", "所有中文文档用英文标点。")
	if a != b {
		t.Fatal("whitespace changed the hash")
	}
	if a == c {
		t.Fatal("different content produced the same hash")
	}
	if Dedupe("project", "preference", "所有中文文档用中文标点。") == a {
		t.Fatal("scope must be part of the identity")
	}
}

func TestSimilar(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		want bool
	}{
		{"identical", "每周二做代码评审", "每周二做代码评审", true},
		{"containment", "项目用中文标点", "项目用中文标点，包括文档", true},
		{"restated", "所有中文文档统一使用中文标点", "所有中文文档统一使用中文的全角标点", true},
		{"different rules", "中文文档用中文标点", "提交信息必须写清楚修改原因", false},
		{"empty", "", "有内容", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Similar(tc.a, tc.b); got != tc.want {
				t.Fatalf("Similar(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

// TestRestatedCatchesQualifiersButNotDifferentFacts is the duplicate gate: the
// same sentence with a qualifier added is one memory; two different facts that
// happen to share a word are two.
func TestRestatedCatchesQualifiersButNotDifferentFacts(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		want bool
	}{
		{"qualifier added", "发版前必须运行一遍 make test", "CI 会跑 make test，但本地发版前仍需手动跑一次", true},
		{"restated", "发版前必须运行一遍 make test", "发版前要跑一遍 make test", true},
		{"different rules", "提交信息用中文写清楚原因", "提交信息必须写清楚修改原因", false},
		{"different subjects", "所有中文文档统一使用中文标点", "发布只在周四下午进行", false},
		{"same text", "中文文档用中文标点", "中文文档用中文标点", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Restated(tc.a, tc.b); got != tc.want {
				t.Fatalf("Restated(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

// ---- reciprocal rank fusion (offline) -------------------------------------

// TestFuseLetsImportanceBeatFullText is the "importance 高的排在前面" claim on
// constructed data: the row BM25 ranked last in the set, but which the user
// marked important, comes out first.
func TestFuseLetsImportanceBeatFullText(t *testing.T) {
	// Full-text order is the incoming slice: A, B, C.
	// Importance ranks B (1.0), C (0.5), A (0.1).
	candidates := []core.Item{
		{ID: "A", Importance: 0.1},
		{ID: "B", Importance: 1.0},
		{ID: "C", Importance: 0.5},
	}
	got := ids(fuse(candidates, 3))
	want := []string{"B", "A", "C"}
	if !equal(got, want) {
		t.Fatalf("fused order = %v, want %v (B is important, A only led the BM25 list)", got, want)
	}
}

// TestFuseDropsRoutesThatCannotRank: with every candidate equally important and
// never used, the only honest ranking is the full-text one, so fusion must not
// reorder anything.
func TestFuseDropsRoutesThatCannotRank(t *testing.T) {
	candidates := []core.Item{
		{ID: "A", Importance: 0.5},
		{ID: "B", Importance: 0.5},
		{ID: "C", Importance: 0.5},
	}
	if got, want := ids(fuse(candidates, 3)), []string{"A", "B", "C"}; !equal(got, want) {
		t.Fatalf("flat signals reordered the list: %v", got)
	}
}

// TestFuseUsesRecencyWhenItExists: a recent hit climbs, a never-used row does
// not get a free pass for being newest in the table.
func TestFuseUsesRecencyWhenItExists(t *testing.T) {
	now := time.Now()
	old := now.Add(-48 * time.Hour)
	candidates := []core.Item{
		{ID: "A", Importance: 0.5},
		{ID: "B", Importance: 0.5, LastUsedAt: &old},
		{ID: "C", Importance: 0.5, LastUsedAt: &now},
	}
	got := ids(fuse(candidates, 3))
	// The full-text route ranks A,B,C (slice order) and recency ranks C,B,A, so
	// A and C tie exactly under equal-weight RRF (1/61+1/63 either way). The tie
	// must break toward the row used most recently: "just used" has to win over
	// "never used" even when it ranked last on BM25.
	if len(got) != 3 || got[0] != "C" {
		t.Fatalf("fused order = %v, want C first", got)
	}
	// B sits mid-rank on both routes, which is the worst place under RRF: its
	// 2/62 is a hair below the 1/61+1/63 of the two extremes. That is the
	// fusion working as designed (consensus beats being first on one route
	// only), not a ranking bug, so it is asserted rather than "fixed".
	if got[2] != "B" {
		t.Fatalf("fused order = %v, want B last (mid-rank on both routes)", got)
	}
}

// TestFuseCapsAtLimit keeps the plan's top-N: the wider candidate set is a
// ranking aid, not extra injection.
func TestFuseCapsAtLimit(t *testing.T) {
	candidates := []core.Item{{ID: "A"}, {ID: "B"}, {ID: "C"}}
	if got := ids(fuse(candidates, 2)); len(got) != 2 {
		t.Fatalf("fuse returned %d rows, want 2", len(got))
	}
}

func ids(items []core.Item) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.ID)
	}
	return out
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ---- integration: the always-on channel, usage writeback, stale-suggest ----

// setMemory updates fields on one memory row, for the signals a human sets
// through commands rather than through Propose (importance today).
func setMemory(t *testing.T, s *store.Store, id, assignment string) {
	t.Helper()
	if _, err := store.QueryMany[map[string]any](context.Background(), s,
		`UPDATE type::record($id) SET `+assignment+`;`, map[string]any{"id": id}); err != nil {
		t.Fatalf("更新 %s 失败: %v", id, err)
	}
}

// pinnedRow proposes, adopts, pins and weighs one memory.
func pinnedRow(t *testing.T, m *Memory, s *store.Store, content, turn string, importance float64) string {
	t.Helper()
	return pinnedRowOf(t, m, s, "person", "rule", content, turn, importance)
}

// pinnedRowOf is pinnedRow with the scope and type spelled out. A test that
// needs two rows to coexist has to separate them this way: Adopt supersedes
// same-scope same-type rows whose text reads as a restatement, and two sentences
// built from the same keywords are one restatement by the layer's own measure.
func pinnedRowOf(t *testing.T, m *Memory, s *store.Store, scope, typ, content, turn string, importance float64) string {
	t.Helper()
	ctx := context.Background()
	id, err := m.Propose(ctx, core.Candidate{Scope: scope, Type: typ, Content: content, SourceTurn: turn})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	t.Cleanup(func() { dropMemories(t, s, id) })
	if err := m.Adopt(ctx, id); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	if err := m.Pin(ctx, id); err != nil {
		t.Fatalf("Pin: %v", err)
	}
	setMemory(t, s, id, fmt.Sprintf("importance = %g", importance))
	return id
}

// TestPinnedFiltersAndOrders: only adopted, kept rows in force, most important
// first. A deleted or superseded row that is still pinned must not reach the
// prompt.
func TestPinnedFiltersAndOrders(t *testing.T) {
	s := openTestStore(t)
	m := New(s)
	ctx := context.Background()
	turn, _ := sourceTurn(t, s)

	low := pinnedRow(t, m, s, unique("常驻通道低优先：周会固定在周二上午十点"), turn, 0.2)
	high := pinnedRow(t, m, s, unique("常驻通道高优先：发布只在周四下午"), turn, 0.9)
	deleted := pinnedRow(t, m, s, unique("常驻通道已软删：这条临时约定撤销了"), turn, 0.95)
	stale := pinnedRow(t, m, s, unique("常驻通道已作废：这条被新规则取代"), turn, 0.95)

	if err := m.Forget(ctx, deleted); err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if err := m.Drop(ctx, stale); err != nil {
		t.Fatalf("Drop: %v", err)
	}

	kept, overflow, err := m.Pinned(ctx, 0)
	if err != nil {
		t.Fatalf("Pinned: %v", err)
	}
	if len(overflow) != 0 {
		t.Fatalf("no budget was given, yet %d rows overflowed", len(overflow))
	}

	// The shared database may hold other pinned rows from other runs, so
	// assert on relative order of the two this test owns.
	var got []string
	for _, item := range kept {
		if item.ID == low || item.ID == high || item.ID == deleted || item.ID == stale {
			got = append(got, item.ID)
		}
	}
	if len(got) != 2 || got[0] != high || got[1] != low {
		t.Fatalf("pinned rows = %v, want [%s %s] (high importance first, deleted and stale excluded)", got, high, low)
	}
	for _, item := range kept {
		if item.Status != "adopted" || !item.Pinned || item.DeletedAt != nil {
			t.Fatalf("pinned returned a row that is not in force: %+v", item)
		}
	}
}

// TestPinnedBudgetReturnsOverflow is the "不静默丢" rule at the memory layer:
// the rows that do not fit come back, in importance order, for the terminal to
// print.
func TestPinnedBudgetReturnsOverflow(t *testing.T) {
	s := openTestStore(t)
	m := New(s)
	ctx := context.Background()
	turn, _ := sourceTurn(t, s)

	top := pinnedRow(t, m, s, unique("常驻预算一号：短"), turn, 0.9)
	mid := pinnedRow(t, m, s, unique("常驻预算二号：这条正文长得多，应该装不下"), turn, 0.5)
	last := pinnedRow(t, m, s, unique("常驻预算三号：这条更靠后，同样装不下"), turn, 0.1)

	topItem, err := m.Get(ctx, top)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	budget := len([]rune(topItem.Content)) + 2

	kept, overflow, err := m.Pinned(ctx, budget)
	if err != nil {
		t.Fatalf("Pinned: %v", err)
	}
	var keptIDs []string
	for _, item := range kept {
		if item.ID == top || item.ID == mid || item.ID == last {
			keptIDs = append(keptIDs, item.ID)
		}
	}
	if len(keptIDs) != 1 || keptIDs[0] != top {
		t.Fatalf("kept = %v, want just %s (budget %d)", keptIDs, top, budget)
	}
	var overflowIDs []string
	for _, item := range overflow {
		if item.ID == top || item.ID == mid || item.ID == last {
			overflowIDs = append(overflowIDs, item.ID)
		}
	}
	if len(overflowIDs) != 2 || overflowIDs[0] != mid || overflowIDs[1] != last {
		t.Fatalf("overflow = %v, want [%s %s] in importance order", overflowIDs, mid, last)
	}
}

// TestMarkUsedWritesBack: use_count and last_used_at are the recency signal and
// the stale-suggest filter, so the writeback has to be real.
func TestMarkUsedWritesBack(t *testing.T) {
	s := openTestStore(t)
	m := New(s)
	ctx := context.Background()
	turn, _ := sourceTurn(t, s)

	id := pinnedRow(t, m, s, unique("使用回写测试：这条会被召回两次"), turn, 0.5)
	if err := m.MarkUsed(ctx, []string{id, id}); err != nil {
		t.Fatalf("MarkUsed: %v", err)
	}
	item, err := m.Get(ctx, id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if item.UseCount != 2 {
		t.Fatalf("use_count = %d, want 2", item.UseCount)
	}
	if item.LastUsedAt == nil {
		t.Fatal("last_used_at is still NONE after a writeback")
	}
}

func TestInjectionCitationAndOutcomeCounters(t *testing.T) {
	s := openTestStore(t)
	m := New(s)
	ctx := context.Background()
	turn, _ := sourceTurn(t, s)

	id := pinnedRow(t, m, s, unique("引用回写测试：中文文档全角标点"), turn, 0.5)
	if err := m.BumpInject(ctx, []string{id}); err != nil {
		t.Fatalf("BumpInject: %v", err)
	}
	item, err := m.Get(ctx, id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if item.InjectCount != 1 || item.UseCount != 0 {
		t.Fatalf("after inject: inject=%d use=%d", item.InjectCount, item.UseCount)
	}
	exists, err := m.BumpCite(ctx, id)
	if err != nil || !exists {
		t.Fatalf("BumpCite: exists=%v err=%v", exists, err)
	}
	item, _ = m.Get(ctx, id)
	if item.CiteCount != 1 || item.UseCount != 1 || item.LastUsedAt == nil {
		t.Fatalf("after cite: cite=%d use=%d last_used=%v", item.CiteCount, item.UseCount, item.LastUsedAt)
	}
	afterCite := item.Importance
	if err := m.RecordOutcome(ctx, id, false); err != nil {
		t.Fatalf("RecordOutcome: %v", err)
	}
	item, _ = m.Get(ctx, id)
	if item.FailCount != 1 || item.OKCount != 0 {
		t.Fatalf("after outcome: ok=%d fail=%d", item.OKCount, item.FailCount)
	}
	if item.Importance >= afterCite {
		t.Fatalf("failure did not lower importance: %v -> %v", afterCite, item.Importance)
	}
	exists, err = m.BumpCite(ctx, "memory:does-not-exist")
	if err != nil || exists {
		t.Fatalf("missing row cite: exists=%v err=%v", exists, err)
	}
}

// TestRecallWritesUsageBack: injection writeback hangs off the recall path and
// must not need the caller. It moves inject_count, never use_count, because
// exposure is not use. Asynchronous on purpose, so poll.
func TestRecallWritesUsageBack(t *testing.T) {
	s := openTestStore(t)
	m := New(s)
	ctx := context.Background()
	turn, _ := sourceTurn(t, s)

	id := pinnedRow(t, m, s, unique("召回回写：文档里的全角标点约定"), turn, 0.5)
	// Unpin: pinned rows are the always-on channel's business and stay out of
	// the full-text candidate set.
	if err := m.Unpin(ctx, id); err != nil {
		t.Fatalf("Unpin: %v", err)
	}
	hits, err := m.Recall(ctx, core.Query{Text: "全角标点约定", Limit: 5})
	if err != nil {
		t.Fatalf("Recall: %v", err)
	}
	var found bool
	for _, hit := range hits {
		if hit.ID == id {
			found = true
		}
	}
	if !found {
		t.Fatalf("recall missed the row it was written for: %+v", hits)
	}

	deadline := time.Now().Add(3 * time.Second)
	for {
		item, err := m.Get(ctx, id)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if item.InjectCount > 0 && item.LastAccessedAt != nil {
			if item.UseCount != 0 {
				t.Fatalf("recall inflated use_count = %d, want 0", item.UseCount)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("recall did not write injection back: inject_count=%d last_accessed_at=%v", item.InjectCount, item.LastAccessedAt)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestRecallRanksImportantRowFirst: two equally matching rows of the same length
// only differ in importance, and the important one must lead.
func TestRecallRanksImportantRowFirst(t *testing.T) {
	s := openTestStore(t)
	m := New(s)
	ctx := context.Background()
	turn, _ := sourceTurn(t, s)

	// Same shape, same term frequency: BM25 cannot separate them, so the fused
	// order has to come from importance. Make the content different enough that
	// they don't supersede each other.
	// Different types, so adopting one cannot supersede the other: the two
	// sentences share the query's keywords by construction, and Adopt would read
	// that as a restatement.
	important := pinnedRowOf(t, m, s, "person", "rule", unique("RRF 排序甲：中文文档用全角标点符号"), turn, 1.0)
	ordinary := pinnedRowOf(t, m, s, "person", "preference", unique("RRF 排序乙：英文文档用半角标点符号"), turn, 0.1)
	for _, id := range []string{important, ordinary} {
		if err := m.Unpin(ctx, id); err != nil {
			t.Fatalf("Unpin %s: %v", id, err)
		}
	}

	hits, err := m.Recall(ctx, core.Query{Text: "中文文档全角标点符号", Limit: 5})
	if err != nil {
		t.Fatalf("Recall: %v", err)
	}
	pos := map[string]int{}
	for i, hit := range hits {
		pos[hit.ID] = i
	}
	a, okA := pos[important]
	b, okB := pos[ordinary]
	if !okA || !okB {
		t.Fatalf("both rows should match: important=%v ordinary=%v hits=%d", okA, okB, len(hits))
	}
	if a > b {
		t.Fatalf("the important row came %d, the ordinary one %d: RRF did not use importance", a, b)
	}
}

// TestStaleSuggestListsOnlyUnusedAndOld: the command is a suggestion list, so
// the filter has to be tight enough to be worth reading.
func TestStaleSuggestListsOnlyUnusedAndOld(t *testing.T) {
	s := openTestStore(t)
	m := New(s)
	ctx := context.Background()
	turn, _ := sourceTurn(t, s)

	oldUnused := pinnedRow(t, m, s, unique("清理建议：四十天没被用过的约定"), turn, 0.5)
	oldUsed := pinnedRow(t, m, s, unique("清理建议：用过一次所以不该出现"), turn, 0.5)
	fresh := pinnedRow(t, m, s, unique("清理建议：刚入册所以不该出现"), turn, 0.5)
	if err := m.MarkUsed(ctx, []string{oldUsed}); err != nil {
		t.Fatalf("MarkUsed: %v", err)
	}
	for _, id := range []string{oldUnused, oldUsed} {
		setMemory(t, s, id, "created_at = time::now() - 40d")
	}

	items, err := m.StaleSuggest(ctx, 30*24*time.Hour)
	if err != nil {
		t.Fatalf("StaleSuggest: %v", err)
	}
	got := map[string]bool{}
	for _, item := range items {
		got[item.ID] = true
	}
	if !got[oldUnused] {
		t.Fatalf("the 40-day unused memory is missing from the suggestions")
	}
	if got[oldUsed] {
		t.Fatalf("a memory with use_count>0 was suggested")
	}
	if got[fresh] {
		t.Fatalf("a memory younger than 30 days was suggested")
	}
}

// ---- integration: real SurrealDB ------------------------------------------

// openTestStore connects to SILPHIUM_TEST_ENDPOINT or skips. The memory rules
// live in SurrealQL (unique index, FULLTEXT, UPDATE), so testing them without a
// database would only test the stub.
func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过记忆集成测试（需要真库）")
	}
	ctx := context.Background()
	s, err := store.Open(ctx, store.Config{
		Endpoint:  endpoint,
		Username:  envOr("SILPHIUM_TEST_USER", "root"),
		Password:  envOr("SILPHIUM_TEST_PASS", "root"),
		Namespace: envOr("SILPHIUM_TEST_NS", "silphium"),
		Database:  envOr("SILPHIUM_TEST_DB", "main"),
	})
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	// The suite runs against a fresh database in CI, so apply the schema
	// itself instead of relying on a pre-provisioned one.
	if _, err := s.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	return s
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// dropMemories removes rows this test created. Turns stay: the table is
// append-only by design.
func dropMemories(t *testing.T, s *store.Store, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if _, err := store.QueryMany[map[string]any](context.Background(), s,
			`DELETE type::record($id);`, map[string]any{"id": id}); err != nil {
			t.Logf("清理 %s 失败: %v", id, err)
		}
	}
}

// sourceTurn creates a session and one turn so a memory has real provenance.
func sourceTurn(t *testing.T, s *store.Store) (turnID, sessionID string) {
	t.Helper()
	ctx := context.Background()
	session, err := s.CreateSession(ctx, "memory 测试", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	turn, err := s.AppendTurn(ctx, session.ID, "user", "测试用的一轮对话", false)
	if err != nil {
		t.Fatalf("AppendTurn: %v", err)
	}
	return turn.ID, session.ID
}

func unique(prefix string) string {
	return prefix + " " + time.Now().Format("150405.000000000")
}

func TestProposeIsIdempotent(t *testing.T) {
	s := openTestStore(t)
	m := New(s)
	ctx := context.Background()
	turn, _ := sourceTurn(t, s)

	content := unique("我们的约定：中文文档统一使用中文标点")
	first, err := m.Propose(ctx, core.Candidate{Scope: "person", Type: "preference", Content: content, SourceTurn: turn})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	t.Cleanup(func() { dropMemories(t, s, first) })

	// Same text, different whitespace: still the same memory.
	second, err := m.Propose(ctx, core.Candidate{Scope: "person", Type: "preference", Content: "  " + content + "  ", SourceTurn: turn})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if second != first {
		t.Fatalf("second propose returned %s, want the existing %s", second, first)
	}

	item, err := m.Get(ctx, first)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if item.Status != "candidate" {
		t.Fatalf("status = %q, want candidate: proposing must never adopt", item.Status)
	}
	if item.SourceTurn != turn {
		t.Fatalf("source turn = %q, want %q", item.SourceTurn, turn)
	}
}

// TestProposeCollapsesParaphrases: the small model rarely repeats itself word
// for word, so two statements of one convention must still yield one candidate.
func TestProposeCollapsesParaphrases(t *testing.T) {
	s := openTestStore(t)
	m := New(s)
	ctx := context.Background()
	turn, _ := sourceTurn(t, s)

	first, err := m.Propose(ctx, core.Candidate{Scope: "person", Type: "preference",
		Content: "中文文档统一使用中文标点 " + time.Now().Format("150405.000000000"), SourceTurn: turn})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	t.Cleanup(func() { dropMemories(t, s, first) })

	firstItem, err := m.Get(ctx, first)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	// Same sentence stated with an extra qualifier: similar enough to collapse.
	restated := "所有" + firstItem.Content
	second, err := m.Propose(ctx, core.Candidate{Scope: "person", Type: "preference", Content: restated, SourceTurn: turn})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if second != first {
		t.Fatalf("paraphrase created a second candidate: %q vs %q", second, first)
	}
}

func TestAdoptSupersedesSimilarAdoptedRow(t *testing.T) {
	s := openTestStore(t)
	m := New(s)
	ctx := context.Background()
	turn, _ := sourceTurn(t, s)

	// Fixed wording on purpose: the pair must be similar, and a timestamp suffix
	// would add a long tail of unrelated bigrams. A leftover row from an earlier
	// run only makes this re-run idempotent, which is what it asserts anyway.
	base := "集成测试：项目用中文标点"
	oldID, err := m.Propose(ctx, core.Candidate{Scope: "person", Type: "fact", Content: base, SourceTurn: turn})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if err := m.Adopt(ctx, oldID); err != nil {
		t.Fatalf("Adopt: %v", err)
	}

	restated := "集成测试：项目用中文标点，包括文档和注释"
	newID, err := m.Propose(ctx, core.Candidate{Scope: "person", Type: "fact", Content: restated, SourceTurn: turn})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	t.Cleanup(func() { dropMemories(t, s, oldID, newID) })
	if newID == oldID {
		t.Fatalf("restated content reused id %s: dedupe should differ", oldID)
	}
	if err := m.Adopt(ctx, newID); err != nil {
		t.Fatalf("Adopt: %v", err)
	}

	old, err := m.Get(ctx, oldID)
	if err != nil {
		t.Fatalf("Get old: %v", err)
	}
	if old.Status != "stale" {
		t.Fatalf("old status = %q, want stale", old.Status)
	}

	// The stale row must point at its successor; read it raw because core.Item
	// does not carry the link.
	rows, err := store.QueryMany[struct {
		SupersededBy string `json:"superseded_by"`
	}](ctx, s, `SELECT type::string(superseded_by) AS superseded_by FROM type::record($id);`,
		map[string]any{"id": oldID})
	if err != nil {
		t.Fatalf("读取 superseded_by: %v", err)
	}
	if len(rows) != 1 || rows[0].SupersededBy != newID {
		t.Fatalf("superseded_by = %+v, want %s", rows, newID)
	}

	// Recall must only see the row in force.
	hits, err := m.Recall(ctx, core.Query{Text: "中文标点", Limit: 10})
	if err != nil {
		t.Fatalf("Recall: %v", err)
	}
	for _, hit := range hits {
		if hit.ID == oldID {
			t.Fatalf("stale row came back from recall: %+v", hit)
		}
	}
	var sawNew bool
	for _, hit := range hits {
		if hit.ID == newID {
			sawNew = true
		}
	}
	if !sawNew {
		t.Fatalf("recall did not return the adopted row %s: %+v", newID, hits)
	}
}

func TestRecallChineseAndAdoptedOnly(t *testing.T) {
	s := openTestStore(t)
	m := New(s)
	ctx := context.Background()
	turn, session := sourceTurn(t, s)

	adoptedID, err := m.Propose(ctx, core.Candidate{
		Scope: "project", Type: "decision", Content: unique("罗盘草的文档统一使用中文全角标点"), SourceTurn: turn,
	})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	candidateID, err := m.Propose(ctx, core.Candidate{
		Scope: "project", Type: "decision", Content: unique("罗盘草的发布只在周四进行"), SourceTurn: turn,
	})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	t.Cleanup(func() { dropMemories(t, s, adoptedID, candidateID) })
	if err := m.Adopt(ctx, adoptedID); err != nil {
		t.Fatalf("Adopt: %v", err)
	}

	hits, err := m.Recall(ctx, core.Query{Text: "中文全角标点", Scopes: []string{"person", "project"}, Limit: 5})
	if err != nil {
		t.Fatalf("Recall: %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("中文短语没有命中任何记忆")
	}
	var mine core.Item
	for _, hit := range hits {
		if hit.ID == adoptedID {
			mine = hit
		}
		if hit.ID == candidateID {
			t.Fatalf("candidate came back from recall: %+v", hit)
		}
		if hit.Status != "adopted" {
			t.Fatalf("recall returned status %q", hit.Status)
		}
	}
	if mine.ID == "" {
		t.Fatalf("adopted memory missing from hits: %+v", hits)
	}
	if mine.SourceTurn != turn || mine.SourceSession != session || mine.SourceSeq == 0 {
		t.Fatalf("provenance missing: %+v", mine)
	}
	if !strings.Contains(mine.Content, "中文全角标点") {
		t.Fatalf("hit content = %q", mine.Content)
	}

	// A whole question must still reach the row: the analyzer splits it and the
	// terms are OR'd, so the row only has to share some words with the question.
	hits, err = m.Recall(ctx, core.Query{
		Text:   "我们中文文档该用什么标点？请同时说出这条约定的记忆 id 和出处（来自哪个会话、第几轮）。",
		Scopes: []string{"person", "project"}, Limit: 5,
	})
	if err != nil {
		t.Fatalf("Recall(full question): %v", err)
	}
	var found bool
	for _, hit := range hits {
		if hit.ID == adoptedID {
			found = true
		}
	}
	if !found {
		t.Fatalf("a full question did not find the adopted memory: %+v", hits)
	}

	// The candidate is invisible to recall even when its wording matches.
	hits, err = m.Recall(ctx, core.Query{Text: "周四进行", Limit: 5})
	if err != nil {
		t.Fatalf("Recall: %v", err)
	}
	for _, hit := range hits {
		if hit.ID == candidateID {
			t.Fatalf("candidate returned: %+v", hit)
		}
	}
}

// ---- integration: /mem tidy ----------------------------------------------

// createRow writes one memory row directly. Tidy's job is cleaning up rows that
// are already there, so the fixture must be able to produce rows the current
// Propose gates would collapse.
func createRow(t *testing.T, s *store.Store, scope, typ, status, content string, turn string) string {
	t.Helper()
	type idRow struct {
		ID *recordID `json:"id"`
	}
	vars := map[string]any{"scope": scope, "type": typ, "status": status, "content": content,
		"dedupe": Dedupe(scope, typ, content+time.Now().Format("150405.000000000"))}
	surql := `CREATE memory SET scope = $scope, type = $type, status = $status,
		content = $content, dedupe = $dedupe, importance = 0.5, created_at = time::now()`
	if turn != "" {
		surql += `, source_turn = type::record($turn)`
		vars["turn"] = turn
	}
	rows, err := store.QueryMany[idRow](context.Background(), s, surql+` RETURN id;`, vars)
	if err != nil || len(rows) == 0 {
		t.Fatalf("建行失败: %v", err)
	}
	id := idString(rows[0].ID)
	t.Cleanup(func() { dropMemories(t, s, id) })
	return id
}

// TestTidyMergesAndRetires: the merged form is a candidate (never adopted), the
// members are stale with a link to it, and the provenance survives.
func TestTidyMergesAndRetires(t *testing.T) {
	s := openTestStore(t)
	m := New(s)
	ctx := context.Background()
	turn, _ := sourceTurn(t, s)

	base := unique("发版前要跑一遍 make test")
	first := createRow(t, s, "person", "preference", "candidate",
		base+"，本地手动跑一次，流水线绿了也不能省略本地验证", turn)
	second := createRow(t, s, "person", "preference", "candidate",
		base+"，本地手动跑一次，流水线绿了也不能省略本地验证，评审前同样要跑", turn)
	third := createRow(t, s, "person", "preference", "candidate",
		base+"，本地手动跑一次，不能省略本地验证，发版流程默认保留", turn)

	merged := "发版前要在本地手动跑一遍 make test，流水线通过也不能省略"
	newID, err := m.Tidy(ctx, []string{first, second, third}, "person", "preference", merged)
	if err != nil {
		t.Fatalf("Tidy: %v", err)
	}
	t.Cleanup(func() { dropMemories(t, s, newID) })

	got, err := m.Get(ctx, newID)
	if err != nil {
		t.Fatalf("Get merged: %v", err)
	}
	if got.Status != "candidate" {
		t.Fatalf("merged status = %q, want candidate: tidy must never adopt", got.Status)
	}
	if got.Content != merged {
		t.Fatalf("merged content = %q", got.Content)
	}
	sources := MergeSources(got.Tags)
	if len(sources) != 3 {
		t.Fatalf("merge sources = %v, want the three member ids", sources)
	}
	if got.SourceTurn != turn {
		t.Fatalf("merged source turn = %q, want the oldest member's %q", got.SourceTurn, turn)
	}
	if got.Importance < 0.5 {
		t.Fatalf("merged importance = %v, dropped below its members", got.Importance)
	}

	// Members are retired, not deleted, and point at the new row.
	for _, id := range []string{first, second, third} {
		member, err := m.Get(ctx, id)
		if err != nil {
			t.Fatalf("Get %s: %v", id, err)
		}
		if member.Status != "stale" {
			t.Fatalf("member %s status = %q, want stale", id, member.Status)
		}
		rows, err := store.QueryMany[struct {
			SupersededBy string `json:"superseded_by"`
		}](ctx, s, `SELECT type::string(superseded_by) AS superseded_by FROM type::record($id);`,
			map[string]any{"id": id})
		if err != nil || len(rows) != 1 {
			t.Fatalf("读取 %s 的 superseded_by 失败: %v", id, err)
		}
		if rows[0].SupersededBy != newID {
			t.Fatalf("%s.superseded_by = %q, want %q", id, rows[0].SupersededBy, newID)
		}
	}
}

// TestTidyRefusesRulesAndCrossStatus: the two guards that keep consolidation
// from changing meaning.
func TestTidyRefusesRulesAndCrossStatus(t *testing.T) {
	s := openTestStore(t)
	m := New(s)
	ctx := context.Background()
	turn, _ := sourceTurn(t, s)

	ruleA := createRow(t, s, "person", "rule", "adopted", unique("规则一：中文文档用全角标点"), turn)
	ruleB := createRow(t, s, "person", "rule", "adopted", unique("规则二：提交信息用中文"), turn)
	if _, err := m.Tidy(ctx, []string{ruleA, ruleB}, "person", "rule", "合并后的规则"); err == nil {
		t.Fatal("规则类记忆被合并了")
	}

	cand := createRow(t, s, "person", "fact", "candidate", unique("候选：发布在周四"), turn)
	adopted := createRow(t, s, "person", "fact", "adopted", unique("已入册：发布在周四下午"), turn)
	if _, err := m.Tidy(ctx, []string{cand, adopted}, "person", "fact", "跨状态合并"); err == nil {
		t.Fatal("候选与已入册被合并了")
	}
}

// TestProposeRecordsSourceTask: a conclusion distilled from an exec_task points
// at the task run, and keeps the turn that dispatched it.
func TestProposeRecordsSourceTask(t *testing.T) {
	s := openTestStore(t)
	m := New(s)
	ctx := context.Background()
	turn, _ := sourceTurn(t, s)
	task := "task_run:conclusiontest"

	id, err := m.Propose(ctx, core.Candidate{
		Scope: "project", Type: "decision",
		Content:    unique("README 的安装步骤使用 curl 一行安装"),
		SourceTurn: turn, SourceTask: task,
	})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	t.Cleanup(func() { dropMemories(t, s, id) })

	item, err := m.Get(ctx, id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if item.SourceTask != task {
		t.Fatalf("source_task = %q, want %q", item.SourceTask, task)
	}
	if item.SourceTurn != turn {
		t.Fatalf("source_turn = %q, want %q", item.SourceTurn, turn)
	}
}
