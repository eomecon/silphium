package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

// newSSEServer starts a server that runs handle for every request.
func newSSEServer(t *testing.T, handle func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		handle(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// writeFrame writes one data: line and flushes it, so the client sees the
// chunk before the next one is produced.
func writeFrame(t *testing.T, w http.ResponseWriter, payload string) {
	t.Helper()
	// t.Errorf, not Fatalf: this runs on the server's goroutine.
	if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
		t.Errorf("写分片失败: %v", err)
	}
	w.(http.Flusher).Flush()
}

// contentFrame builds a delta frame carrying content.
func contentFrame(text string) string {
	b, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": text}}},
	})
	return string(b)
}

// reasoningFrame builds a delta frame carrying only reasoning_content.
func reasoningFrame(text string) string {
	b, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"reasoning_content": text}}},
	})
	return string(b)
}

// toolCallFrame builds a delta frame carrying one tool_call fragment. Empty
// fields are omitted, which is how providers split a call: the id comes once,
// the name may be split, and arguments arrive a piece at a time.
func toolCallFrame(index int, id, name, arguments string) string {
	fn := map[string]any{}
	if name != "" {
		fn["name"] = name
	}
	if arguments != "" {
		fn["arguments"] = arguments
	}
	call := map[string]any{"index": index, "function": fn}
	if id != "" {
		call["id"] = id
		call["type"] = "function"
	}
	b, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{call}}}},
	})
	return string(b)
}

// collect drains the stream into a slice.
func collect(t *testing.T, ch <-chan Chunk) []Chunk {
	t.Helper()
	var out []Chunk
	for chunk := range ch {
		out = append(out, chunk)
	}
	return out
}

func clientFor(srv *httptest.Server) *OpenAI {
	return NewOpenAI(Config{BaseURL: srv.URL, Model: "test-model", Timeout: 5 * time.Second})
}

// TestStreamContentOnly checks that reasoning fragments are dropped, that
// content arrives in order, and that the run ends with exactly one Done chunk.
func TestStreamContentOnly(t *testing.T) {
	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeFrame(t, w, contentFrame("Hel"))
		writeFrame(t, w, reasoningFrame("the user wants a greeting"))
		writeFrame(t, w, contentFrame("lo "))
		writeFrame(t, w, `{"choices":[],"usage":{"total_tokens":7}}`)
		writeFrame(t, w, contentFrame("world"))
		writeFrame(t, w, `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		writeFrame(t, w, "[DONE]")
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := clientFor(srv).Stream(ctx, Request{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}
	chunks := collect(t, ch)

	var text strings.Builder
	for _, chunk := range chunks {
		if chunk.Code != "" {
			t.Fatalf("意外的错误分片: %+v", chunk)
		}
		text.WriteString(chunk.Text)
	}
	if got := text.String(); got != "Hello world" {
		t.Fatalf("拼接结果 = %q, 期望 %q", got, "Hello world")
	}
	if len(chunks) != 4 {
		t.Fatalf("收到 %d 个分片, 期望 4: %+v", len(chunks), chunks)
	}
	if !chunks[len(chunks)-1].Done {
		t.Fatalf("最后一个分片不是 Done: %+v", chunks[len(chunks)-1])
	}
	// reasoning_content must never reach Text, not even glued into the answer.
	for _, chunk := range chunks {
		if strings.Contains(chunk.Text, "greeting") || strings.Contains(chunk.Message, "greeting") {
			t.Fatalf("reasoning 内容泄漏: %+v", chunk)
		}
	}
}

// TestStreamStopsAfterDone checks that nothing follows the [DONE] marker.
func TestStreamStopsAfterDone(t *testing.T) {
	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeFrame(t, w, contentFrame("ok"))
		writeFrame(t, w, "[DONE]")
		writeFrame(t, w, contentFrame("leak"))
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := clientFor(srv).Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}
	chunks := collect(t, ch)

	if len(chunks) != 2 {
		t.Fatalf("[DONE] 之后还有分片: %+v", chunks)
	}
	for _, chunk := range chunks {
		if strings.Contains(chunk.Text, "leak") {
			t.Fatalf("收到 [DONE] 之后的分片: %+v", chunk)
		}
	}
	if !chunks[1].Done {
		t.Fatalf("第二个分片不是 Done: %+v", chunks[1])
	}
}

// TestStreamHTTPError checks that a non-2xx response becomes an error chunk
// whose code is the status and whose message carries the body.
func TestStreamHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":{"message":"boom: model exploded"}}`)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := clientFor(srv).Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("HTTP 错误不应从 Stream 返回: %v", err)
	}
	chunks := collect(t, ch)

	if len(chunks) != 1 {
		t.Fatalf("收到 %d 个分片, 期望 1: %+v", len(chunks), chunks)
	}
	if chunks[0].Code != "HTTP_500" {
		t.Fatalf("Code = %q, 期望 HTTP_500", chunks[0].Code)
	}
	if !strings.Contains(chunks[0].Message, "boom") {
		t.Fatalf("Message = %q, 应当带上响应体", chunks[0].Message)
	}
	if chunks[0].Done {
		t.Fatalf("错误分片不应被标记 Done: %+v", chunks[0])
	}
}

