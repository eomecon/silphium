package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStreamObserverCapturesSanitizedCallAndUsage(t *testing.T) {
	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeFrame(t, w, contentFrame("Hel"))
		writeFrame(t, w, reasoningFrame("secret reasoning"))
		writeFrame(t, w, contentFrame("lo"))
		writeFrame(t, w, `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		writeFrame(t, w, `{"choices":[],"usage":{"prompt_tokens":100,"completion_tokens":5,"total_tokens":105,"prompt_tokens_details":{"cached_tokens":60,"cache_write_tokens":4}}}`)
		writeFrame(t, w, "[DONE]")
	})

	calls := make(chan Call, 1)
	ctx := WithObserver(context.Background(), ObserverFunc(func(call Call) { calls <- call }))
	ctx = WithCallMeta(ctx, CallMeta{
		Executor:  ExecutorChatWeb,
		SessionID: "sess-1",
		TurnID:    "turn-1",
	})
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	ch, err := clientFor(srv).Stream(ctx, Request{
		Messages: []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}},
		Tools:    []Tool{{Name: "search", Description: "find", Parameters: []byte(`{"type":"object"}`)}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	collect(t, ch)

	var call Call
	select {
	case call = <-calls:
	case <-time.After(time.Second):
		t.Fatal("observer 没有收到调用记录")
	}
	if call.Executor != ExecutorChatWeb || call.SessionID != "sess-1" || call.TurnID != "turn-1" {
		t.Fatalf("meta = %+v", call)
	}
	if call.Model != "test-model" || call.HTTPStatus != http.StatusOK || call.Status != "ok" {
		t.Fatalf("call status = %+v", call)
	}
	if call.OutputText != "Hello" {
		t.Fatalf("OutputText = %q, want Hello", call.OutputText)
	}
	if call.Usage.PromptTokens != 100 || call.Usage.CompletionTokens != 5 ||
		call.Usage.TotalTokens != 105 || call.Usage.CachedTokens != 60 ||
		call.Usage.CacheWriteTokens != 4 {
		t.Fatalf("usage = %+v", call.Usage)
	}
	if got := call.Usage.CacheHitRate(); got != 0.6 {
		t.Fatalf("cache hit rate = %v, want 0.6", got)
	}
	if !strings.Contains(call.RequestJSON, `"messages"`) || !strings.Contains(call.RequestJSON, `"hi"`) {
		t.Fatalf("RequestJSON = %q", call.RequestJSON)
	}
	if !strings.Contains(call.ResponseRaw, "Hel") || !strings.Contains(call.ResponseRaw, `"cached_tokens":60`) {
		t.Fatalf("ResponseRaw missing raw frames: %q", call.ResponseRaw)
	}
	if strings.Contains(call.ResponseRaw, "secret reasoning") || strings.Contains(call.ResponseRaw, "reasoning_content") {
		t.Fatalf("ResponseRaw 泄漏 reasoning: %q", call.ResponseRaw)
	}
	if !call.ReasoningRedacted {
		t.Fatal("ReasoningRedacted = false, want true")
	}
	if call.LatencyMS < 0 {
		t.Fatalf("LatencyMS = %d", call.LatencyMS)
	}
	if call.TTFTMS <= 0 || call.TTFTMS > call.LatencyMS {
		t.Fatalf("TTFTMS = %d latency=%d", call.TTFTMS, call.LatencyMS)
	}
	if call.FinishReason != "stop" || call.OutputChars != 5 || call.ToolCallCount != 0 {
		t.Fatalf("output metrics = %+v", call)
	}
	if call.PromptChars != 5 || call.SystemChars != 3 || call.MessagesCount != 2 || call.ToolsCount != 1 {
		t.Fatalf("prompt metrics = %+v", call)
	}
}

func TestStreamObserverCapturesToolCalls(t *testing.T) {
	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeFrame(t, w, toolCallFrame(0, "call-1", "search", `{"q":`))
		writeFrame(t, w, toolCallFrame(0, "", "", `"hello"}`))
		writeFrame(t, w, "[DONE]")
	})

	calls := make(chan Call, 1)
	ctx := WithObserver(context.Background(), ObserverFunc(func(call Call) { calls <- call }))
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	ch, err := clientFor(srv).Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "find"}}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	collect(t, ch)

	call := <-calls
	if len(call.ToolCalls) != 1 {
		t.Fatalf("ToolCalls = %+v", call.ToolCalls)
	}
	got := call.ToolCalls[0]
	if got.ID != "call-1" || got.Name != "search" || got.Arguments != `{"q":"hello"}` {
		t.Fatalf("tool call = %+v", got)
	}
	if call.OutputText != "" || call.Status != "ok" || call.ToolCallCount != 1 {
		t.Fatalf("call = %+v", call)
	}
}

func TestRequestShapeCountsToolCallArgumentsInPromptChars(t *testing.T) {
	body := []byte(`{"messages":[
		{"role":"system","content":"rule"},
		{"role":"assistant","content":"","tool_calls":[{"function":{"name":"search","arguments":"{\"q\":\"go\"}"}}]},
		{"role":"user","content":[{"type":"text","text":"hello"}]}
	],"tools":[{"type":"function"},{"type":"function"}]}`)
	ctx := WithObserver(context.Background(), ObserverFunc(func(Call) {}))
	call := traceFromContext(ctx, "m", "e", body).call
	if call.PromptChars != len("rule")+len("search")+len(`{"q":"go"}`)+len("hello") {
		t.Fatalf("promptChars = %d", call.PromptChars)
	}
	if call.SystemChars != len("rule") || call.MessagesCount != 3 || call.ToolsCount != 2 {
		t.Fatalf("shape = %+v", call)
	}
}

func TestStreamObserverCapturesHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":"upstream down"}`))
	}))
	defer srv.Close()

	calls := make(chan Call, 1)
	ctx := WithObserver(context.Background(), ObserverFunc(func(call Call) { calls <- call }))
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	ch, err := clientFor(srv).Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	collect(t, ch)

	call := <-calls
	if call.Status != "error" || call.HTTPStatus != http.StatusBadGateway || call.ErrorCode != "HTTP_502" {
		t.Fatalf("call = %+v", call)
	}
	if !strings.Contains(call.ResponseRaw, "upstream down") {
		t.Fatalf("ResponseRaw = %q", call.ResponseRaw)
	}
	if call.RequestJSON == "" {
		t.Fatal("RequestJSON 为空")
	}
}

