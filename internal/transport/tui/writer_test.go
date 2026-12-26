package tui

import (
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// recorder stands in for *tea.Program: it collects every message the writer
// sends, which is how the tests count frames.
type recorder struct {
	mu   sync.Mutex
	msgs []tea.Msg
}

func (r *recorder) send(msg tea.Msg) {
	r.mu.Lock()
	r.msgs = append(r.msgs, msg)
	r.mu.Unlock()
}

func (r *recorder) take(t *testing.T) []tea.Msg {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.msgs
	r.msgs = nil
	return out
}

// TestWriterMergesDeltas is the redraw budget: 2000 writes of 1 byte each,
// spread over real time the way a stream arrives, must reach the program as far
// fewer than 2000 messages, and the concatenation must still be complete.
func TestWriterMergesDeltas(t *testing.T) {
	var rec recorder
	w := NewWriter()
	w.Attach(rec.send)
	defer w.Close()

	const deltas = 2000
	want := strings.Repeat("字", deltas)

	start := time.Now()
	for i := 0; i < deltas; i++ {
		if _, err := w.Write([]byte("字")); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		// 每次写入之间留一点间隔，让 50 ms 窗口真正被跨过，而不是塌成一次 flush。
		// time.Sleep 的实际粒度约 1 ms（不是 200µs），所以总耗时会到 2 s 上下——
		// 帧数上限按实测耗时算，不写死。
		time.Sleep(200 * time.Microsecond)
	}
	w.Flush()
	elapsed := time.Since(start)

	msgs := rec.take(t)
	maxFrames := int(elapsed/flushInterval) + 2 // 每窗口最多一条，末尾 Flush 再补一条
	t.Logf("2000 次写入（200µs 间隔，总耗时 %s）→ %d 条 streamFlushMsg（上限 %d）", elapsed, len(msgs), maxFrames)
	if len(msgs) > maxFrames {
		t.Fatalf("%d 次写入产生了 %d 条 streamFlushMsg，超过上限 %d（耗时 %s）", deltas, len(msgs), maxFrames, elapsed)
	}

	var got strings.Builder
	for i, msg := range msgs {
		flush, ok := msg.(streamFlushMsg)
		if !ok {
			t.Fatalf("第 %d 条消息类型是 %T，期望 streamFlushMsg", i, msg)
		}
		got.WriteString(flush.text)
	}
	if got.String() != want {
		t.Fatalf("拼接后文本不完整：得到 %d 字，期望 %d 字", len([]rune(got.String())), deltas)
	}
}

// TestWriterEmptyFlushSendsNothing guards the ordering rule: a timer that fires
// just after a turn was drained must not deliver an empty frame.
func TestWriterEmptyFlushSendsNothing(t *testing.T) {
	var rec recorder
	w := NewWriter()
	w.Attach(rec.send)
	defer w.Close()

	_, _ = w.Write([]byte("a"))
	w.Flush()
	w.Flush()

	msgs := rec.take(t)
	if len(msgs) != 1 {
		t.Fatalf("得到 %d 条消息，期望 1 条（第二次空 flush 不应发送）", len(msgs))
	}
}

// TestWriterScrollbackMode covers the slash-command path: the same merging, but
// the text is marked for printing above the live area.
func TestWriterScrollbackMode(t *testing.T) {
	var rec recorder
	w := NewWriter()
	w.Attach(rec.send)
	defer w.Close()

	w.Scrollback(true)
	_, _ = w.Write([]byte("/mem 编号 3 条\n"))
	w.Flush()

	msgs := rec.take(t)
	if len(msgs) != 1 {
		t.Fatalf("得到 %d 条消息，期望 1 条", len(msgs))
	}
	print, ok := msgs[0].(printFlushMsg)
	if !ok {
		t.Fatalf("消息类型是 %T，期望 printFlushMsg", msgs[0])
	}
	if print.text != "/mem 编号 3 条\n" {
		t.Fatalf("内容 %q 不符", print.text)
	}
}
