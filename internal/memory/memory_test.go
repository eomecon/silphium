package memory

import (
	"context"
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
	session, err := s.CreateSession(ctx, "memory 测试")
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
