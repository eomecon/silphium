package cli

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/compact"
	"github.com/eomecon/silphium/internal/core"
)

// stubSummarizer answers with a fixed body and records the requests, so the
// transport tests can drive their own content.
type stubSummarizer struct {
	body  string
	err   error
	calls []compact.Request
}

func (s *stubSummarizer) Summarize(_ context.Context, req compact.Request) (string, error) {
	s.calls = append(s.calls, req)
	if s.err != nil {
		return "", s.err
	}
	return s.body, nil
}

// newCompactApp wires an App whose compactor uses the fake store.
func newCompactApp(t *testing.T, budget int, sum compact.Summarizer) (*App, *fakeStore, *strings.Builder) {
	t.Helper()
	st := newFakeStore()
	out := &strings.Builder{}
	session, err := st.CreateSession(context.Background(), "压缩测试", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	app := &App{Store: st, Out: out, MaxTurns: 4}
	app.sessionID = session.ID
	// These tests pin the legacy (progressive) path; C4 adds event-mode CLI
	// tests and switches the default.
	app.Compactor = &compact.Compactor{
		Store:         st,
		Summarizer:    sum,
		Model:         "small-model",
		MainModel:     "main-model",
		Budget:        budget,
		FallbackTurns: 4,
		Mode:          compact.ModeLegacy,
	}
	return app, st, out
}

// seedTurns writes n turns of the given size directly, the way an earlier
// conversation would have left them.
func seedTurns(t *testing.T, st *fakeStore, sessionID string, n, runes int) {
	t.Helper()
	for i := 0; i < n; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		if _, err := st.AppendTurn(context.Background(), sessionID, role, strings.Repeat("话", runes), false); err != nil {
			t.Fatalf("AppendTurn: %v", err)
		}
	}
}

// answeringCore replies with one line and ends the run.
func answeringCore(text string) *scriptCore {
	return &scriptCore{script: func(ctx context.Context, out chan<- core.Event) {
		emit(ctx, out, core.Event{Type: core.EventTextDelta, Text: text})
		emit(ctx, out, core.Event{Type: core.EventRunEnd, State: core.RunDone})
	}}
}

// TestTurnSendsDigestAndVerbatimWindow checks the assembly rule: the summary
// and the turns after it, never the folded text and never a duplicate.
func TestTurnSendsDigestAndVerbatimWindow(t *testing.T) {
	sum := &stubSummarizer{body: "## 当前任务\n旧事已压"}
	app, st, out := newCompactApp(t, 300, sum)
	app.Core = answeringCore("好")
	seedTurns(t, st, app.sessionID, 12, 300) // ~1200 tokens of history

	if err := app.turn(context.Background(), app.sessionID, "新问题"); err != nil {
		t.Fatalf("turn: %v", err)
	}

	input := app.Core.(*scriptCore).input
	if !strings.Contains(input.Summary, "旧事已压") {
		t.Fatalf("summary was not sent: %q", input.Summary)
	}
	if len(input.History) == 0 {
		t.Fatal("no verbatim window was sent")
	}
	if len(input.History) >= 12 {
		t.Fatalf("history still has %d turns; compaction did not drop anything", len(input.History))
	}
	for _, message := range input.History {
		if strings.Contains(message.Content, "旧事已压") {
			t.Fatal("the digest is duplicated inside the history window")
		}
	}
	if len(st.summaries) != 1 {
		t.Fatalf("summary rows = %d, want 1", len(st.summaries))
	}
	if st.summaries[0].Focus != "" {
		t.Fatalf("automatic compaction wrote a focus: %q", st.summaries[0].Focus)
	}
	if !strings.Contains(out.String(), "上下文压缩") {
		t.Fatalf("the terminal never said the context was compacted: %q", out.String())
	}
}

// TestSummarizerFailureStillAnswers: the ladder must never take the turn down.
func TestSummarizerFailureStillAnswers(t *testing.T) {
	sum := &stubSummarizer{err: errors.New("model down")}
	app, st, out := newCompactApp(t, 300, sum)
	app.Core = answeringCore("照样回答")
	seedTurns(t, st, app.sessionID, 12, 300)

	if err := app.turn(context.Background(), app.sessionID, "在吗"); err != nil {
		t.Fatalf("a failed summarizer must not fail the turn: %v", err)
	}
	input := app.Core.(*scriptCore).input
	if !strings.Contains(input.Summary, "此处省略") {
		t.Fatalf("fallback summary was not used: %q", input.Summary)
	}
	if !strings.Contains(out.String(), "兜底摘要") {
		t.Fatalf("the fallback was silent: %q", out.String())
	}
}