func TestSanitizeSSELineStripsNestedReasoningAndMalformedFrames(t *testing.T) {
	line := `data: {"choices":[{"delta":{"content":"ok","thinking":"secret","reasoning_content":"hidden"}}],"meta":{"thinking_blocks":["x"]}}`
	clean, redacted := sanitizeSSELine(line)
	if !redacted {
		t.Fatal("redacted = false")
	}
	if strings.Contains(clean, "secret") || strings.Contains(clean, "hidden") || strings.Contains(clean, "thinking") || strings.Contains(clean, "reasoning") {
		t.Fatalf("clean = %q", clean)
	}
	if !strings.Contains(clean, `"content":"ok"`) {
		t.Fatalf("clean lost content: %q", clean)
	}

	// A malformed frame cannot be decoded; if it names a reasoning field it is
	// dropped instead of being copied verbatim.
	malformed, redacted := sanitizeSSELine(`data: {"choices":[{"delta":{"reasoning_content":"leak"`)
	if !redacted || strings.Contains(malformed, "leak") {
		t.Fatalf("malformed = %q, redacted=%v", malformed, redacted)
	}
}

func TestTraceTruncatesLargeRequestAndResponse(t *testing.T) {
	big := strings.Repeat("x", maxTraceBytes+128)
	trace := &callTrace{observer: ObserverFunc(func(Call) {}), started: time.Now()}
	request, truncated := truncateUTF8(big, maxTraceBytes)
	if !truncated || len(request) != maxTraceBytes {
		t.Fatalf("truncateUTF8 len=%d truncated=%v", len(request), truncated)
	}
	trace.responseLine(`data: {"choices":[{"delta":{"content":"` + big + `"}}]}`)
	if trace.response.Len() > maxTraceBytes+len("\n[truncated]\n") {
		t.Fatalf("trace response len = %d", trace.response.Len())
	}
	if !trace.responseTruncated {
		t.Fatal("responseTruncated = false")
	}
}
