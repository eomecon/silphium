package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/service"
)

func newTestConfig(upstream string) *service.GatewayConfig {
	cfg := &service.GatewayConfig{
		Port:         0, // pick random
		Host:         "127.0.0.1",
		Compress:     true,
		CompressMin:  100,
		CompressKeep: 4,
		LogFile:      "/tmp/test-gateway.log",
	}
	if u := strings.TrimSpace(upstream); u != "" {
		cfg.Providers = []service.ProviderConfig{{
			Name:    "test",
			BaseURL: u,
			APIType: "openai",
		}}
	}
	return cfg
}

func TestHealthEndpoint(t *testing.T) {
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	mux := http.NewServeMux()
	mux.HandleFunc("/health", srv.handleHealth)

	req := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}

	var health map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if health["status"] != "ok" {
		t.Errorf("status = %v, want ok", health["status"])
	}
	if _, ok := health["uptime"]; !ok {
		t.Error("health missing uptime")
	}
	if _, ok := health["requests"]; !ok {
		t.Error("health missing requests")
	}
	if _, ok := health["compressed"]; !ok {
		t.Error("health missing compressed")
	}
}

func TestHealthCountsRequests(t *testing.T) {
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	// Simulate request counting
	srv.mu.Lock()
	srv.requests = 5
	srv.compressed = 2
	srv.mu.Unlock()

	w := httptest.NewRecorder()
	srv.handleHealth(w, httptest.NewRequest("GET", "/health", nil))

	var health map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode health response: %v", err)
	}
	if health["requests"] != float64(5) {
		t.Errorf("requests = %v, want 5", health["requests"])
	}
	if health["compressed"] != float64(2) {
		t.Errorf("compressed = %v, want 2", health["compressed"])
	}
}

func TestHandleChatCompletionsInvalidJSON(t *testing.T) {
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader("not json"))
	w := httptest.NewRecorder()
	srv.handleChatCompletions(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
}

func TestUpstreamURLNoDoubleV1(t *testing.T) {
	// Verify TrimSuffix logic: upstream ending in /v1 should not produce /v1/v1
	cases := []struct {
		upstream string
		want     string
	}{
		{"http://127.0.0.1:11434/v1", "http://127.0.0.1:11434/v1/chat/completions"},
		{"http://127.0.0.1:11434", "http://127.0.0.1:11434/v1/chat/completions"},
	}
	for _, tc := range cases {
		got := strings.TrimSuffix(tc.upstream, "/v1") + "/v1/chat/completions"
		if got != tc.want {
			t.Errorf("upstream %q: got %q, want %q", tc.upstream, got, tc.want)
		}
	}
}