// TestStreamHTTPErrorEmptyBody checks that a non-2xx response with an empty
// body still produces a readable message.
func TestStreamHTTPErrorEmptyBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := clientFor(srv).Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("HTTP 错误不应从 Stream 返回: %v", err)
	}
	chunks := collect(t, ch)
	if len(chunks) != 1 || chunks[0].Code != "HTTP_502" {
		t.Fatalf("chunks = %+v, 期望一个 HTTP_502 分片", chunks)
	}
	if chunks[0].Message == "" {
		t.Fatal("空响应体也应当给出可读的错误信息")
	}
}

// TestStreamUpstreamErrorMessage checks the flattening of an in-stream error
// object with type and code.
func TestStreamUpstreamErrorMessage(t *testing.T) {
	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeFrame(t, w, `{"error":{"message":"rate limited","type":"rate_limit","code":"429"}}`)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := clientFor(srv).Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	chunks := collect(t, ch)
	if len(chunks) == 0 {
		t.Fatal("no chunks")
	}
	last := chunks[len(chunks)-1]
	if last.Code != CodeUpstreamError {
		t.Fatalf("Code = %q, want %q", last.Code, CodeUpstreamError)
	}
	for _, want := range []string{"rate limited", "rate_limit", "429"} {
		if !strings.Contains(last.Message, want) {
			t.Errorf("Message %q missing %q", last.Message, want)
		}
	}
}

// TestStreamSkipsEmptyDataAndComments checks SSE lines that carry no usable
// payload (comments, event names, bare "data:").
func TestStreamSkipsEmptyDataAndComments(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, ": keep-alive comment\n\n")
		_, _ = io.WriteString(w, "event: message\n")
		_, _ = io.WriteString(w, "data:\n\n")
		_, _ = io.WriteString(w, "data: "+contentFrame("ok")+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ch, err := clientFor(srv).Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	var text string
	sawDone := false
	for _, c := range collect(t, ch) {
		if c.Code != "" {
			t.Fatalf("收到错误: %+v", c)
		}
		text += c.Text
		if c.Done {
			sawDone = true
		}
	}
	if text != "ok" || !sawDone {
		t.Fatalf("text=%q done=%v, want text=ok done=true", text, sawDone)
	}
}

// TestStreamTruncated checks that a connection that dies mid-stream is reported
// as an error, not as a silently finished reply.
func TestStreamTruncated(t *testing.T) {
	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeFrame(t, w, contentFrame("half an ans"))
		writeFrame(t, w, contentFrame("wer"))
		// Return without [DONE]: the body ends here.
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := clientFor(srv).Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}
	chunks := collect(t, ch)

	last := chunks[len(chunks)-1]
	if last.Done {
		t.Fatalf("中途断开被当成正常结束: %+v", chunks)
	}
	if last.Code == "" {
		t.Fatalf("中途断开没有错误码: %+v", chunks)
	}
	if last.Code != CodeStreamTruncated {
		t.Fatalf("Code = %q, 期望 %q", last.Code, CodeStreamTruncated)
	}
	if len(chunks) != 3 {
		t.Fatalf("收到 %d 个分片, 期望 2 个内容 + 1 个错误: %+v", len(chunks), chunks)
	}
}

