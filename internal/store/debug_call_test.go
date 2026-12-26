package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

// TestDebugCallRoundTripAndPrune is the integration contract for sanitized
// model call captures and their 7-day retention.
//
//	SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test -run TestDebugCallRoundTripAndPrune ./internal/store
func TestDebugCallRoundTripAndPrune(t *testing.T) {
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过集成测试")
	}
	ctx := context.Background()
	s, err := Open(ctx, Config{
		Endpoint:  endpoint,
		Username:  envOrTest("SILPHIUM_TEST_USER", "root"),
		Password:  envOrTest("SILPHIUM_TEST_PASS", "root"),
		Namespace: "silphium_test",
		Database:  "main",
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close(ctx) }()
	if _, err := s.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}

	tag := fmt.Sprintf("debug-test-%d", time.Now().UnixNano())
	now := time.Now().UTC()
	if err := s.RecordDebugCall(ctx, DebugCall{
		CreatedAt:   now.Add(-8 * 24 * time.Hour),
		Executor:    tag,
		Status:      "ok",
		RawRequest:  "old",
		RawResponse: "old",
	}); err != nil {
		t.Fatalf("RecordDebugCall(old): %v", err)
	}
	if err := s.RecordDebugCall(ctx, DebugCall{
		CreatedAt:         now.Add(-time.Hour),
		Executor:          tag,
		SessionID:         "sess-1",
		TurnID:            "turn-1",
		Model:             "model-1",
		Endpoint:          "http://upstream",
		Status:            "ok",
		LatencyMS:         321,
		TTFTMS:            45,
		FinishReason:      "stop",
		PromptChars:       200,
		SystemChars:       80,
		MessagesCount:     3,
		ToolsCount:        2,
		OutputChars:       50,
		ToolCallCount:     1,
		PromptTokens:      100,
		CompletionTokens:  12,
		TotalTokens:       112,
		CachedTokens:      70,
		CacheWriteTokens:  5,
		RawRequest:        `{"messages":[{"role":"user","content":"hi"}]}`,
		RawResponse:       "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n",
		OutputText:        "hello",
		ToolCallsJSON:     `[{"id":"c1","name":"search","arguments":"{}"}]`,
		ResponseTruncated: true,
		ReasoningRedacted: true,
	}); err != nil {
		t.Fatalf("RecordDebugCall(recent): %v", err)
	}

	cutoff := now.Add(-DebugCallTTL)
	rows, err := s.DebugCallSummaries(ctx, cutoff, tag, 10)
	if err != nil {
		t.Fatalf("DebugCallSummaries: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("summaries = %+v, want 1 recent row", rows)
	}
	row := rows[0]
	if row.ID == "" || row.Executor != tag || row.SessionID != "sess-1" || row.TurnID != "turn-1" ||
		row.Model != "model-1" || row.LatencyMS != 321 || row.TTFTMS != 45 || row.FinishReason != "stop" ||
		row.PromptChars != 200 || row.SystemChars != 80 || row.MessagesCount != 3 || row.ToolsCount != 2 ||
		row.OutputChars != 50 || row.ToolCallCount != 1 || row.PromptTokens != 100 ||
		row.CompletionTokens != 12 || row.TotalTokens != 112 || row.CachedTokens != 70 ||
		row.CacheWriteTokens != 5 {
		t.Fatalf("summary = %+v", row)
	}
	call, err := s.DebugCall(ctx, row.ID)
	if err != nil {
		t.Fatalf("DebugCall: %v", err)
	}
	if call.RawRequest != `{"messages":[{"role":"user","content":"hi"}]}` ||
		call.RawResponse == "" || call.OutputText != "hello" ||
		call.ToolCallsJSON == "" || !call.ResponseTruncated || !call.ReasoningRedacted ||
		call.TTFTMS != 45 || call.FinishReason != "stop" || call.PromptChars != 200 ||
		call.SystemChars != 80 || call.MessagesCount != 3 || call.ToolsCount != 2 ||
		call.OutputChars != 50 || call.ToolCallCount != 1 {
		t.Fatalf("call = %+v", call)
	}
	if _, err := s.DebugCall(ctx, "debug_call:missing_id"); !errors.Is(err, ErrDebugCallNotFound) {
		t.Fatalf("missing DebugCall err = %v", err)
	}

	if err := s.SaveDebugFeedback(ctx, DebugFeedback{
		CallID: row.ID, Rating: "good", Tags: []string{"准确"}, Note: "可用",
	}); err != nil {
		t.Fatalf("SaveDebugFeedback: %v", err)
	}
	feedback, err := s.DebugFeedbackFor(ctx, []string{row.ID, "debug_call:missing_id"})
	if err != nil {
		t.Fatalf("DebugFeedbackFor: %v", err)
	}
	if got := feedback[row.ID]; got.Rating != "good" || len(got.Tags) != 1 || got.Tags[0] != "准确" || got.Note != "可用" || got.UpdatedAt.IsZero() {
		t.Fatalf("feedback = %+v", feedback)
	}
	if _, ok := feedback["debug_call:missing_id"]; ok {
		t.Fatalf("unexpected feedback for missing call: %+v", feedback)
	}
	if err := s.SaveDebugFeedback(ctx, DebugFeedback{
		CallID: row.ID, Rating: "bad", Tags: []string{"不准确"}, Note: "改一下",
	}); err != nil {
		t.Fatalf("SaveDebugFeedback(update): %v", err)
	}
	feedback, err = s.DebugFeedbackFor(ctx, []string{row.ID})
	if err != nil {
		t.Fatalf("DebugFeedbackFor(update): %v", err)
	}
	if len(feedback) != 1 || feedback[row.ID].Rating != "bad" || feedback[row.ID].Note != "改一下" {
		t.Fatalf("updated feedback = %+v", feedback)
	}
	if err := s.SaveDebugFeedback(ctx, DebugFeedback{CallID: row.ID, Rating: "", UpdatedAt: now.Add(-8 * 24 * time.Hour)}); err != nil {
		t.Fatalf("SaveDebugFeedback(old): %v", err)
	}
	if err := s.SaveDebugFeedback(ctx, DebugFeedback{CallID: "debug_call:stale_feedback", Rating: "good", UpdatedAt: now.Add(-8 * 24 * time.Hour)}); err != nil {
		t.Fatalf("SaveDebugFeedback(stale): %v", err)
	}

	if err := s.PruneDebugCalls(ctx, cutoff); err != nil {
		t.Fatalf("PruneDebugCalls: %v", err)
	}
	feedback, err = s.DebugFeedbackFor(ctx, []string{row.ID, "debug_call:stale_feedback"})
	if err != nil {
		t.Fatalf("DebugFeedbackFor(after prune): %v", err)
	}
	if len(feedback) != 0 {
		t.Fatalf("feedback after clear/prune = %+v", feedback)
	}

	if err := s.PruneDebugCalls(ctx, cutoff); err != nil {
		t.Fatalf("PruneDebugCalls: %v", err)
	}
	rows, err = s.DebugCallSummaries(ctx, now.Add(-60*24*time.Hour), tag, 10)
	if err != nil {
		t.Fatalf("DebugCallSummaries after prune: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("after prune rows = %+v, want only recent", rows)
	}
}
