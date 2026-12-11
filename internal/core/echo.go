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
}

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
		emit := func(ev Event) bool {
			ev.RunID = runID
			ev.Seq = seq
			ev.At = time.Now()
			seq++
			select {
			case out <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}

		if !emit(Event{Type: EventRunStart, State: RunRunning}) {
			return
		}
		for _, chunk := range chunkText(in.Text, size) {
			if !emit(Event{Type: EventTextDelta, Text: chunk}) {
				return
			}
		}
		emit(Event{Type: EventRunEnd, State: RunDone})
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
