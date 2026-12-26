package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/llm"
)

// syncBuffer is an output sink the test can read while the app is still writing.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// newGateway runs a fake OpenAI-compatible SSE endpoint. Every frame the handler
// writes is flushed immediately, so the client sees chunks as they happen.
func newGateway(t *testing.T, handle func(w http.ResponseWriter)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		handle(w)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func writeSSE(t *testing.T, w http.ResponseWriter, payload string) {
	t.Helper()
	// t.Errorf, not Fatalf: the handler runs on the server's own goroutine.
	if _, err := io.WriteString(w, "data: "+payload+"\n\n"); err != nil {
		t.Errorf("写 SSE 失败: %v", err)
	}
	w.(http.Flusher).Flush()
}

// chatCore wires the real model client to a fake endpoint: this is the whole
// llm -> core -> transport chain with the database stubbed out.
func chatCore(srv *httptest.Server) core.Core {
	return core.NewChat(llm.NewOpenAI(llm.Config{BaseURL: srv.URL, Model: "test-model", Timeout: 5 * time.Second}))
}

// TestTurnStoresOnlyContentFromGateway: reasoning fragments never reach the
// stored assistant turn, even though the gateway sends them interleaved.
func TestTurnStoresOnlyContentFromGateway(t *testing.T) {
	srv := newGateway(t, func(w http.ResponseWriter) {
		writeSSE(t, w, `{"choices":[{"index":0,"delta":{"content":"sil"}}]}`)
		writeSSE(t, w, `{"choices":[{"index":0,"delta":{"reasoning_content":"思考：用户问名字"}}]}`)
		writeSSE(t, w, `{"choices":[{"index":0,"delta":{"content":"phium"}}]}`)
		writeSSE(t, w, `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		writeSSE(t, w, "[DONE]")
	})

	app, st, out, session := newTestApp(t)
	app.Core = chatCore(srv)

	if err := app.turn(context.Background(), session.ID, "你叫什么"); err != nil {
		t.Fatalf("turn: %v", err)
	}

	turns, err := st.Turns(context.Background(), session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("stored %d turns, want 2: %+v", len(turns), turns)
	}
	if turns[1].Content != "silphium" {
		t.Fatalf("assistant content = %q, want only the delta.content parts", turns[1].Content)
	}
	if turns[1].Interrupted {
		t.Fatalf("complete reply marked interrupted: %+v", turns[1])
	}
	if strings.Contains(out.String(), "思考") {
		t.Fatalf("reasoning leaked to the terminal: %q", out.String())
	}
}

// TestTurnMarksInterruptedWhenGatewayTruncates: the gateway dies mid-answer.
// What the user saw is stored, flagged, and kept out of the next prompt.
func TestTurnMarksInterruptedWhenGatewayTruncates(t *testing.T) {
	srv := newGateway(t, func(w http.ResponseWriter) {
		writeSSE(t, w, `{"choices":[{"index":0,"delta":{"content":"半截"}}]}`)
		writeSSE(t, w, `{"choices":[{"index":0,"delta":{"content":"回答"}}]}`)
		// Return without [DONE]: the connection ends here.
	})

	app, st, out, session := newTestApp(t)
	app.Core = chatCore(srv)

	if err := app.turn(context.Background(), session.ID, "写个长的"); err != nil {
		t.Fatalf("turn: %v", err)
	}

	turns, err := st.Turns(context.Background(), session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("stored %d turns, want 2: %+v", len(turns), turns)
	}
	if !turns[1].Interrupted || turns[1].Content != "半截回答" {
		t.Fatalf("assistant turn = %+v", turns[1])
	}
	if !strings.Contains(out.String(), "stream_truncated") {
		t.Fatalf("output does not name the failure: %q", out.String())
	}

	// The truncated reply must not come back as context.
	next := &scriptCore{script: func(ctx context.Context, out chan<- core.Event) {
		emit(ctx, out, core.Event{Type: core.EventTextDelta, Text: "ok"})
		emit(ctx, out, core.Event{Type: core.EventRunEnd, State: core.RunDone})
	}}
	app.Core = next
	if err := app.turn(context.Background(), session.ID, "接着说"); err != nil {
		t.Fatalf("second turn: %v", err)
	}
	for _, message := range next.input.History {
		if message.Content == "半截回答" {
			t.Fatalf("interrupted reply leaked into history: %+v", next.input.History)
		}
	}
	if len(next.input.History) != 1 || next.input.History[0].Content != "写个长的" {
		t.Fatalf("history = %+v, want only the first user turn", next.input.History)
	}
}

// TestTurnReportsGatewayHTTP500: an upstream refusal surfaces as an error with
// the status code, and nothing is stored as an assistant reply.
func TestTurnReportsGatewayHTTP500(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":{"message":"boom: upstream is angry"}}`)
	}))
	defer srv.Close()

	app, st, _, session := newTestApp(t)
	app.Core = chatCore(srv)

	// No text means no reply to keep, so the code travels back as the turn's
	// error and the chat loop prints it.
	err := app.turn(context.Background(), session.ID, "你好")
	if err == nil || !strings.Contains(err.Error(), "HTTP_500") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("turn error = %v, want HTTP_500 and the upstream message", err)
	}

	turns, err := st.Turns(context.Background(), session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	if len(turns) != 1 || turns[0].Role != "user" {
		t.Fatalf("turns = %+v, want only the user turn: no text means no reply to keep", turns)
	}
}