// TestStreamBadJSON checks that a malformed data line is an error chunk.
func TestStreamBadJSON(t *testing.T) {
	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeFrame(t, w, contentFrame("ok"))
		writeFrame(t, w, "{not json")
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := clientFor(srv).Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}
	chunks := collect(t, ch)

	last := chunks[len(chunks)-1]
	if last.Code != CodeStreamBroken {
		t.Fatalf("Code = %q, 期望 %q", last.Code, CodeStreamBroken)
	}
}

// TestStreamCancel checks that cancelling the context closes the channel
// promptly and leaves no goroutine behind.
func TestStreamCancel(t *testing.T) {
	// The handler blocks until the client walks away, which is what a real
	// gateway does while it waits for the next token.
	served := make(chan struct{})
	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeFrame(t, w, contentFrame("first"))
		close(served)
		<-r.Context().Done()
	})

	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())

	ch, err := clientFor(srv).Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}
	select {
	case chunk := <-ch:
		if chunk.Text != "first" {
			t.Fatalf("首片 = %+v", chunk)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("没有收到首片")
	}
	<-served
	cancel()

	// The channel must close without the caller draining it.
	deadline := time.After(3 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				goto closed
			}
		case <-deadline:
			t.Fatal("取消后 channel 未关闭")
		}
	}

closed:
	// Goroutine count settles once the body is closed; poll briefly so a
	// scheduling delay does not read as a leak.
	var now int
	for i := 0; i < 50; i++ {
		now = runtime.NumGoroutine()
		if now <= before {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("goroutine 数 %d -> %d, 疑似泄漏", before, now)
}

// TestStreamTimeout checks that a stalled body hits the request deadline.
func TestStreamTimeout(t *testing.T) {
	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeFrame(t, w, contentFrame("first"))
		<-r.Context().Done()
	})

	client := NewOpenAI(Config{BaseURL: srv.URL, Model: "test-model", Timeout: 200 * time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := client.Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}
	start := time.Now()
	chunks := collect(t, ch)
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("超时没有生效, 等了 %v", elapsed)
	}
	last := chunks[len(chunks)-1]
	if last.Code != CodeTimeout {
		t.Fatalf("Code = %q, 期望 %q: %+v", last.Code, CodeTimeout, chunks)
	}
}

