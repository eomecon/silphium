package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/llm"
)

// fakeClient scripts a stream and records the request it was given.
type fakeClient struct {
	req  llm.Request
	run  func(ctx context.Context, out chan<- llm.Chunk)
	fail error // returned instead of a stream: the request never started
}

func (f *fakeClient) Stream(ctx context.Context, req llm.Request) (<-chan llm.Chunk, error) {
	f.req = req
	if f.fail != nil {
		return nil, f.fail
	}
	out := make(chan llm.Chunk)
	go func() {
		defer close(out)
		f.run(ctx, out)
	}()
	return out, nil
}

// sendChunk pushes one chunk unless the run was cancelled.
func sendChunk(ctx context.Context, out chan<- llm.Chunk, chunk llm.Chunk) bool {
	select {
	case out <- chunk:
		return true
	case <-ctx.Done():
		return false
	}
}

// runChat collects every event of one run.
func runChat(t *testing.T, c *Chat, in Input) []Event {
	t.Helper()
	events, err := c.Run(context.Background(), in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	var out []Event
	for ev := range events {
		out = append(out, ev)
	}
	return out
}

// lastEvent returns the final event of a run.
func lastEvent(t *testing.T, events []Event) Event {
	t.Helper()
	if len(events) == 0 {
		t.Fatal("run produced no events")
	}
	return events[len(events)-1]
}

func TestChatStreamsContentAndEndsDone(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Text: "你好"})
		sendChunk(ctx, out, llm.Chunk{Text: "，世界"})
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}}

	events := runChat(t, NewChat(client), Input{
		SessionID: "session:test",
		Text:      "打个招呼",
		History: []Message{
			{Role: "user", Content: "早"},
			{Role: "assistant", Content: "早，什么事"},
		},
	})

	var (
		text     strings.Builder
		sawStart bool
		seq      int
	)
	for _, ev := range events {
		if ev.RunID == "" || ev.Seq != seq {
			t.Fatalf("event %q has run id %q and seq %d, want a stamped stream", ev.Type, ev.RunID, ev.Seq)
		}
		seq++
		switch ev.Type {
		case EventRunStart:
			sawStart = true
		case EventTextDelta:
			text.WriteString(ev.Text)
		}
	}
	if !sawStart {
		t.Fatal("no run.start")
	}
	if got := text.String(); got != "你好，世界" {
		t.Fatalf("streamed %q", got)
	}
	if end := lastEvent(t, events); !end.Ended() {
		t.Fatalf("last event = %+v, want run.end(done)", end)
	}

	// The request carries the replayed history and the current user line last.
	want := []llm.Message{
		{Role: "user", Content: "早"},
		{Role: "assistant", Content: "早，什么事"},
		{Role: "user", Content: "打个招呼"},
	}
	if len(client.req.Messages) != len(want) {
		t.Fatalf("request messages = %+v, want %d", client.req.Messages, len(want))
	}
	for i := range want {
		got := client.req.Messages[i]
		if got.Role != want[i].Role || got.Content != want[i].Content {
			t.Fatalf("message %d = %+v, want %+v", i, got, want[i])
		}
	}
}

// TestChatReportsErrorChunkKeepsCode: an error chunk becomes an error event and
// a failed run, carrying the client's own code so it can be stored.
func TestChatReportsErrorChunkKeepsCode(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Text: "说到一半"})
		sendChunk(ctx, out, llm.Chunk{Code: "HTTP_500", Message: "boom"})
	}}

	events := runChat(t, NewChat(client), Input{Text: "hi"})
	if len(events) < 3 {
		t.Fatalf("events = %+v", events)
	}
	errEvent := events[len(events)-2]
	if errEvent.Type != EventError || errEvent.Code != "HTTP_500" || errEvent.Message != "boom" {
		t.Fatalf("error event = %+v", errEvent)
	}
	end := lastEvent(t, events)
	if end.Type != EventRunEnd || end.State != RunFailed || end.Code != "HTTP_500" {
		t.Fatalf("run.end = %+v, want failed with the same code", end)
	}
	if end.Ended() {
		t.Fatal("a failed run must not look done")
	}
}

