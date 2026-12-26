package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/compact"
	"github.com/eomecon/silphium/internal/core"
)

// newEventApp wires an event-mode App (the default mode) whose compactor uses
// the fake store.
func newEventApp(t *testing.T, budget int, sum compact.Summarizer) (*App, *fakeStore, *strings.Builder) {
	t.Helper()
	st := newFakeStore()
	out := &strings.Builder{}
	session, err := st.CreateSession(context.Background(), "事件压缩测试", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	app := &App{Store: st, Out: out, MaxTurns: 4}
	app.sessionID = session.ID
	app.Compactor = &compact.Compactor{
		Store:         st,
		Summarizer:    sum,
		Model:         "small-model",
		MainModel:     "main-model",
		Budget:        budget,
		FallbackTurns: 4,
	}
	return app, st, out
}

// TestReportCompactEventLine: the event line carries row version, seq, bpm,
// before -> after, budget, watermark and cut; a stub event says 工具占位; a
// conflict prints the 另一终端 line with compact_version numbers.
func TestReportCompactEventLine(t *testing.T) {
	t.Run("summary lock", func(t *testing.T) {
		sum := &stubSummarizer{body: "## 当前任务\n压好了"}
		app, st, out := newEventApp(t, 300, sum)
		// Seed turns directly into the fake store.
		for i := 0; i < 12; i++ {
			role := "user"
			if i%2 == 1 {
				role = "assistant"
			}
			if _, err := st.AppendTurn(context.Background(), app.sessionID, role, strings.Repeat("话", 300), false); err != nil {
				t.Fatalf("AppendTurn: %v", err)
			}
		}
		app.Compactor.Budget = 300
		// First Prepare (via turn) triggers the event.
		app.Core = answeringCore("好")
		if err := app.turn(context.Background(), app.sessionID, "问"); err != nil {
			t.Fatalf("turn: %v", err)
		}
		got := out.String()
		for _, want := range []string{"上下文压缩：v1 锁定", "seq ", "水位 60%", "发送估算", "切点 seq", "→"} {
			if !strings.Contains(got, want) {
				t.Fatalf("report missing %q in %q", want, got)
			}
		}
		if app.lastVersion != 1 {
			t.Fatalf("lastVersion = %d, want 1 (compact_version)", app.lastVersion)
		}
	})

	t.Run("stub lock", func(t *testing.T) {
		sum := &stubSummarizer{body: "## 当前任务\n不该调用"}
		app, _, out := newEventApp(t, 2000, sum)
		// The newest ToolKeepTurns turn is never stubbed, so protect one: 6 tool
		// turns of 1000 runes each, 4 stubbed with ToolStubRunes 500, the last
		// kept => under W(1200).
		app.Compactor.ToolKeepTurns = 1
		app.Compactor.ToolStubRunes = 500
		for i := 0; i < 6; i++ {
			role := "tool"
			if i == 0 {
				role = "user"
			}
			if _, err := app.Store.AppendTurn(context.Background(), app.sessionID, role, strings.Repeat("数", 1000), false); err != nil {
				t.Fatalf("AppendTurn: %v", err)
			}
		}
		app.Core = answeringCore("好")
		if err := app.turn(context.Background(), app.sessionID, "问"); err != nil {
			t.Fatalf("turn: %v", err)
		}
		got := out.String()
		if !strings.Contains(got, "（工具占位）") {
			t.Fatalf("stub line missing （工具占位）: %q", got)
		}
		if !strings.Contains(got, "→ stub") {
			t.Fatalf("stub line missing → stub: %q", got)
		}
	})

	t.Run("noteSuffix fallback and cache", func(t *testing.T) {
		res := compact.Result{Fallback: true, Note: "摘要模型失败"}
		if got := noteSuffix(res); !strings.Contains(got, "兜底摘要") || !strings.Contains(got, "摘要模型失败") {
			t.Fatalf("noteSuffix = %q", got)
		}
		res = compact.Result{FromCache: true}
		if got := noteSuffix(res); !strings.Contains(got, "缓存命中") {
			t.Fatalf("noteSuffix cache = %q", got)
		}
	})

	t.Run("conflict line", func(t *testing.T) {
		app, _, out := newEventApp(t, 1000, &stubSummarizer{})
		app.reportCompact(compact.Result{Conflict: true, ConflictFrom: 1, ConflictTo: 2})
		got := out.String()
		if !strings.Contains(got, "另一终端已完成压缩（版本 v1→v2），本轮跳过") {
			t.Fatalf("conflict line = %q", got)
		}
	})
}

// TestBannerLockedVersion: the resume banner prints the locked version line;
// compact_version 0 (not locked) or legacy does not print it; kind=stub still
// prints.
func TestBannerLockedVersion(t *testing.T) {
	t.Run("locked row", func(t *testing.T) {
		app, st, out := newEventApp(t, 1000, &stubSummarizer{})
		lockedAt := time.Now().Add(-2 * time.Minute)
		st.summaries = append(st.summaries, compact.Summary{
			ID: "conversation_summary:1", FromSeq: 1, ToSeq: 41, Content: "摘要", Model: "m",
			Version: 2, Locked: true, LockedSlot: "session:t", LockedAt: lockedAt, Kind: "summary", Focus: "认证重构",
		})
		st.summaryVersion = 2
		app.printSummaryBanner(context.Background())
		got := out.String()
		for _, want := range []string{"锁定版本: v2", "seq 1–41", "模型 m", "焦点: 认证重构"} {
			if !strings.Contains(got, want) {
				t.Fatalf("banner missing %q in %q", want, got)
			}
		}
	})

	t.Run("compact_version 0 prints nothing", func(t *testing.T) {
		app, _, out := newEventApp(t, 1000, &stubSummarizer{})
		app.printSummaryBanner(context.Background())
		if strings.TrimSpace(out.String()) != "" {
			t.Fatalf("banner printed for an unlocked session: %q", out.String())
		}
	})

	t.Run("legacy keeps the old wording", func(t *testing.T) {
		app, st, out := newEventApp(t, 1000, &stubSummarizer{})
		app.Compactor.Mode = compact.ModeLegacy
		st.summaries = append(st.summaries, compact.Summary{
			ID: "conversation_summary:1", FromSeq: 1, ToSeq: 10, Content: "摘要", Model: "m", Turns: 2,
		})
		app.printSummaryBanner(context.Background())
		if !strings.Contains(out.String(), "已有摘要: seq 1–10") {
			t.Fatalf("legacy banner = %q", out.String())
		}
	})

	t.Run("stub kind prints the banner", func(t *testing.T) {
		app, st, out := newEventApp(t, 1000, &stubSummarizer{})
		st.summaries = append(st.summaries, compact.Summary{
			ID: "conversation_summary:1", FromSeq: 1, ToSeq: 10, Content: "", Model: "m",
			Version: 1, Locked: true, LockedSlot: "session:t", Kind: "stub",
		})
		st.summaryVersion = 1
		app.printSummaryBanner(context.Background())
		if !strings.Contains(out.String(), "锁定版本: v1") {
			t.Fatalf("stub banner = %q", out.String())
		}
	})
}

// TestHistoryStubWording: /history says 工具占位 for a stub version and
// v<N> 覆盖 for a summary version.
func TestHistoryStubWording(t *testing.T) {
	t.Run("summary", func(t *testing.T) {
		app, st, out := newEventApp(t, 1000, &stubSummarizer{})
		for i := 0; i < 5; i++ {
			if _, err := app.Store.AppendTurn(context.Background(), app.sessionID, "user", "轮", false); err != nil {
				t.Fatalf("AppendTurn: %v", err)
			}
		}
		st.summaries = append(st.summaries, compact.Summary{
			ID: "conversation_summary:1", FromSeq: 1, ToSeq: 3, Version: 2, Locked: true, LockedSlot: "session:t", Kind: "summary",
		})
		st.summaryVersion = 2
		app.command(context.Background(), "/history")
		got := out.String()
		if !strings.Contains(got, "seq ≤ 3 的轮次已被锁定版本 v2 覆盖，原文仍可用 search_turns 检索。") {
			t.Fatalf("/history summary wording = %q", got)
		}
	})

	t.Run("stub", func(t *testing.T) {
		app, st, out := newEventApp(t, 1000, &stubSummarizer{})
		for i := 0; i < 5; i++ {
			if _, err := app.Store.AppendTurn(context.Background(), app.sessionID, "user", "轮", false); err != nil {
				t.Fatalf("AppendTurn: %v", err)
			}
		}
		st.summaries = append(st.summaries, compact.Summary{
			ID: "conversation_summary:1", FromSeq: 1, ToSeq: 3, Version: 2, Locked: true, LockedSlot: "session:t", Kind: "stub",
		})
		st.summaryVersion = 2
		app.command(context.Background(), "/history")
		got := out.String()
		if !strings.Contains(got, "seq ≤ 3 的轮次已锁定（工具占位），原文仍可用 search_turns 检索。") {
			t.Fatalf("/history stub wording = %q", got)
		}
	})
}

// TestForceCompactParsesFreshAndNoCache pins parseCompactArgs.
func TestForceCompactParsesFreshAndNoCache(t *testing.T) {
	cases := []struct {
		line    string
		fresh   bool
		noCache bool
		focus   string
	}{
		{line: "/compact 聚焦认证重构", focus: "聚焦认证重构"},
		{line: "/compact --fresh 聚焦", fresh: true, focus: "聚焦"},
		{line: "/compact --fresh --no-cache", fresh: true, noCache: true, focus: ""},
		{line: "/compact --fresh", fresh: true, focus: ""},
		{line: "/compact --no-cache 认证", noCache: true, focus: "认证"},
		{line: "/compact", focus: ""},
		{line: "/compact --focus-like-token 认证", focus: "--focus-like-token 认证"},
	}
	for _, tc := range cases {
		fresh, noCache, focus := parseCompactArgs(tc.line)
		if fresh != tc.fresh || noCache != tc.noCache || focus != tc.focus {
			t.Errorf("parseCompactArgs(%q) = %v %v %q, want %v %v %q", tc.line, fresh, noCache, focus, tc.fresh, tc.noCache, tc.focus)
		}
	}
}

// TestContextEmitsStubMap: App.context applies the frozen stub map to the
// emitted history, and digestOf returns "" for a stub version with no prev.
func TestContextEmitsStubMap(t *testing.T) {
	app, st, _ := newEventApp(t, 100000, &stubSummarizer{})
	for seq := 1; seq <= 5; seq++ {
		if _, err := app.Store.AppendTurn(context.Background(), app.sessionID, "user", "原文", false); err != nil {
			t.Fatalf("AppendTurn: %v", err)
		}
	}
	st.summaries = append(st.summaries, compact.Summary{
		ID: "conversation_summary:1", FromSeq: 1, ToSeq: 0, Content: "", Version: 1, Locked: true, LockedSlot: "session:t",
		Kind: "stub", StubMap: []compact.Stub{{Seq: 2, Text: "STUB-2"}},
	})
	st.summaryVersion = 1
	history, digest, err := app.context(context.Background(), app.sessionID, "")
	if err != nil {
		t.Fatalf("context: %v", err)
	}
	if digest != "" {
		t.Fatalf("digest = %q, want empty for a stub version with no content", digest)
	}
	if len(history) != 5 || history[1].Content != "STUB-2" || history[0].Content != "原文" {
		t.Fatalf("history = %+v, want seq 2 replaced with STUB-2", history)
	}
	if app.lastVersion != 1 {
		t.Fatalf("lastVersion = %d, want 1", app.lastVersion)
	}
}

// TestContextVersionRecorded: context records res.Version (compact_version).
func TestContextVersionRecorded(t *testing.T) {
	sum := &stubSummarizer{body: "## 当前任务\n摘要"}
	app, _, _ := newEventApp(t, 300, sum)
	for i := 0; i < 12; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		if _, err := app.Store.AppendTurn(context.Background(), app.sessionID, role, strings.Repeat("话", 300), false); err != nil {
			t.Fatalf("AppendTurn: %v", err)
		}
	}
	if _, _, err := app.context(context.Background(), app.sessionID, ""); err != nil {
		t.Fatalf("context: %v", err)
	}
	if app.lastVersion != 1 {
		t.Fatalf("lastVersion = %d, want 1", app.lastVersion)
	}
}

