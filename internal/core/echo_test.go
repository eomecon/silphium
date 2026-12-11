package core

import (
	"context"
	"strings"
	"testing"
)

func TestEchoStreamsInputBack(t *testing.T) {
	e := NewEcho()
	e.ChunkRunes = 3

	in := Input{SessionID: "session:test", Text: "你好，世界 hello"}
	events, err := e.Run(context.Background(), in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	var (
		got      strings.Builder
		sawStart bool
		sawEnd   bool
		seq      int
	)
	for ev := range events {
		if ev.RunID == "" {
			t.Fatalf("event %q has no run id", ev.Type)
		}
		if ev.Seq != seq {
			t.Fatalf("event %q seq = %d, want %d", ev.Type, ev.Seq, seq)
		}
		seq++
		switch ev.Type {
		case EventRunStart:
			sawStart = true
			if ev.State != RunRunning {
				t.Fatalf("run.start state = %q", ev.State)
			}
		case EventTextDelta:
			got.WriteString(ev.Text)
		case EventRunEnd:
			sawEnd = true
			if ev.State != RunDone {
				t.Fatalf("run.end state = %q", ev.State)
			}
		default:
			t.Fatalf("unexpected event %q", ev.Type)
		}
	}

	if !sawStart || !sawEnd {
		t.Fatalf("missing lifecycle events: start=%v end=%v", sawStart, sawEnd)
	}
	if got.String() != in.Text {
		t.Fatalf("streamed %q, want %q", got.String(), in.Text)
	}
}

func TestEchoStopsOnCancel(t *testing.T) {
	e := NewEcho()
	e.ChunkRunes = 1

	ctx, cancel := context.WithCancel(context.Background())
	events, err := e.Run(ctx, Input{Text: strings.Repeat("a", 100)})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	first := <-events
	if first.Type != EventRunStart {
		t.Fatalf("first event = %q", first.Type)
	}
	cancel()

	// A cancelled run must still report how it ended, and it must never claim
	// done: the transport decides what to persist from this last event.
	var last Event
	for ev := range events {
		last = ev
	}
	if last.Type != EventRunEnd {
		t.Fatalf("last event = %q, want run.end", last.Type)
	}
	if last.State != RunAborted {
		t.Fatalf("run.end state = %q, want aborted", last.State)
	}
	if last.Code != CodeCanceled || last.Message == "" {
		t.Fatalf("run.end code/message = %q/%q, want a cancelled run with a reason", last.Code, last.Message)
	}
}

func TestChunkTextKeepsRunesWhole(t *testing.T) {
	got := chunkText("中文ab", 2)
	want := []string{"中文", "ab"}
	if len(got) != len(want) {
		t.Fatalf("chunks = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("chunk %d = %q, want %q", i, got[i], want[i])
		}
	}
}
