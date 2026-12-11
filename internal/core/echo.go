package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"
)

// Echo is a model-free core: it streams the user's own text back as the
// assistant reply. It remains the test double for the whole path (turn -> run
// stream -> turn); it is no longer the default core, Chat is.
type Echo struct {
	// ChunkRunes is how many runes one text.delta carries.
	ChunkRunes int
	// Delay is the pause between chunks. Zero streams as fast as the consumer
	// takes it; a real model is slow, so a non-zero delay is the only way to
	// stand in the middle of a run and interrupt it by hand.
	Delay time.Duration
}

// NewEcho returns an Echo core with the default chunk size.
func NewEcho() *Echo {
	return &Echo{ChunkRunes: 8}
}

// Run implements Core.
func (e *Echo) Run(ctx context.Context, in Input) (<-chan Event, error) {
	size := e.ChunkRunes
	if size <= 0 {
		size = 8
	}

	out := make(chan Event)
	go func() {
		defer close(out)
		s := newRunStream(in.RunID, out)

		if !s.emit(ctx, Event{Type: EventRunStart, State: RunRunning}) {
			s.abortEnd(ctx)
			return
		}
		for _, chunk := range chunkText(in.Text, size) {
			if !s.emit(ctx, Event{Type: EventTextDelta, Text: chunk}) {
				s.abortEnd(ctx)
				return
			}
			if e.Delay > 0 {
				timer := time.NewTimer(e.Delay)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					s.abortEnd(ctx)
					return
				}
			}
		}
		// A cancelled run must never be reported as done, even when every chunk
		// happened to be delivered before the cancellation was observed.
		if ctx.Err() != nil {
			s.abortEnd(ctx)
			return
		}
		if !s.emit(ctx, Event{Type: EventRunEnd, State: RunDone}) {
			s.abortEnd(ctx)
		}
	}()

	return out, nil
}

// chunkText splits s into chunks of n runes so multi-byte text stays intact.
func chunkText(s string, n int) []string {
	runes := []rune(s)
	chunks := make([]string, 0, len(runes)/n+1)
	for len(runes) > 0 {
		take := n
		if take > len(runes) {
			take = len(runes)
		}
		chunks = append(chunks, string(runes[:take]))
		runes = runes[take:]
	}
	return chunks
}

func newRunID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "run-" + time.Now().Format("20060102T150405.000000000")
	}
	return "run-" + hex.EncodeToString(b)
}