// TestTurnMarksInterruptedAfterGateway500MidAnswer: text followed by an upstream
// error is a stored, flagged reply.
func TestTurnMarksInterruptedAfterGatewayError(t *testing.T) {
	srv := newGateway(t, func(w http.ResponseWriter) {
		writeSSE(t, w, `{"choices":[{"index":0,"delta":{"content":"先说一半"}}]}`)
		writeSSE(t, w, `{"error":{"message":"upstream reset","type":"server_error"}}`)
	})

	app, st, _, session := newTestApp(t)
	app.Core = chatCore(srv)

	if err := app.turn(context.Background(), session.ID, "讲讲"); err != nil {
		t.Fatalf("turn: %v", err)
	}

	turns, err := st.Turns(context.Background(), session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("turns = %+v", turns)
	}
	if !turns[1].Interrupted || turns[1].Content != "先说一半" {
		t.Fatalf("assistant turn = %+v", turns[1])
	}
}

// TestChatExitsWhenCancelledAtPrompt: Ctrl-C while waiting for input used to
// hang, because the read sat in the syscall. It must return promptly now.
func TestChatExitsWhenCancelledAtPrompt(t *testing.T) {
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()

	st := newFakeStore()
	out := &syncBuffer{}
	app := &App{
		Store: st,
		Core:  &scriptCore{script: func(ctx context.Context, out chan<- core.Event) {}},
		In:    pr,
		Out:   out,
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Chat(ctx, ChatOptions{New: true}) }()

	// Wait for the prompt before interrupting, so the test covers the read path.
	deadline := time.After(2 * time.Second)
	for !strings.Contains(out.String(), "你> ") {
		select {
		case <-deadline:
			t.Fatalf("no prompt appeared: %q", out.String())
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()

	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "中断") {
			t.Fatalf("Chat returned %v, want ErrInterrupted", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Chat did not return after cancellation at the prompt")
	}
	if !strings.Contains(out.String(), "半截回复按中断态存下了") {
		t.Fatalf("no interrupt hint: %q", out.String())
	}
}

// TestResumeBannerFlagsInterruptedTurn covers the replay half of the contract:
// after a restart, the interrupted row is visible but marked as not replayed.
func TestResumeBannerFlagsInterruptedTurn(t *testing.T) {
	st := newFakeStore()
	session, err := st.CreateSession(context.Background(), "会话", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := st.AppendTurn(context.Background(), session.ID, "user", "问题", false); err != nil {
		t.Fatalf("AppendTurn: %v", err)
	}
	if _, err := st.AppendTurn(context.Background(), session.ID, "assistant", "半截回复", true); err != nil {
		t.Fatalf("AppendTurn: %v", err)
	}

	out := &syncBuffer{}
	app := &App{Store: st, Core: &scriptCore{script: func(ctx context.Context, out chan<- core.Event) {}}, In: strings.NewReader(""), Out: out}
	if err := app.Chat(context.Background(), ChatOptions{Resume: true}); err != nil {
		t.Fatalf("Chat: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "半截回复") || !strings.Contains(got, "中断，未进上下文") {
		t.Fatalf("resume banner = %q", got)
	}
}