// TestChatAbortsWhenStreamClosesWithoutDone is the rule the transport depends
// on: a channel that just closes is not a finished answer.
func TestChatAbortsWhenStreamClosesWithoutDone(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Text: "半截"})
		// No Done chunk: the channel closes here.
	}}

	events := runChat(t, NewChat(client), Input{Text: "hi"})
	end := lastEvent(t, events)
	if end.Type != EventRunEnd {
		t.Fatalf("last event = %+v, want run.end", end)
	}
	if end.State != RunAborted {
		t.Fatalf("state = %q, want aborted", end.State)
	}
	if end.Ended() {
		t.Fatal("a closed stream without done was reported as done")
	}
	if end.Message == "" {
		t.Fatal("aborted run has no reason")
	}
}

// TestChatAbortsOnCancel: cancelling mid-stream ends the run as aborted and the
// goroutine returns instead of hanging on the dead stream.
func TestChatAbortsOnCancel(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Text: "开始"})
		<-ctx.Done()
	}}

	ctx, cancel := context.WithCancel(context.Background())
	events, err := NewChat(client).Run(ctx, Input{Text: "长故事"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	// Cancel once the first delta is on the wire.
	first := <-events
	if first.Type != EventRunStart {
		t.Fatalf("first event = %+v", first)
	}
	<-events
	cancel()

	var last Event
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				if last.Type != EventRunEnd || last.State != RunAborted || last.Code != CodeCanceled {
					t.Fatalf("last event = %+v, want run.end(aborted, canceled)", last)
				}
				if last.Message == "" {
					t.Fatal("aborted run has no reason")
				}
				return
			}
			last = ev
		case <-deadline:
			t.Fatal("run did not end after cancellation")
		}
	}
}

// TestChatReportsStreamStartFailure: a client that cannot open a stream still
// produces a storable error event and a failed run, not a bare error return.
func TestChatReportsStreamStartFailure(t *testing.T) {
	client := &fakeClient{fail: errors.New("llm: 连接 http://127.0.0.1:1/v1 失败: connection refused")}

	events := runChat(t, NewChat(client), Input{Text: "hi"})

	var sawError bool
	for _, ev := range events {
		if ev.Type == EventError && ev.Code == CodeUpstream && strings.Contains(ev.Message, "connection refused") {
			sawError = true
		}
	}
	if !sawError {
		t.Fatalf("no upstream error event: %+v", events)
	}
	end := lastEvent(t, events)
	if end.State != RunFailed || end.Code != CodeUpstream || !strings.Contains(end.Message, "127.0.0.1:1") {
		t.Fatalf("run.end = %+v", end)
	}
}

func TestChatIncludesProjectPathContext(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Text: "ok"})
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}}

	events := runChat(t, NewChat(client), Input{
		Text:        "现在在哪个项目？",
		ProjectPath: " /tmp/demo-project ",
	})
	if end := lastEvent(t, events); !end.Ended() {
		t.Fatalf("run.end = %+v, want done", end)
	}

	if len(client.req.Messages) != 2 {
		t.Fatalf("request messages = %+v, want project context plus user line", client.req.Messages)
	}
	contextMessage := client.req.Messages[0]
	const wantContext = `<project_context>
{
  "project": "demo-project",
  "path": "/tmp/demo-project"
}
</project_context>`
	if contextMessage.Role != "system" || contextMessage.Content != wantContext {
		t.Fatalf("project context message = %+v", contextMessage)
	}
	if user := client.req.Messages[1]; user.Role != "user" || user.Content != "现在在哪个项目？" {
		t.Fatalf("user message = %+v", user)
	}
}

func TestProjectMessageIgnoresBlankPath(t *testing.T) {
	messages := wireMessages(Input{Text: "hi", ProjectPath: " \n\t "}, background{})
	if len(messages) != 1 || messages[0].Role != "user" || messages[0].Content != "hi" {
		t.Fatalf("messages = %+v, want only the user line", messages)
	}
}

func TestChatRequiresClient(t *testing.T) {
	if _, err := NewChat(nil).Run(context.Background(), Input{Text: "hi"}); err == nil {
		t.Fatal("a core without a client should fail at Run")
	}
}