// TestCompactCommandWritesFocus is the manual path: the budget is not exceeded,
// force runs anyway, and the instruction is persisted on the row.
func TestCompactCommandWritesFocus(t *testing.T) {
	sum := &stubSummarizer{body: "## 当前任务\n认证重构"}
	app, st, out := newCompactApp(t, 1000, sum)
	seedTurns(t, st, app.sessionID, 12, 200) // ~800 tokens: under budget, over the tail

	app.command(context.Background(), "/compact 聚焦认证重构")

	if len(st.summaries) != 1 {
		t.Fatalf("summary rows = %d, want 1 (force must run under budget)", len(st.summaries))
	}
	if st.summaries[0].Focus != "聚焦认证重构" {
		t.Fatalf("focus = %q, want the instruction", st.summaries[0].Focus)
	}
	if len(sum.calls) != 1 || sum.calls[0].Focus != "聚焦认证重构" {
		t.Fatalf("the focus did not reach the prompt: %+v", sum.calls)
	}
	if !strings.Contains(out.String(), "焦点: 聚焦认证重构") {
		t.Fatalf("the terminal does not show the focus: %q", out.String())
	}
}

// TestCompactCommandReportsNothingToFold: a short conversation has no middle
// segment, and saying so is better than calling the model for nothing.
func TestCompactCommandReportsNothingToFold(t *testing.T) {
	sum := &stubSummarizer{body: "不该被调用"}
	app, st, out := newCompactApp(t, 100000, sum)
	seedTurns(t, st, app.sessionID, 2, 20)

	app.command(context.Background(), "/compact")

	if len(sum.calls) != 0 {
		t.Fatalf("the model was called with nothing to fold: %+v", sum.calls)
	}
	if !strings.Contains(out.String(), "没有可压缩的中间段") {
		t.Fatalf("output = %q", out.String())
	}
}

// TestSummaryBannerShowsFocus: resuming a session must say how the earlier text
// was folded, otherwise a surprising answer has no explanation.
func TestSummaryBannerShowsFocus(t *testing.T) {
	sum := &stubSummarizer{body: "## 当前任务\n认证重构"}
	app, st, out := newCompactApp(t, 1000, sum)
	seedTurns(t, st, app.sessionID, 12, 200)
	app.command(context.Background(), "/compact 聚焦认证重构")

	out.Reset()
	app.printSummaryBanner(context.Background())
	if !strings.Contains(out.String(), "焦点: 聚焦认证重构") {
		t.Fatalf("banner = %q", out.String())
	}
}

// TestNoCompactorKeepsTheOldWindow: echo mode has no summarizer, and the old
// newest-N replay must still work.
func TestNoCompactorKeepsTheOldWindow(t *testing.T) {
	app, st, _, _ := newTestApp(t)
	app.MaxTurns = 4
	app.Core = answeringCore("ok")
	session, err := st.CreateSession(context.Background(), "echo", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	seedTurns(t, st, session.ID, 10, 30)

	if err := app.turn(context.Background(), session.ID, "问"); err != nil {
		t.Fatalf("turn: %v", err)
	}
	input := app.Core.(*scriptCore).input
	// The newest-N window includes the user line just written, which travels
	// as Text; the history therefore carries the three before it.
	if len(input.History) != 3 {
		t.Fatalf("history = %d turns, want the 3 before the current line", len(input.History))
	}
	if input.Summary != "" {
		t.Fatalf("no compactor, so no summary: %q", input.Summary)
	}
}

// TestHistoryCommandListsTurnsAndMarksSummaries: /history shows the last n turns
// and marks which ones are covered by a summary.
func TestHistoryCommandListsTurnsAndMarksSummaries(t *testing.T) {
	sum := &stubSummarizer{body: "## 当前任务\n旧事已压"}
	app, st, out := newCompactApp(t, 300, sum)
	seedTurns(t, st, app.sessionID, 12, 300)

	// Trigger a compaction so there's a summary to mark against.
	app.command(context.Background(), "/compact")

	out.Reset()
	app.command(context.Background(), "/history 5")

	output := out.String()
	if !strings.Contains(output, "最近 5 轮") {
		t.Fatalf("did not list 5 turns: %q", output)
	}
	if !strings.Contains(output, "[已摘要]") {
		t.Fatalf("did not mark summarized turns: %q", output)
	}
	if !strings.Contains(output, "原文仍可用 search_turns 检索") {
		t.Fatalf("did not mention search_turns: %q", output)
	}
}

// TestHistoryCommandDefaultsToTen: /history without a number shows 10 turns.
func TestHistoryCommandDefaultsToTen(t *testing.T) {
	app, st, out, session := newTestApp(t)
	seedTurns(t, st, session.ID, 15, 30)
	app.sessionID = session.ID

	app.command(context.Background(), "/history")

	output := out.String()
	if !strings.Contains(output, "最近 10 轮") {
		t.Fatalf("did not default to 10 turns: %q", output)
	}
}

// TestHistoryCommandRejectsBadInput: /history with a non-positive number errors.
func TestHistoryCommandRejectsBadInput(t *testing.T) {
	app, _, out, session := newTestApp(t)
	app.sessionID = session.ID

	app.command(context.Background(), "/history -5")
	if !strings.Contains(out.String(), "必须是正整数") {
		t.Fatalf("did not reject negative number: %q", out.String())
	}

	out.Reset()
	app.command(context.Background(), "/history abc")
	if !strings.Contains(out.String(), "必须是正整数") {
		t.Fatalf("did not reject non-number: %q", out.String())
	}
}