// TestStreamIdleTimeoutResetsOnData checks that data arriving keeps a long
// stream alive past the configured timeout, as long as no gap exceeds it.
func TestStreamIdleTimeoutResetsOnData(t *testing.T) {
	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 6; i++ {
			writeFrame(t, w, contentFrame("x"))
			time.Sleep(80 * time.Millisecond)
		}
		writeFrame(t, w, "[DONE]")
	})

	// Timeout (150ms) is shorter than the total run (~480ms) but longer than
	// each gap (80ms). A wall-clock deadline would fail; an idle timeout works.
	client := NewOpenAI(Config{BaseURL: srv.URL, Model: "test-model", Timeout: 150 * time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := client.Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	chunks := collect(t, ch)
	var text string
	sawDone := false
	for _, c := range chunks {
		if c.Code != "" {
			t.Fatalf("收到错误: %+v", c)
		}
		if c.Done {
			sawDone = true
		}
		text += c.Text
	}
	if text != "xxxxxx" || !sawDone {
		t.Fatalf("text=%q done=%v, 期望 6 个 x 并正常结束", text, sawDone)
	}
}

// TestRequestShape checks the wire format: path, auth header, and body fields.
func TestRequestShape(t *testing.T) {
	type captured struct {
		path string
		auth string
		body chatPayload
		raw  map[string]any
	}
	got := make(chan captured, 1)

	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw := map[string]any{}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &raw)
		var body chatPayload
		_ = json.Unmarshal(b, &body)
		got <- captured{path: r.URL.Path, auth: r.Header.Get("Authorization"), body: body, raw: raw}
		writeFrame(t, w, "[DONE]")
	})

	temp := 0.0
	// Trailing slash must not double up into "//chat/completions".
	client := NewOpenAI(Config{BaseURL: srv.URL + "/v1/", Model: "default-model", APIKey: "sk-test"})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := client.Stream(ctx, Request{
		Messages:    []Message{{Role: "system", Content: "be brief"}, {Role: "user", Content: "hi"}},
		Temperature: &temp,
	})
	if err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}
	collect(t, ch)

	req := <-got
	if req.path != "/v1/chat/completions" {
		t.Fatalf("path = %q", req.path)
	}
	if req.auth != "Bearer sk-test" {
		t.Fatalf("Authorization = %q", req.auth)
	}
	if !req.body.Stream {
		t.Fatalf("请求没有要求流式: %+v", req.body)
	}
	opts, ok := req.raw["stream_options"].(map[string]any)
	if !ok || opts["include_usage"] != true {
		t.Fatalf("stream_options = %+v", req.raw["stream_options"])
	}
	if req.body.Model != "default-model" {
		t.Fatalf("model = %q, 期望客户端默认值", req.body.Model)
	}
	if v, ok := req.raw["temperature"]; !ok || v != 0.0 {
		t.Fatalf("temperature = %v, 期望 0 被显式发送", v)
	}
	if len(req.body.Messages) != 2 || req.body.Messages[0].Role != "system" {
		t.Fatalf("messages = %+v", req.body.Messages)
	}
}

// TestNoAuthHeaderWithoutKey keeps the local gateway call free of a header the
// user never configured.
func TestNoAuthHeaderWithoutKey(t *testing.T) {
	auth := make(chan string, 1)
	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		auth <- r.Header.Get("Authorization")
		writeFrame(t, w, "[DONE]")
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := clientFor(srv).Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}
	collect(t, ch)
	if got := <-auth; got != "" {
		t.Fatalf("Authorization = %q, 期望为空", got)
	}
}

// TestStreamArgumentErrors checks that a request that cannot start is a
// returned error, not a chunk.
func TestStreamArgumentErrors(t *testing.T) {
	client := NewOpenAI(Config{BaseURL: "http://127.0.0.1:1", Model: "m"})
	ctx := context.Background()

	if _, err := client.Stream(ctx, Request{}); err == nil {
		t.Fatal("空消息列表应当报错")
	}
	noURL := NewOpenAI(Config{Model: "m"})
	if _, err := noURL.Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}}); err == nil {
		t.Fatal("缺 base URL 应当报错")
	}
	// Nothing listens on port 1: the connection failure belongs to Stream.
	if _, err := client.Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}}); err == nil {
		t.Fatal("连不上应当报错")
	}
}

// TestFromEnv checks defaults and the one value that can be malformed.
func TestFromEnv(t *testing.T) {
	for _, key := range []string{EnvBaseURL, EnvModel, EnvAPIKey, EnvTimeout} {
		t.Setenv(key, "")
	}
	cfg, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if cfg.BaseURL != DefaultBaseURL || cfg.Model != DefaultModel {
		t.Fatalf("默认值不对: %+v", cfg)
	}
	if cfg.Timeout != DefaultTimeout {
		t.Fatalf("默认超时 = %v", cfg.Timeout)
	}
	if cfg.APIKey != "" {
		t.Fatalf("默认 api key = %q", cfg.APIKey)
	}

	t.Setenv(EnvTimeout, "5s")
	t.Setenv(EnvAPIKey, "sk-local")
	cfg, err = FromEnv()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if cfg.Timeout != 5*time.Second || cfg.APIKey != "sk-local" {
		t.Fatalf("覆盖值没生效: %+v", cfg)
	}

	t.Setenv(EnvTimeout, "two minutes")
	if _, err = FromEnv(); err == nil {
		t.Fatal("非法超时应当报错")
	}
}