// TestForceCompactFreshEvent: /compact --fresh in event mode runs PrepareFresh
// (from_seq 1, no Previous, manual reason).
func TestForceCompactFreshEvent(t *testing.T) {
	sum := &stubSummarizer{body: "## 当前任务\n全新摘要"}
	app, st, out := newEventApp(t, 300, sum)
	for i := 0; i < 12; i++ {
		if _, err := app.Store.AppendTurn(context.Background(), app.sessionID, "user", strings.Repeat("话", 300), false); err != nil {
			t.Fatalf("AppendTurn: %v", err)
		}
	}
	// First a normal force so a previous version exists.
	app.command(context.Background(), "/compact")
	if len(st.summaries) != 1 {
		t.Fatalf("summaries = %d, want 1", len(st.summaries))
	}
	out.Reset()
	app.command(context.Background(), "/compact --fresh 聚焦")
	if len(st.summaries) != 2 {
		t.Fatalf("summaries after --fresh = %d, want 2", len(st.summaries))
	}
	row := st.summaries[1]
	if row.FromSeq != 1 {
		t.Fatalf("fresh from_seq = %d, want 1", row.FromSeq)
	}
	if row.Supersedes != st.summaries[0].ID {
		t.Fatalf("fresh supersedes = %q, want %q", row.Supersedes, st.summaries[0].ID)
	}
	if row.Focus != "聚焦" {
		t.Fatalf("fresh focus = %q", row.Focus)
	}
	// The fresh request must carry no previous summary.
	if len(sum.calls) < 2 || sum.calls[len(sum.calls)-1].Previous != "" {
		t.Fatalf("fresh request Previous = %q, want empty", sum.calls[len(sum.calls)-1].Previous)
	}
	if !strings.Contains(out.String(), "已锁定 v2") {
		t.Fatalf("fresh output = %q", out.String())
	}
}

// TestLegacyFreshFallsBackToForce: in legacy mode --fresh is not supported and
// behaves like plain /compact.
func TestLegacyFreshFallsBackToForce(t *testing.T) {
	app, st, out := newCompactApp(t, 1000, &stubSummarizer{body: "## 当前任务\n旧摘要"})
	seedTurns(t, st, app.sessionID, 12, 200)
	app.command(context.Background(), "/compact --fresh")
	if !strings.Contains(out.String(), "legacy 模式不支持 --fresh") {
		t.Fatalf("missing legacy --fresh notice: %q", out.String())
	}
	if len(st.summaries) != 1 {
		t.Fatalf("legacy --fresh did not run the force compaction: %d rows", len(st.summaries))
	}
}

var _ = core.Event{}
