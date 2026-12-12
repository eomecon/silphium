package tui

import (
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
)

// flushInterval is how long text is accumulated before one message is sent.
//
// cli.App.collect writes to App.Out once per delta, and a delta is a token. A
// message and a full frame per token is what makes a long Chinese answer
// flicker; merging for 50 ms turns a 2000-write answer into a few dozen frames.
const flushInterval = 50 * time.Millisecond

// streamFlushMsg carries the text accumulated since the previous flush. It is
// the only message the live area listens to.
type streamFlushMsg struct{ text string }

// printFlushMsg carries text that belongs in the scrollback (slash-command
// output) instead of the live area. It is printed line by line by the model.
type printFlushMsg struct{ text string }

// Writer adapts cli.App.Out, an io.Writer, to tea messages.
//
// Write never sends: it appends and arms a one-shot timer, so the program sees
// one message per flushInterval at most. Flush is also called by the turn
// goroutine before it reports completion, so the last bytes of a reply are
// always delivered ahead of the message that settles the turn.
type Writer struct {
	mu    sync.Mutex
	buf   strings.Builder
	timer *time.Timer
	send  func(tea.Msg)
	// scrollback routes flushed text to the scrollback instead of the live
	// area. Slash commands print there; a run streams into the live area.
	scrollback bool
	closed     bool
}

func NewWriter() *Writer { return &Writer{} }

// Attach binds the program's Send. It must happen before the program runs,
// because the turn goroutine may write from the moment it starts.
func (w *Writer) Attach(send func(tea.Msg)) {
	w.mu.Lock()
	w.send = send
	w.mu.Unlock()
}

// Write implements io.Writer. It never blocks on the program: the buffer and
// the timer are guarded by the writer's own mutex.
func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return len(p), nil
	}
	w.buf.Write(p)
	if w.timer == nil {
		w.timer = time.AfterFunc(flushInterval, w.Flush)
	}
	return len(p), nil
}

// Flush drains the buffer into at most one message. An empty buffer sends
// nothing, which is what keeps a late timer from delivering an empty frame
// after a turn has already been printed.
func (w *Writer) Flush() {
	w.mu.Lock()
	text := w.buf.String()
	w.buf.Reset()
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	send, scrollback := w.send, w.scrollback
	w.mu.Unlock()

	if text == "" || send == nil {
		return
	}
	if scrollback {
		send(printFlushMsg{text: text})
		return
	}
	send(streamFlushMsg{text: text})
}

// Scrollback switches the destination of flushed text.
func (w *Writer) Scrollback(on bool) {
	w.mu.Lock()
	w.scrollback = on
	w.mu.Unlock()
}

// Close stops the timer; writes after it are dropped.
func (w *Writer) Close() {
	w.mu.Lock()
	w.closed = true
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	w.mu.Unlock()
}