func TestHandleChatCompletionsForwardsToUpstream(t *testing.T) {
	// Set up fake upstream that records the received request
	var receivedPath string
	var receivedBody []byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.Path
		receivedBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","choices":[]}`))
	}))
	defer upstream.Close()

	// Upstream config includes /v1, mirroring the default
	cfg := newTestConfig(upstream.URL + "/v1")
	srv := NewServer(cfg)

	reqBody := `{"model":"test","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(reqBody))
	w := httptest.NewRecorder()
	srv.handleChatCompletions(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	// Path must be /v1/chat/completions, NOT /v1/v1/chat/completions
	if receivedPath != "/v1/chat/completions" {
		t.Errorf("upstream path = %q, want /v1/chat/completions", receivedPath)
	}
	if !strings.Contains(string(receivedBody), `"model":"test"`) {
		t.Errorf("upstream body missing model: %s", receivedBody)
	}
	// Response header should propagate
	if w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("response Content-Type = %q, want application/json", w.Header().Get("Content-Type"))
	}
}

func TestHandleChatCompletionsCompressesToolOutput(t *testing.T) {
	// Upstream echoes back what it received so we can inspect compression
	var receivedBody []byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	srv := NewServer(newTestConfig(upstream.URL))

	// Build a request with an old, large tool message (beyond keepRecent=4)
	largeTool := "2024-01-15 10:30:45 ERROR something failed\n" + strings.Repeat("2024-01-15 10:30:46 INFO line\n", 200)
	messages := []interface{}{
		map[string]interface{}{"role": "tool", "content": largeTool},
		// 4 recent tool messages that should be preserved
		map[string]interface{}{"role": "tool", "content": "recent1"},
		map[string]interface{}{"role": "tool", "content": "recent2"},
		map[string]interface{}{"role": "tool", "content": "recent3"},
		map[string]interface{}{"role": "tool", "content": "recent4"},
	}
	payload, _ := json.Marshal(map[string]interface{}{"model": "test", "messages": messages})

	req := httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewReader(payload))
	w := httptest.NewRecorder()
	srv.handleChatCompletions(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if len(receivedBody) >= len(payload) {
		t.Errorf("upstream body not compressed: %d vs original %d", len(receivedBody), len(payload))
	}
}

func TestHandleAnthropicMessagesCompressesToolResults(t *testing.T) {
	var receivedPath string
	var receivedBody []byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.Path
		receivedBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	cfg := newTestConfig(upstream.URL)
	cfg.Providers[0].APIType = "anthropic"
	srv := NewServer(cfg)

	// Anthropic Messages format: an assistant tool_use followed by a user
	// tool_result with a large log output.
	largeTool := "2024-01-15 10:30:45 ERROR something failed\n" + strings.Repeat("2024-01-15 10:30:46 INFO line\n", 200)
	messages := []interface{}{
		map[string]interface{}{"role": "user", "content": "run the build"},
		map[string]interface{}{
			"role": "assistant",
			"content": []interface{}{
				map[string]interface{}{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": map[string]interface{}{"command": "make"}},
			},
		},
		map[string]interface{}{
			"role": "user",
			"content": []interface{}{
				map[string]interface{}{"type": "tool_result", "tool_use_id": "toolu_1", "content": largeTool},
			},
		},
		// 4 recent tool results (keepRecent=4) that should be preserved.
		map[string]interface{}{
			"role": "user",
			"content": []interface{}{
				map[string]interface{}{"type": "tool_result", "tool_use_id": "toolu_2", "content": "recent1"},
			},
		},
		map[string]interface{}{
			"role": "user",
			"content": []interface{}{
				map[string]interface{}{"type": "tool_result", "tool_use_id": "toolu_3", "content": "recent2"},
			},
		},
		map[string]interface{}{
			"role": "user",
			"content": []interface{}{
				map[string]interface{}{"type": "tool_result", "tool_use_id": "toolu_4", "content": "recent3"},
			},
		},
		map[string]interface{}{
			"role": "user",
			"content": []interface{}{
				map[string]interface{}{"type": "tool_result", "tool_use_id": "toolu_5", "content": "recent4"},
			},
		},
	}
	payload, _ := json.Marshal(map[string]interface{}{"model": "claude-test", "messages": messages})

	req := httptest.NewRequest("POST", "/v1/messages", bytes.NewReader(payload))
	w := httptest.NewRecorder()
	srv.handleAnthropicMessages(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if receivedPath != "/v1/messages" {
		t.Errorf("upstream path = %q, want /v1/messages", receivedPath)
	}
	if len(receivedBody) >= len(payload) {
		t.Errorf("upstream body not compressed: %d vs original %d", len(receivedBody), len(payload))
	}
}

func TestHandleAnthropicMessagesProxiesUntouchedWhenSmall(t *testing.T) {
	var receivedBody []byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	cfg := newTestConfig(upstream.URL)
	cfg.Providers[0].APIType = "anthropic"
	srv := NewServer(cfg)
	payload, _ := json.Marshal(map[string]interface{}{
		"model": "claude-test",
		"messages": []interface{}{
			map[string]interface{}{"role": "user", "content": "hi"},
		},
	})

	req := httptest.NewRequest("POST", "/v1/messages", bytes.NewReader(payload))
	w := httptest.NewRecorder()
	srv.handleAnthropicMessages(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if !strings.Contains(string(receivedBody), `"model":"claude-test"`) {
		t.Errorf("upstream body missing model: %s", receivedBody)
	}
}

func TestHandleChatCompletionsSSEStreaming(t *testing.T) {
	// Upstream returns SSE stream
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		for i := 0; i < 3; i++ {
			_, _ = w.Write([]byte("data: {\"chunk\":" + string(rune('0'+i)) + "}\n\n"))
			flusher.Flush()
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer upstream.Close()

	srv := NewServer(newTestConfig(upstream.URL))
	reqBody := `{"model":"test","messages":[{"role":"user","content":"hi"}],"stream":true}`
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(reqBody))
	w := httptest.NewRecorder()
	srv.handleChatCompletions(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "data: [DONE]") {
		t.Errorf("SSE response missing [DONE]: %s", body)
	}
	if !strings.Contains(body, "chunk") {
		t.Errorf("SSE response missing chunks: %s", body)
	}
}

func TestClientReuse(t *testing.T) {
	// Verify the Server holds a shared client (same pointer across requests)
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	if srv.client == nil {
		t.Fatal("server client is nil")
	}
	client1 := srv.client
	// A second call to the handler should use the same client
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	cfg := newTestConfig(upstream.URL)
	srv2 := NewServer(cfg)
	_ = srv2

	// Confirm transport pooling config
	tr, ok := client1.Transport.(*http.Transport)
	if !ok {
		t.Fatal("transport is not *http.Transport")
	}
	if tr.MaxIdleConns != 100 {
		t.Errorf("MaxIdleConns = %d, want 100", tr.MaxIdleConns)
	}
	if tr.MaxIdleConnsPerHost != 20 {
		t.Errorf("MaxIdleConnsPerHost = %d, want 20", tr.MaxIdleConnsPerHost)
	}
}

func TestUpstreamClientHasNoOverallTimeout(t *testing.T) {
	// Regression: http.Client.Timeout covers reading the response body too, so
	// it killed SSE streams after 30s with
	// "context deadline exceeded (Client.Timeout or context cancellation while reading body)".
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	if srv.client.Timeout != 0 {
		t.Fatalf("client.Timeout = %v, want 0 so streaming bodies are not cut off", srv.client.Timeout)
	}
	tr, ok := srv.client.Transport.(*http.Transport)
	if !ok {
		t.Fatal("transport is not *http.Transport")
	}
	if tr.ResponseHeaderTimeout <= 0 {
		t.Errorf("ResponseHeaderTimeout = %v, want > 0", tr.ResponseHeaderTimeout)
	}
}

func TestSSEStreamLongerThanHeaderTimeoutStillFlows(t *testing.T) {
	// Chunks arriving over a span of time must all be forwarded; only the wait
	// for the response headers is bounded, not the body read.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		for i := 0; i < 3; i++ {
			_, _ = w.Write([]byte("data: {\"chunk\":1}\n\n"))
			flusher.Flush()
			time.Sleep(30 * time.Millisecond)
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer upstream.Close()

	srv := NewServer(newTestConfig(upstream.URL))
	reqBody := `{"model":"test","messages":[{"role":"user","content":"hi"}],"stream":true}`
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(reqBody))
	w := httptest.NewRecorder()
	srv.handleChatCompletions(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if got := strings.Count(w.Body.String(), "data: {\"chunk\":1}"); got != 3 {
		t.Errorf("forwarded chunks = %d, want 3 (body: %q)", got, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "data: [DONE]") {
		t.Errorf("SSE response missing [DONE]: %q", w.Body.String())
	}
}

func TestUpstreamTarget(t *testing.T) {
	cases := []struct {
		upstream string
		want     string
	}{
		{"http://127.0.0.1:11434/v1", "http://127.0.0.1:11434/v1/chat/completions"},
		{"http://127.0.0.1:11434/v1/", "http://127.0.0.1:11434/v1/chat/completions"},
		{"http://127.0.0.1:11434/", "http://127.0.0.1:11434/v1/chat/completions"},
		{"http://127.0.0.1:11434", "http://127.0.0.1:11434/v1/chat/completions"},
	}
	for _, tc := range cases {
		if got := upstreamTarget(tc.upstream, "/v1/chat/completions"); got != tc.want {
			t.Errorf("upstream %q: got %q, want %q", tc.upstream, got, tc.want)
		}
	}
}

func TestUnknownPathReturns404(t *testing.T) {
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))

	w := httptest.NewRecorder()
	srv.handleRoot(w, httptest.NewRequest("POST", "/v1/embeddings", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("unmatched path status = %d, want 404", w.Code)
	}

	w = httptest.NewRecorder()
	srv.handleRoot(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/ui/" {
		t.Errorf("root = %d %q, want 302 /ui/", w.Code, w.Header().Get("Location"))
	}
}

func TestProxyDropsHopByHopHeaders(t *testing.T) {
	var gotHeader http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Connection", "X-Resp-Hop")
		w.Header().Set("X-Resp-Hop", "secret")
		w.Header().Set("Proxy-Authenticate", "Basic")
		w.Header().Set("X-End-To-End", "kept")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	srv := NewServer(newTestConfig(upstream.URL))
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"t","messages":[]}`))
	req.Header.Set("Connection", "X-Req-Hop")
	req.Header.Set("X-Req-Hop", "secret")
	req.Header.Set("Proxy-Authorization", "Basic abc")
	req.Header.Set("X-End-To-End", "kept")

	w := httptest.NewRecorder()
	srv.handleChatCompletions(w, req)

	if gotHeader.Get("X-Req-Hop") != "" {
		t.Errorf("request hop-by-hop header leaked upstream: %q", gotHeader.Get("X-Req-Hop"))
	}
	if gotHeader.Get("Proxy-Authorization") != "" {
		t.Errorf("Proxy-Authorization leaked upstream")
	}
	if gotHeader.Get("X-End-To-End") != "kept" {
		t.Errorf("end-to-end request header lost: %q", gotHeader.Get("X-End-To-End"))
	}
	if w.Header().Get("X-Resp-Hop") != "" || w.Header().Get("Proxy-Authenticate") != "" {
		t.Errorf("response hop-by-hop header leaked downstream: %v", w.Header())
	}
	if w.Header().Get("X-End-To-End") != "kept" {
		t.Errorf("end-to-end response header lost: %q", w.Header().Get("X-End-To-End"))
	}
}

