package core

import (
	"context"
	"time"
)

// abortSendTimeout bounds how long a cancelled run waits for the consumer to
// take its final event. A run that is already abandoned must not block the
// goroutine forever.
const abortSendTimeout = 200 * time.Millisecond

// runStream owns the run id and the sequence numbers of one run's event stream,
// so every core stamps its events the same way.
type runStream struct {
	id  string
	out chan<- Event
	seq int
}

func newRunStream(id string, out chan<- Event) *runStream {
	if id == "" {
		id = newRunID()
	}
	return &runStream{id: id, out: out}
}

// emit stamps ev and sends it. It reports false once the caller has cancelled,
// which every core treats as "stop now".
func (s *runStream) emit(ctx context.Context, ev Event) bool {
	ev.RunID = s.id
	ev.Seq = s.seq
	ev.At = time.Now()
	s.seq++
	select {
	case s.out <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

// abortEnd reports why a run stopped. It runs on an already cancelled context,
// so it waits only briefly for the reader instead of giving up silently: the
// transport treats a bare close as a failed run, and a missing reason makes that
// failure useless to debug.
func (s *runStream) abortEnd(ctx context.Context) {
	reason := "run cancelled"
	if err := ctx.Err(); err != nil {
		reason = err.Error()
	}
	ev := Event{Type: EventRunEnd, State: RunAborted, Code: CodeCanceled, Message: reason}
	ev.RunID = s.id
	ev.Seq = s.seq
	ev.At = time.Now()
	s.seq++
	timer := time.NewTimer(abortSendTimeout)
	defer timer.Stop()
	select {
	case s.out <- ev:
	case <-timer.C:
	}
}
