package debuglog

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/store"
)

type captureStore struct {
	mu    sync.Mutex
	calls []store.DebugCall
}

func (s *captureStore) RecordDebugCall(ctx context.Context, call store.DebugCall) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, call)
	return nil
}

func (s *captureStore) snapshot() []store.DebugCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]store.DebugCall(nil), s.calls...)
}

func TestRecorderPersistsSanitizedCallShape(t *testing.T) {
	st := &captureStore{}
	rec := New(st)
	rec.ObserveCall(llm.Call{
		CreatedAt:         time.Unix(1700000000, 0).UTC(),
		Executor:          llm.ExecutorChatCLI,
		SessionID:         "s1",
		TurnID:            "t1",
		Model:             "model-1",
		Endpoint:          "http://upstream",
		Status:            "ok",
		LatencyMS:         42,
		RequestJSON:       `{"messages":[]}`,
		ResponseRaw:       "data: {...}\n",
		OutputText:        "hello",
		ToolCalls:         []llm.ToolCall{{ID: "c1", Name: "search", Arguments: `{"q":"x"}`}},
		Usage:             llm.Usage{PromptTokens: 100, CompletionTokens: 5, TotalTokens: 105, CachedTokens: 80},
		RequestTruncated:  false,
		ResponseTruncated: true,
		ReasoningRedacted: true,
	})
	rec.Close()

	calls := st.snapshot()
	if len(calls) != 1 {
		t.Fatalf("persisted %d calls, want 1", len(calls))
	}
	got := calls[0]
	if got.Executor != llm.ExecutorChatCLI || got.SessionID != "s1" || got.TurnID != "t1" ||
		got.Model != "model-1" || got.Endpoint != "http://upstream" || got.Status != "ok" ||
		got.LatencyMS != 42 {
		t.Fatalf("call meta = %+v", got)
	}
	if got.PromptTokens != 100 || got.CompletionTokens != 5 || got.TotalTokens != 105 || got.CachedTokens != 80 {
		t.Fatalf("usage = %+v", got)
	}
	if got.RawRequest != `{"messages":[]}` || got.RawResponse != "data: {...}\n" || got.OutputText != "hello" {
		t.Fatalf("raw fields = %+v", got)
	}
	if !got.ResponseTruncated || !got.ReasoningRedacted || got.RequestTruncated {
		t.Fatalf("flags = %+v", got)
	}
	var callsJSON []llm.ToolCall
	if err := json.Unmarshal([]byte(got.ToolCallsJSON), &callsJSON); err != nil {
		t.Fatalf("ToolCallsJSON = %q: %v", got.ToolCallsJSON, err)
	}
	if len(callsJSON) != 1 || callsJSON[0].Name != "search" {
		t.Fatalf("tool calls = %+v", callsJSON)
	}
}

func TestNilRecorderIsNoop(t *testing.T) {
	var rec *Recorder
	rec.ObserveCall(llm.Call{})
	rec.Close()
}

func TestRecorderDropsWhenQueueIsFull(t *testing.T) {
	block := make(chan struct{})
	rec := &Recorder{
		store: storeFunc(func(ctx context.Context, call store.DebugCall) error {
			<-block
			return nil
		}),
		queue: make(chan llm.Call, 1),
		done:  make(chan struct{}),
	}
	// Do not start the worker: fill the single slot and verify ObserveCall does
	// not block when a second call arrives.
	rec.ObserveCall(llm.Call{})
	done := make(chan struct{})
	go func() {
		rec.ObserveCall(llm.Call{})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("ObserveCall blocked on a full queue")
	}
	close(block)
}

type storeFunc func(ctx context.Context, call store.DebugCall) error

func (f storeFunc) RecordDebugCall(ctx context.Context, call store.DebugCall) error {
	return f(ctx, call)
}