func TestSSEDownstreamCancelCancelsUpstream(t *testing.T) {
	upstreamDone := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(upstreamDone)
	}))
	defer upstream.Close()

	srv := NewServer(newTestConfig(upstream.URL))
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"t","stream":true}`)).WithContext(ctx)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		srv.handleChatCompletions(w, req)
		close(done)
	}()

	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case <-upstreamDone:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream request was not cancelled when downstream disconnected")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("proxy handler did not return after cancellation")
	}
}

func TestReloadAppliesUpstreamAndCompression(t *testing.T) {
	var hitsA, hitsB int
	okUpstream := func(counter *int) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			*counter++
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
	}
	upstreamA := okUpstream(&hitsA)
	defer upstreamA.Close()
	upstreamB := okUpstream(&hitsB)
	defer upstreamB.Close()

	srv := NewServer(newTestConfig(upstreamA.URL))
	reqBody := `{"model":"test","messages":[{"role":"user","content":"hi"}]}`

	w := httptest.NewRecorder()
	srv.handleChatCompletions(w, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(reqBody)))
	if w.Code != http.StatusOK || hitsA != 1 || hitsB != 0 {
		t.Fatalf("before reload: status=%d hitsA=%d hitsB=%d", w.Code, hitsA, hitsB)
	}

	cfg := newTestConfig(upstreamB.URL)
	cfg.Compress = false
	if err := srv.Reload(cfg); err != nil {
		t.Fatalf("Reload: %v", err)
	}

	w = httptest.NewRecorder()
	srv.handleChatCompletions(w, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(reqBody)))
	if w.Code != http.StatusOK || hitsA != 1 || hitsB != 1 {
		t.Fatalf("after reload: status=%d hitsA=%d hitsB=%d", w.Code, hitsA, hitsB)
	}
}

func TestReloadListenerChangeNeedsRestart(t *testing.T) {
	var hitsNew int
	newUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsNew++
		w.WriteHeader(http.StatusOK)
	}))
	defer newUpstream.Close()

	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	cfg := newTestConfig(newUpstream.URL)
	cfg.Port = 29991
	err := srv.Reload(cfg)
	if err == nil || !strings.Contains(err.Error(), "restart") {
		t.Fatalf("Reload error = %v, want restart notice", err)
	}
	// Reloadable settings must still have been applied despite the listener warning.
	w := httptest.NewRecorder()
	srv.handleChatCompletions(w, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"t","messages":[]}`)))
	if w.Code != http.StatusOK || hitsNew != 1 {
		t.Errorf("reloadable settings not applied: status=%d hits=%d", w.Code, hitsNew)
	}
}