// TestStreamToolCallsReassembledFromFragments is the contract the core depends
// on: one call split across five frames (id in the first, name over the first
// two, arguments piecewise) becomes exactly one ToolCall whose Arguments is the
// complete JSON document, delivered in a single chunk before Done.
func TestStreamToolCallsReassembledFromFragments(t *testing.T) {
	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeFrame(t, w, toolCallFrame(0, "call_abc", "get_", ""))
		writeFrame(t, w, toolCallFrame(0, "", "time", ""))
		writeFrame(t, w, toolCallFrame(0, "", "", `{"tz":"`))
		writeFrame(t, w, toolCallFrame(0, "", "", `Asia/`))
		writeFrame(t, w, toolCallFrame(0, "", "", `Shanghai"}`))
		writeFrame(t, w, `{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)
		writeFrame(t, w, "[DONE]")
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := clientFor(srv).Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "几点"}}})
	if err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}
	chunks := collect(t, ch)

	var carrying []Chunk
	for _, chunk := range chunks {
		if chunk.Code != "" {
			t.Fatalf("意外的错误分片: %+v", chunk)
		}
		if len(chunk.ToolCalls) > 0 {
			carrying = append(carrying, chunk)
		}
	}
	if len(carrying) != 1 {
		t.Fatalf("携带 tool_calls 的分片有 %d 个, 期望 1 个（累积完一起交付）: %+v", len(carrying), chunks)
	}
	call := carrying[0].ToolCalls[0]
	if len(carrying[0].ToolCalls) != 1 {
		t.Fatalf("tool_calls = %+v", carrying[0].ToolCalls)
	}
	if call.ID != "call_abc" || call.Name != "get_time" {
		t.Fatalf("call = %+v", call)
	}
	const wantArgs = `{"tz":"Asia/Shanghai"}`
	if call.Arguments != wantArgs {
		t.Fatalf("Arguments = %q, 期望 %q", call.Arguments, wantArgs)
	}
	// Only the joined string is parsed, and it must parse as one document.
	var parsed map[string]string
	if err := json.Unmarshal([]byte(call.Arguments), &parsed); err != nil {
		t.Fatalf("拼接结果不是合法 JSON: %v (%q)", err, call.Arguments)
	}
	if parsed["tz"] != "Asia/Shanghai" {
		t.Fatalf("解析结果 = %+v", parsed)
	}
	last := chunks[len(chunks)-1]
	if !last.Done {
		t.Fatalf("最后一个分片不是 Done: %+v", last)
	}
	if chunks[len(chunks)-2].Done {
		t.Fatal("tool_calls 应在 Done 之前交付")
	}
}

// TestStreamParallelToolCallsInterleaved: two calls whose fragments interleave
// must be kept apart by index, not by arrival order.
func TestStreamParallelToolCallsInterleaved(t *testing.T) {
	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeFrame(t, w, toolCallFrame(0, "call_0", "get_time", ""))
		writeFrame(t, w, toolCallFrame(1, "call_1", "get_weather", ""))
		writeFrame(t, w, toolCallFrame(0, "", "", `{"tz":"UTC"}`))
		writeFrame(t, w, toolCallFrame(1, "", "", `{"city":"Shang`))
		writeFrame(t, w, toolCallFrame(0, "", "", ""))
		writeFrame(t, w, toolCallFrame(1, "", "", `hai"}`))
		writeFrame(t, w, "[DONE]")
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := clientFor(srv).Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}
	chunks := collect(t, ch)

	var calls []ToolCall
	for _, chunk := range chunks {
		if chunk.Code != "" {
			t.Fatalf("意外的错误分片: %+v", chunk)
		}
		calls = append(calls, chunk.ToolCalls...)
	}
	if len(calls) != 2 {
		t.Fatalf("得到 %d 个调用, 期望 2: %+v", len(calls), calls)
	}
	want := []ToolCall{
		{ID: "call_0", Name: "get_time", Arguments: `{"tz":"UTC"}`},
		{ID: "call_1", Name: "get_weather", Arguments: `{"city":"Shanghai"}`},
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("call %d = %+v, 期望 %+v", i, calls[i], want[i])
		}
		if !json.Valid([]byte(calls[i].Arguments)) {
			t.Fatalf("call %d 参数不是合法 JSON: %q", i, calls[i].Arguments)
		}
	}
}

