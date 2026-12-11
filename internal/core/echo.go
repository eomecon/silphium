package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"
)

// Echo is a model-free core: it streams the user's own text back as the
// assistant reply. It exists to exercise the whole path (turn -> run stream ->
// turn) before a model is wired in.
type Echo struct {
	// ChunkRunes is how many runes one text.delta carries.
	ChunkRunes int
	// Delay is the pause between chunks. Zero streams as fast as the consumer
	// takes it; a real model is slow, so a non-zero delay is the only way to
	// stand in the middle of a run and interrupt it by hand.
	Delay time.Duration
}

// abortSendTimeout bounds how long a cancelled run waits for the consumer to
// take its final event. A run that is already abandoned must not block the
// goroutine forever.
const abortSendTimeout = 200 * time.Millisecond

// NewEcho returns an Echo core with the default chunk size.
func NewEcho() *Echo {
	return &Echo{ChunkRunes: 8}
}

// Run implements Core.
func (e *Echo) Run(ctx context.Context, in Input) (<-chan Event, error) {
	runID := in.RunID
	if runID == "" {
		runID = newRunID()
	}
	size := e.ChunkRunes
	if size <= 0 {
		size = 8
	}

	out := make(chan Event)
	go func() {
		defer close(out)

		seq := 0
		stamp := func(ev Event) Event {
			ev.RunID = runID
			ev.Seq = seq
			ev.At = time.Now()
			seq++
			return ev
		}
		emit := func(ev Event) bool {
			ev = stamp(ev)
			select {
			case out <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}
		// emitAborted reports why the run stopped. It runs on an already
		// cancelled context, so it waits only briefly for the reader instead of
		// giving up silently: the transport treats a bare close as a failed run,
		// and a missing reason makes that failure useless to debug.
		emitAborted := func() {
			reason := "run cancelled"
			if err := ctx.Err(); err != nil {
				reason = err.Error()
			}
			ev := stamp(Event{Type: EventRunEnd, State: RunAborted, Code: CodeCanceled, Message: reason})
			timer := time.NewTimer(abortSendTimeout)
			defer timer.Stop()
			select {
			case out <- ev:
			case <-timer.C:
			}
		}

		if !emit(Event{Type: EventRunStart, State: RunRunning}) {
			emitAborted()
			return
		}
		for _, chunk := range chunkText(in.Text, size) {
			if !emit(Event{Type: EventTextDelta, Text: chunk}) {
				emitAborted()
				return
			}
			if e.Delay > 0 {
				timer := time.NewTimer(e.Delay)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					emitAborted()
					return
				}
			}
		}
		// A cancelled run must never be reported as done, even when every chunk
		// happened to be delivered before the cancellation was observed.
		if ctx.Err() != nil {
			emitAborted()
			return
		}
		if !emit(Event{Type: EventRunEnd, State: RunDone}) {
			emitAborted()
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