func TestProxyRequestBodyLimit(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("oversized body reached upstream")
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	srv := NewServer(newTestConfig(upstream.URL))
	srv.maxBodyBytes = 16
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"test","messages":[{"role":"user","content":"this is definitely longer than sixteen bytes"}]}`))
	w := httptest.NewRecorder()
	srv.handleChatCompletions(w, req)

	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", w.Code)
	}
	snap := srv.metrics.Snapshot()
	if snap.Errors != 1 || snap.UpstreamErrors != 0 {
		t.Errorf("metrics errors=%d upstream_errors=%d, want 1/0", snap.Errors, snap.UpstreamErrors)
	}
}

func TestProxyMetricsCountResponseBytes(t *testing.T) {
	const body = `{"ok":true,"id":"x"}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	}))
	defer upstream.Close()

	srv := NewServer(newTestConfig(upstream.URL))
	w := httptest.NewRecorder()
	srv.handleChatCompletions(w, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"t","messages":[]}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}

	snap := srv.metrics.Snapshot()
	if snap.RespBytes != int64(len(body)) {
		t.Errorf("RespBytes = %d, want %d", snap.RespBytes, len(body))
	}
	if snap.Errors != 0 {
		t.Errorf("Errors = %d, want 0", snap.Errors)
	}
	if len(snap.Recent) != 1 || snap.Recent[0].RespBytes != int64(len(body)) {
		t.Errorf("recent = %+v", snap.Recent)
	}
}

func TestHandleResponsesProxiesAndCompresses(t *testing.T) {
	var receivedPath string
	var receivedBody []byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.Path
		receivedBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	srv := NewServer(newTestConfig(upstream.URL))

	largeOutput := "2024-01-15 10:30:45 ERROR boom\n" + strings.Repeat("2024-01-15 10:30:46 INFO line\n", 200)
	input := []interface{}{
		// 1 old function_call_output to compress + 4 recent ones to keep.
		map[string]interface{}{"type": "function_call_output", "call_id": "c0", "output": largeOutput},
	}
	for i := 0; i < 4; i++ {
		input = append(input, map[string]interface{}{"type": "function_call_output", "call_id": "recent", "output": "ok"})
	}
	payload, _ := json.Marshal(map[string]interface{}{"model": "gpt-test", "input": input})

	req := httptest.NewRequest("POST", "/v1/responses", bytes.NewReader(payload))
	w := httptest.NewRecorder()
	srv.handleResponses(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body: %s", w.Code, w.Body.String())
	}
	if receivedPath != "/v1/chat/completions" {
		t.Errorf("upstream path = %q, want /v1/chat/completions", receivedPath)
	}
	if len(receivedBody) >= len(payload) {
		t.Errorf("upstream body not compressed: %d vs original %d", len(receivedBody), len(payload))
	}
}

func TestReloadRejectsInvalidConfig(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	srv := NewServer(newTestConfig(upstream.URL))
	if err := srv.Reload(nil); err == nil {
		t.Error("Reload(nil) should return an error")
	}
	empty := newTestConfig("   ")
	if err := srv.Reload(empty); err == nil {
		t.Error("Reload with no providers should return an error")
	}
	// A rejected reload must leave the previous config in place.
	w := httptest.NewRecorder()
	srv.handleChatCompletions(w, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"t","messages":[]}`)))
	if w.Code != http.StatusOK {
		t.Errorf("status after rejected reload = %d, want 200", w.Code)
	}
}

// plainResponseWriter is a ResponseWriter that is deliberately not an
// http.Flusher, to exercise the streaming-not-supported branch.
type plainResponseWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (p *plainResponseWriter) Header() http.Header {
	if p.header == nil {
		p.header = make(http.Header)
	}
	return p.header
}
func (p *plainResponseWriter) WriteHeader(status int) { p.status = status }
func (p *plainResponseWriter) Write(b []byte) (int, error) {
	if p.status == 0 {
		p.status = http.StatusOK
	}
	return p.body.Write(b)
}

func TestSSEResponseWithoutFlusherFailsCleanly(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {}\n\n"))
	}))
	defer upstream.Close()

	srv := NewServer(newTestConfig(upstream.URL))
	pw := &plainResponseWriter{}
	srv.handleChatCompletions(pw, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"t","stream":true}`)))

	if pw.status != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", pw.status)
	}
	if !strings.Contains(pw.body.String(), "streaming not supported") {
		t.Errorf("body = %q, want streaming error", pw.body.String())
	}
	snap := srv.metrics.Snapshot()
	if snap.Errors != 1 || snap.UpstreamErrors != 0 {
		t.Errorf("errors=%d upstream_errors=%d, want 1/0", snap.Errors, snap.UpstreamErrors)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read boom") }

func TestProxyReadBodyError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("unreadable body reached upstream")
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	srv := NewServer(newTestConfig(upstream.URL))
	req := httptest.NewRequest("POST", "/v1/chat/completions", failingReader{})
	w := httptest.NewRecorder()
	srv.handleChatCompletions(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
	snap := srv.metrics.Snapshot()
	if snap.Errors != 1 || snap.UpstreamErrors != 0 {
		t.Errorf("errors=%d upstream_errors=%d, want 1/0", snap.Errors, snap.UpstreamErrors)
	}
}

func TestStartReturnsListenError(t *testing.T) {
	// Hold the port so ListenAndServe fails with address already in use.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	cfg := newTestConfig("http://127.0.0.1:1")
	cfg.Host = "127.0.0.1"
	cfg.Port = ln.Addr().(*net.TCPAddr).Port
	srv := NewServer(cfg)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Start(ctx); err == nil {
		t.Fatal("Start on an occupied port should return an error")
	}
}

func TestStartShutdown(t *testing.T) {
	cfg := newTestConfig("http://127.0.0.1:1")
	// Pick an ephemeral port
	cfg.Port = 0
	srv := NewServer(cfg)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.Start(ctx)
	}()

	time.Sleep(100 * time.Millisecond)
	cancel() // triggers graceful shutdown

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Start returned error on shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Error("server did not shut down in time")
	}
}