// TestStreamToolCallKeepsEmptyText: a round that only calls tools has no
// content at all, and must still end with a Done chunk.
func TestStreamToolCallKeepsEmptyText(t *testing.T) {
	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeFrame(t, w, toolCallFrame(0, "call_x", "get_time", `{}`))
		writeFrame(t, w, "[DONE]")
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := clientFor(srv).Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}
	chunks := collect(t, ch)
	if len(chunks) != 2 || len(chunks[0].ToolCalls) != 1 || !chunks[1].Done {
		t.Fatalf("chunks = %+v", chunks)
	}
}

// TestRequestCarriesToolsAndToolMessages pins the wire shape of both halves of
// tool calling: the advertised functions and the replayed assistant/tool pair.
func TestRequestCarriesToolsAndToolMessages(t *testing.T) {
	got := make(chan map[string]any, 1)
	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		body := map[string]any{}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		got <- body
		writeFrame(t, w, "[DONE]")
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := clientFor(srv).Stream(ctx, Request{
		Messages: []Message{
			{Role: "user", Content: "现在几点"},
			{Role: "assistant", ToolCalls: []ToolCall{{ID: "call_1", Name: "get_time", Arguments: `{"tz":"UTC"}`}}},
			{Role: "tool", Content: "12:00", ToolCallID: "call_1"},
		},
		Tools: []Tool{{
			Name:        "get_time",
			Description: "读取当前时间",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"tz":{"type":"string"}}}`),
		}},
	})
	if err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}
	collect(t, ch)

	body := <-got
	if body["tool_choice"] != "auto" {
		t.Fatalf("tool_choice = %v, 期望默认 auto", body["tool_choice"])
	}
	tools, ok := body["tools"].([]any)
	if !ok || len(tools) != 1 {
		t.Fatalf("tools = %+v", body["tools"])
	}
	tool := tools[0].(map[string]any)
	fn := tool["function"].(map[string]any)
	if tool["type"] != "function" || fn["name"] != "get_time" || fn["description"] != "读取当前时间" {
		t.Fatalf("tool = %+v", tool)
	}
	if params, ok := fn["parameters"].(map[string]any); !ok || params["type"] != "object" {
		t.Fatalf("parameters = %+v", fn["parameters"])
	}

	msgs := body["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("messages = %+v", msgs)
	}
	assistant := msgs[1].(map[string]any)
	calls, ok := assistant["tool_calls"].([]any)
	if !ok || len(calls) != 1 {
		t.Fatalf("assistant tool_calls = %+v", assistant["tool_calls"])
	}
	call := calls[0].(map[string]any)
	callFn := call["function"].(map[string]any)
	if call["id"] != "call_1" || call["type"] != "function" || callFn["name"] != "get_time" || callFn["arguments"] != `{"tz":"UTC"}` {
		t.Fatalf("tool_call = %+v", call)
	}
	toolMsg := msgs[2].(map[string]any)
	if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != "call_1" || toolMsg["content"] != "12:00" {
		t.Fatalf("tool message = %+v", toolMsg)
	}
}

// TestRequestWithoutToolsOmitsFields keeps plain conversations on the v1 wire
// shape: no tools, no tool_choice.
func TestRequestWithoutToolsOmitsFields(t *testing.T) {
	got := make(chan map[string]any, 1)
	srv := newSSEServer(t, func(w http.ResponseWriter, r *http.Request) {
		body := map[string]any{}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		got <- body
		writeFrame(t, w, "[DONE]")
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ch, err := clientFor(srv).Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream 返回错误: %v", err)
	}
	collect(t, ch)

	body := <-got
	if _, ok := body["tools"]; ok {
		t.Fatalf("没有工具时不应发送 tools: %+v", body)
	}
	if _, ok := body["tool_choice"]; ok {
		t.Fatalf("没有工具时不应发送 tool_choice: %+v", body)
	}
}
