// Package debuglog bridges llm call capture to durable debug storage without
// making the model client wait on the database.
package debuglog

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/store"
)

const (
	queueSize      = 64
	persistTimeout = 2 * time.Second
)

// Store is the slice of *store.Store the recorder writes to.
type Store interface {
	RecordDebugCall(ctx context.Context, call store.DebugCall) error
}

// Recorder queues captured calls and persists them on a background worker.
type Recorder struct {
	store     Store
	queue     chan llm.Call
	done      chan struct{}
	mu        sync.RWMutex
	closed    bool
	closeOnce sync.Once
}

// New starts a recorder backed by st.
func New(st Store) *Recorder {
	r := &Recorder{
		store: st,
		queue: make(chan llm.Call, queueSize),
		done:  make(chan struct{}),
	}
	go r.run()
	return r
}

// ObserveCall implements llm.Observer. A full queue drops the capture rather
// than slowing down the conversation.
func (r *Recorder) ObserveCall(call llm.Call) {
	if r == nil || r.store == nil {
		return
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		return
	}
	select {
	case r.queue <- call:
	default:
	}
}

// Close stops accepting captures and waits for queued writes to finish.
func (r *Recorder) Close() {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		close(r.queue)
		r.mu.Unlock()
		<-r.done
	})
}

func (r *Recorder) run() {
	defer close(r.done)
	if pruner, ok := r.store.(interface {
		PruneDebugCalls(ctx context.Context, before time.Time) error
	}); ok {
		ctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
		_ = pruner.PruneDebugCalls(ctx, time.Now().Add(-store.DebugCallTTL))
		cancel()
	}
	for call := range r.queue {
		ctx, cancel := context.WithTimeout(context.Background(), persistTimeout)
		_ = r.store.RecordDebugCall(ctx, toStoreCall(call))
		cancel()
	}
}

func toStoreCall(call llm.Call) store.DebugCall {
	toolCalls := ""
	if len(call.ToolCalls) > 0 {
		if raw, err := json.Marshal(call.ToolCalls); err == nil {
			toolCalls = string(raw)
		}
	}
	return store.DebugCall{
		CreatedAt:         call.CreatedAt,
		Executor:          call.Executor,
		SessionID:         call.SessionID,
		TurnID:            call.TurnID,
		Model:             call.Model,
		Endpoint:          call.Endpoint,
		Status:            call.Status,
		ErrorCode:         call.ErrorCode,
		ErrorMessage:      call.ErrorMessage,
		LatencyMS:         call.LatencyMS,
		TTFTMS:            call.TTFTMS,
		FinishReason:      call.FinishReason,
		PromptChars:       call.PromptChars,
		SystemChars:       call.SystemChars,
		MessagesCount:     call.MessagesCount,
		ToolsCount:        call.ToolsCount,
		OutputChars:       call.OutputChars,
		ToolCallCount:     call.ToolCallCount,
		PromptTokens:      call.Usage.PromptTokens,
		CompletionTokens:  call.Usage.CompletionTokens,
		TotalTokens:       call.Usage.TotalTokens,
		CachedTokens:      call.Usage.CachedTokens,
		CacheWriteTokens:  call.Usage.CacheWriteTokens,
		RawRequest:        call.RequestJSON,
		RawResponse:       call.ResponseRaw,
		OutputText:        call.OutputText,
		ToolCallsJSON:     toolCalls,
		RequestTruncated:  call.RequestTruncated,
		ResponseTruncated: call.ResponseTruncated,
		ReasoningRedacted: call.ReasoningRedacted,
	}
}