func TestGuardTokenAuth(t *testing.T) {
	headers := make(chan http.Header, 8)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers <- r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	cfg := newTestConfig(upstream.URL)
	cfg.Token = "s3cret-token"
	srv := NewServer(cfg)
	h := srv.guard(srv.routes())

	remotePost := func(setup func(*http.Request)) (int, http.Header) {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/chat/completions",
			strings.NewReader(`{"model":"t","messages":[]}`))
		req.RemoteAddr = "10.0.0.5:4321"
		req.Header.Set("Content-Type", "application/json")
		if setup != nil {
			setup(req)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Header()
	}

	if code, _ := remotePost(nil); code != http.StatusUnauthorized {
		t.Errorf("remote without token: status = %d, want 401", code)
	}
	if code, hdr := remotePost(nil); code == http.StatusUnauthorized && hdr.Get("WWW-Authenticate") != "Bearer" {
		t.Errorf("WWW-Authenticate = %q, want Bearer", hdr.Get("WWW-Authenticate"))
	}
	if code, _ := remotePost(func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer wrong-token")
	}); code != http.StatusUnauthorized {
		t.Errorf("remote wrong token: status = %d, want 401", code)
	}
	if len(headers) != 0 {
		t.Fatalf("unauthenticated request reached upstream (%d hits)", len(headers))
	}

	// Authorization: Bearer with the gateway token is accepted and stripped.
	if code, _ := remotePost(func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer s3cret-token")
	}); code != http.StatusOK {
		t.Fatalf("Bearer token: status = %d, want 200", code)
	}
	if hdr := <-headers; hdr.Get("Authorization") != "" {
		t.Errorf("gateway token leaked upstream in Authorization: %q", hdr.Get("Authorization"))
	}

	// X-Silphium-Token is accepted without touching an upstream provider key.
	if code, _ := remotePost(func(r *http.Request) {
		r.Header.Set("X-Silphium-Token", "s3cret-token")
		r.Header.Set("Authorization", "Bearer upstream-key")
	}); code != http.StatusOK {
		t.Fatalf("X-Silphium-Token: status = %d, want 200", code)
	}
	if hdr := <-headers; hdr.Get("X-Silphium-Token") != "" || hdr.Get("Authorization") != "Bearer upstream-key" {
		t.Errorf("X-Silphium-Token/auth headers not handled correctly: %v", hdr)
	}

	// x-api-key is accepted (Anthropic-style clients) and stripped.
	if code, _ := remotePost(func(r *http.Request) {
		r.Header.Set("x-api-key", "s3cret-token")
	}); code != http.StatusOK {
		t.Fatalf("x-api-key token: status = %d, want 200", code)
	}
	if hdr := <-headers; hdr.Get("x-api-key") != "" {
		t.Errorf("gateway token leaked upstream in x-api-key: %q", hdr.Get("x-api-key"))
	}

	// A present-but-invalid X-Silphium-Token fails even if another header
	// carries the valid token.
	if code, _ := remotePost(func(r *http.Request) {
		r.Header.Set("X-Silphium-Token", "wrong")
		r.Header.Set("Authorization", "Bearer s3cret-token")
	}); code != http.StatusUnauthorized {
		t.Errorf("invalid X-Silphium-Token: status = %d, want 401", code)
	}

	// /health stays open for liveness probes, locally and remotely.
	for _, remote := range []string{"", "10.0.0.5:4321"} {
		req := httptest.NewRequest("GET", "/health", nil)
		if remote != "" {
			req.RemoteAddr = remote
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("/health (remote=%q) status = %d, want 200", remote, w.Code)
		}
	}

	// Local loopback requests are trusted (single-user machine): admin
	// endpoints and API calls work without a token, and a presented gateway
	// token is still stripped before forwarding.
	for _, path := range []string{"/ui/", "/stats"} {
		req := httptest.NewRequest("GET", path, nil)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Host = "127.0.0.1:20188"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("%s loopback status = %d, want 200", path, w.Code)
		}
	}
	for _, tc := range []struct {
		path string
		code int
	}{{"/", http.StatusFound}, {"/ui", http.StatusMovedPermanently}} {
		req := httptest.NewRequest("GET", tc.path, nil)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Host = "localhost:20188"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.code || w.Header().Get("Location") != "/ui/" {
			t.Errorf("%s loopback = %d %q, want %d /ui/", tc.path, w.Code, w.Header().Get("Location"), tc.code)
		}
	}
	rebound := httptest.NewRequest("GET", "/stats", nil)
	rebound.RemoteAddr = "127.0.0.1:12345"
	rebound.Host = "attacker.example:20188"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, rebound)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("rebound Host loopback status = %d, want 401", w.Code)
	}
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"t","messages":[]}`))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:20188"
	req.Header.Set("Authorization", "Bearer s3cret-token")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("loopback API status = %d, want 200", w.Code)
	}
	if hdr := <-headers; hdr.Get("Authorization") != "" {
		t.Errorf("loopback gateway token leaked upstream: %q", hdr.Get("Authorization"))
	}
}

func TestGuardAdminEndpointsTokenGated(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	cfg := newTestConfig(upstream.URL)
	cfg.Token = "s3cret-token"
	srv := NewServer(cfg)
	h := srv.guard(srv.routes())

	for _, path := range []string{"/", "/ui", "/ui/", "/stats"} {
		allowedCode := http.StatusOK
		switch path {
		case "/":
			allowedCode = http.StatusFound
		case "/ui":
			allowedCode = http.StatusMovedPermanently
		}
		for _, remote := range []string{"192.0.2.1:1234", "10.0.0.5:4321"} {
			// Remote admin without a token is rejected.
			req := httptest.NewRequest("GET", path, nil)
			req.RemoteAddr = remote
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized {
				t.Errorf("%s from %s without token: status = %d, want 401", path, remote, w.Code)
			}

			// Remote admin with a valid token is allowed (trusted LAN).
			req = httptest.NewRequest("GET", path, nil)
			req.RemoteAddr = remote
			req.Header.Set("X-Silphium-Token", "s3cret-token")
			w = httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != allowedCode {
				t.Errorf("%s from %s with token: status = %d, want %d", path, remote, w.Code, allowedCode)
			}
		}
	}

	// Remote API calls with a valid token are still allowed.
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"t","messages":[]}`))
	req.RemoteAddr = "10.0.0.5:4321"
	req.Header.Set("X-Silphium-Token", "s3cret-token")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("remote API with token: status = %d, want 200", w.Code)
	}
}

