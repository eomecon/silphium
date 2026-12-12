package main

import (
	"context"
	"sync"

	"github.com/eomecon/silphium/internal/llm"
)

// recorder wraps the real client and keeps what went over the wire: the
// messages of the last stream (to measure what recall injected), the number of
// calls, and how many characters moved. It forwards everything unchanged, so
// extraction and answering still hit the real gateway.
type recorder struct {
	client *llm.OpenAI

	mu     sync.Mutex
	stream []llm.Message
	calls  int
	chars  int
}

// Stream implements llm.Client.
func (r *recorder) Stream(ctx context.Context, req llm.Request) (<-chan llm.Chunk, error) {
	r.mu.Lock()
	r.stream = req.Messages
	r.calls++
	r.chars += messageChars(req.Messages)
	r.mu.Unlock()

	src, err := r.client.Stream(ctx, req)
	if err != nil {
		return nil, err
	}

	out := make(chan llm.Chunk)
	go func() {
		defer close(out)
		for chunk := range src {
			r.mu.Lock()
			r.chars += len([]rune(chunk.Text))
			r.mu.Unlock()
			select {
			case out <- chunk:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// Complete implements llm.Completer.
func (r *recorder) Complete(ctx context.Context, req llm.Request) (llm.Reply, error) {
	r.mu.Lock()
	r.calls++
	r.chars += messageChars(req.Messages)
	r.mu.Unlock()

	reply, err := r.client.Complete(ctx, req)
	r.mu.Lock()
	r.chars += len([]rune(reply.Text))
	r.mu.Unlock()
	return reply, err
}

// clearStream forgets the last stream so the next case's question turn starts
// with a clean slate. The cumulative call and character counters are kept:
// they describe the whole run, not one case.
func (r *recorder) clearStream() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stream = nil
}

// lastStream returns the messages of the most recent stream request.
func (r *recorder) lastStream() []llm.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stream
}

// totals returns the call count and character count since reset.
func (r *recorder) totals() (calls, chars int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls, r.chars
}

// messageChars counts the characters of a request's messages.
func messageChars(messages []llm.Message) int {
	total := 0
	for _, m := range messages {
		total += len([]rune(m.Content))
	}
	return total
}
