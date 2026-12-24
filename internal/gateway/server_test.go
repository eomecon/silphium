package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/service"
)

func newTestConfig(upstream string) *service.GatewayConfig {
	return &service.GatewayConfig{
		Port:         0, // pick random
		Upstream:     upstream,
		Host:         "127.0.0.1",
		Compress:     true,
		CompressMin:  100,
		CompressKeep: 4,
		LogFile:      "/tmp/test-gateway.log",
	}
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
	json.Unmarshal(w.Body.Bytes(), &health)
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
		{"http://127.0.0.1:10178/v1", "http://127.0.0.1:10178/v1/chat/completions"},
		{"http://127.0.0.1:10178", "http://127.0.0.1:10178/v1/chat/completions"},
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
		w.Write([]byte(`{"id":"chatcmpl-1","choices":[]}`))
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
		w.Write([]byte(`{"ok":true}`))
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
		w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	srv := NewServer(newTestConfig(upstream.URL))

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
		w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	srv := NewServer(newTestConfig(upstream.URL))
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
			w.Write([]byte("data: {\"chunk\":" + string(rune('0'+i)) + "}\n\n"))
			flusher.Flush()
		}
		w.Write([]byte("data: [DONE]\n\n"))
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