func TestGuardNoTokenBackwardCompatible(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	srv := NewServer(newTestConfig(upstream.URL))
	h := srv.guard(srv.routes())

	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"t","messages":[]}`))
	req.RemoteAddr = "10.0.0.5:4321"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("unauthenticated API with no token configured: status = %d, want 200", w.Code)
	}

	// With no token configured (trusted LAN), dashboard/metrics are reachable
	// from other machines too.
	for _, path := range []string{"/ui/", "/stats"} {
		req = httptest.NewRequest("GET", path, nil)
		req.RemoteAddr = "10.0.0.5:4321"
		w = httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("%s from remote without token: status = %d, want 200", path, w.Code)
		}
	}
}

func TestGuardReloadAppliesToken(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	cfg := newTestConfig(upstream.URL)
	cfg.Token = "first-token"
	srv := NewServer(cfg)
	h := srv.guard(srv.routes())

	call := func(token string) int {
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"t","messages":[]}`))
		req.RemoteAddr = "10.0.0.5:4321"
		if token != "" {
			req.Header.Set("X-Silphium-Token", token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	if code := call("first-token"); code != http.StatusOK {
		t.Fatalf("first token: status = %d, want 200", code)
	}

	next := newTestConfig(upstream.URL)
	next.Token = "second-token"
	if err := srv.Reload(next); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if code := call("first-token"); code != http.StatusUnauthorized {
		t.Errorf("old token after reload: status = %d, want 401", code)
	}
	if code := call("second-token"); code != http.StatusOK {
		t.Errorf("new token after reload: status = %d, want 200", code)
	}
}

func TestAnthropicMessagesBridgesSSEToOpenAIProvider(t *testing.T) {
	var receivedPath string
	var receivedAuth, receivedAnthropicVersion, receivedAPIKey string
	var receivedBody map[string]interface{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.Path
		receivedAuth = r.Header.Get("Authorization")
		receivedAnthropicVersion = r.Header.Get("anthropic-version")
		receivedAPIKey = r.Header.Get("x-api-key")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &receivedBody)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl-1\",\"model\":\"deepseek\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"},\"finish_reason\":null}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl-1\",\"model\":\"deepseek\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl-1\",\"model\":\"deepseek\",\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":2,\"total_tokens\":7}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	cfg := newTestConfig(upstream.URL)
	cfg.DefaultModel = "test/deepseek"
	cfg.Providers[0].APIKey = "provider-secret"
	srv := NewServer(cfg)

	payload, _ := json.Marshal(map[string]interface{}{
		"model":      "silphium",
		"max_tokens": 128,
		"stream":     true,
		"system":     "be brief",
		"messages": []interface{}{
			map[string]interface{}{"role": "user", "content": "hi"},
		},
	})
	req := httptest.NewRequest("POST", "/v1/messages", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("Authorization", "Bearer client-gateway-token")
	w := httptest.NewRecorder()
	srv.handleAnthropicMessages(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	if receivedPath != "/v1/chat/completions" {
		t.Errorf("upstream path = %q, want /v1/chat/completions", receivedPath)
	}
	if receivedAuth != "Bearer provider-secret" {
		t.Errorf("upstream auth = %q, want provider bearer", receivedAuth)
	}
	if receivedAnthropicVersion != "" || receivedAPIKey != "" {
		t.Errorf("anthropic headers leaked to openai provider: version=%q key=%q", receivedAnthropicVersion, receivedAPIKey)
	}
	if receivedBody["model"] != "deepseek" {
		t.Errorf("upstream model = %v, want deepseek", receivedBody["model"])
	}
	if receivedBody["stream"] != true {
		t.Errorf("upstream stream = %v, want true", receivedBody["stream"])
	}
	msgs, _ := receivedBody["messages"].([]interface{})
	if len(msgs) != 2 || msgs[0].(map[string]interface{})["role"] != "system" || msgs[1].(map[string]interface{})["role"] != "user" {
		t.Errorf("upstream messages = %+v", receivedBody["messages"])
	}
	body := w.Body.String()
	if !strings.Contains(body, "event: message_start") || !strings.Contains(body, `"text":"ok"`) {
		t.Errorf("missing anthropic stream events:\n%s", body)
	}
	if !strings.Contains(body, `"stop_reason":"end_turn"`) || !strings.Contains(body, "event: message_stop") {
		t.Errorf("missing anthropic finish events:\n%s", body)
	}
}

func TestAnthropicMessagesBridgesNonStreamAndErrors(t *testing.T) {
	mode := "ok"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if mode == "error" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"unknown model","type":"invalid_request_error","code":"model_not_found"}}`)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":"chatcmpl-2","model":"deepseek","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`)
	}))
	defer upstream.Close()

	cfg := newTestConfig(upstream.URL)
	cfg.Providers[0].APIKey = "provider-secret"
	srv := NewServer(cfg)

	payload, _ := json.Marshal(map[string]interface{}{
		"model":      "deepseek",
		"max_tokens": 64,
		"messages":   []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
	})
	req := httptest.NewRequest("POST", "/v1/messages", bytes.NewReader(payload))
	w := httptest.NewRecorder()
	srv.handleAnthropicMessages(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	var got map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got["type"] != "message" || got["stop_reason"] != "end_turn" {
		t.Fatalf("response = %+v", got)
	}
	blocks, _ := got["content"].([]interface{})
	if len(blocks) != 1 || blocks[0].(map[string]interface{})["text"] != "hello" {
		t.Fatalf("content blocks = %+v", blocks)
	}

	mode = "error"
	req = httptest.NewRequest("POST", "/v1/messages", bytes.NewReader(payload))
	w = httptest.NewRecorder()
	srv.handleAnthropicMessages(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("error status = %d, body: %s", w.Code, w.Body.String())
	}
	got = nil
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode error: %v", err)
	}
	errObj, _ := got["error"].(map[string]interface{})
	if got["type"] != "error" || errObj["message"] != "unknown model" {
		t.Fatalf("error response = %+v", got)
	}
}

func TestChatCompletionsBridgesToAnthropicProvider(t *testing.T) {
	var receivedPath, receivedAPIKey, receivedVersion, receivedAuth string
	var receivedBody map[string]interface{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.Path
		receivedAPIKey = r.Header.Get("x-api-key")
		receivedVersion = r.Header.Get("anthropic-version")
		receivedAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &receivedBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg_1","model":"claude","content":[{"type":"text","text":"hi back"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`)
	}))
	defer upstream.Close()

	cfg := newTestConfig(upstream.URL)
	cfg.Providers[0].APIType = "anthropic"
	cfg.Providers[0].APIKey = "anthropic-secret"
	srv := NewServer(cfg)

	payload, _ := json.Marshal(map[string]interface{}{
		"model": "claude",
		"messages": []interface{}{
			map[string]interface{}{"role": "system", "content": "sys"},
			map[string]interface{}{"role": "user", "content": "hi"},
		},
	})
	req := httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer client-token")
	w := httptest.NewRecorder()
	srv.handleChatCompletions(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	if receivedPath != "/v1/messages" {
		t.Errorf("upstream path = %q, want /v1/messages", receivedPath)
	}
	if receivedAPIKey != "anthropic-secret" || receivedVersion != "2023-06-01" || receivedAuth != "" {
		t.Errorf("auth headers mismatch: key=%q version=%q auth=%q", receivedAPIKey, receivedVersion, receivedAuth)
	}
	if receivedBody["system"] != "sys" {
		t.Errorf("upstream system = %v", receivedBody["system"])
	}
	var got map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got["object"] != "chat.completion" {
		t.Fatalf("response = %+v", got)
	}
	choices, _ := got["choices"].([]interface{})
	msg := choices[0].(map[string]interface{})["message"].(map[string]interface{})
	if msg["content"] != "hi back" {
		t.Fatalf("content = %+v", msg)
	}
}

type noFlushResponseWriter struct {
	header http.Header
	buf    bytes.Buffer
	status int
}

func (w *noFlushResponseWriter) Header() http.Header         { return w.header }
func (w *noFlushResponseWriter) Write(p []byte) (int, error) { return w.buf.Write(p) }
func (w *noFlushResponseWriter) WriteHeader(status int)      { w.status = status }

func TestAnthropicMessagesStreamsJSONFallbackToSSE(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-3","model":"deepseek","choices":[{"index":0,"message":{"role":"assistant","content":"fallback","tool_calls":[{"id":"call_1","type":"function","function":{"name":"ls","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":4,"completion_tokens":2,"total_tokens":6}}`)
	}))
	defer upstream.Close()

	cfg := newTestConfig(upstream.URL)
	cfg.Providers[0].APIKey = "provider-secret"
	srv := NewServer(cfg)

	payload, _ := json.Marshal(map[string]interface{}{
		"model":      "deepseek",
		"max_tokens": 64,
		"stream":     true,
		"messages":   []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
	})
	req := httptest.NewRequest("POST", "/v1/messages", bytes.NewReader(payload))
	w := httptest.NewRecorder()
	srv.handleAnthropicMessages(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{"event: message_start", `"text":"fallback"`, `"name":"ls"`, `"stop_reason":"tool_use"`, "event: message_stop"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in:\n%s", want, body)
		}
	}
}

func TestBridgeStreamWritesErrorEventOnUpstreamStreamError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"error\":{\"message\":\"quota exceeded\",\"type\":\"insufficient_quota\"}}\n\n")
	}))
	defer upstream.Close()

	cfg := newTestConfig(upstream.URL)
	srv := NewServer(cfg)
	payload, _ := json.Marshal(map[string]interface{}{
		"model":      "deepseek",
		"max_tokens": 64,
		"stream":     true,
		"messages":   []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
	})
	req := httptest.NewRequest("POST", "/v1/messages", bytes.NewReader(payload))
	w := httptest.NewRecorder()
	srv.handleAnthropicMessages(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "event: error") || !strings.Contains(body, "upstream stream error") {
		t.Fatalf("missing upstream error event:\n%s", body)
	}
}

func TestBridgeNonStreamReturnsConvertedErrorForInvalidUpstreamJSON(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "not json")
	}))
	defer upstream.Close()

	cfg := newTestConfig(upstream.URL)
	srv := NewServer(cfg)
	payload, _ := json.Marshal(map[string]interface{}{
		"model":      "deepseek",
		"max_tokens": 64,
		"messages":   []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
	})
	req := httptest.NewRequest("POST", "/v1/messages", bytes.NewReader(payload))
	w := httptest.NewRecorder()
	srv.handleAnthropicMessages(w, req)

	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	var got map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if got["type"] != "error" || got["error"].(map[string]interface{})["message"] == "" {
		t.Fatalf("error response = %+v", got)
	}
}

func TestBridgeStreamRequiresFlusher(t *testing.T) {
	srv := NewServer(newTestConfig(""))
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader("data: {\"choices\":[]}\n\n")),
	}
	w := &noFlushResponseWriter{header: make(http.Header)}
	req := httptest.NewRequest("POST", "/v1/messages", strings.NewReader("{}"))
	outcome := srv.writeBridgedResponse(w, req, resp, "anthropic", "openai", true, true, "deepseek")
	if outcome.status != http.StatusInternalServerError || !strings.Contains(outcome.errMsg, "streaming not supported") {
		t.Fatalf("outcome = %+v", outcome)
	}
	if w.status != http.StatusInternalServerError {
		t.Fatalf("writer status = %d", w.status)
	}
}

func TestBridgeHandlesUpstreamBodyReadErrors(t *testing.T) {
	srv := NewServer(newTestConfig(""))
	reviewOutcome := func(name string, status int, clientStream, isSSE bool, upstreamStatus int, wantStatus int, wantBody string) {
		t.Helper()
		resp := &http.Response{
			StatusCode: upstreamStatus,
			Header:     make(http.Header),
			Body:       io.NopCloser(failingReader{}),
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/v1/messages", strings.NewReader("{}"))
		outcome := srv.writeBridgedResponse(w, req, resp, "anthropic", "openai", clientStream, isSSE, "deepseek")
		if outcome.status != wantStatus || w.Code != wantStatus {
			t.Errorf("%s: outcome=%+v writerStatus=%d want=%d", name, outcome, w.Code, wantStatus)
		}
		if !strings.Contains(w.Body.String(), wantBody) {
			t.Errorf("%s: body=%q want substring %q", name, w.Body.String(), wantBody)
		}
	}

	reviewOutcome("non-stream", 0, false, false, http.StatusOK, http.StatusBadGateway, "upstream response read failed")
	reviewOutcome("stream json", 0, true, false, http.StatusOK, http.StatusOK, "event: error")
	reviewOutcome("upstream error", 0, false, false, http.StatusInternalServerError, http.StatusInternalServerError, "Internal Server Error")
}

func TestBridgeStreamJSONFallbackInvalidBody(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "not json")
	}))
	defer upstream.Close()

	cfg := newTestConfig(upstream.URL)
	srv := NewServer(cfg)
	payload, _ := json.Marshal(map[string]interface{}{
		"model":      "deepseek",
		"max_tokens": 64,
		"stream":     true,
		"messages":   []interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
	})
	req := httptest.NewRequest("POST", "/v1/messages", bytes.NewReader(payload))
	w := httptest.NewRecorder()
	srv.handleAnthropicMessages(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "event: error") {
		t.Fatalf("missing error event: %s", w.Body.String())
	}
}
