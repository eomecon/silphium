package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMetricsRecordAndSnapshot(t *testing.T) {
	m := NewMetrics(3)
	m.RecordRequest(RequestRecord{Endpoint: "/v1/messages", Status: 200, InBytes: 1000, OutBytes: 200, RespBytes: 300, Compressed: true, Latency: 50 * time.Millisecond})
	m.RecordRequest(RequestRecord{Endpoint: "/v1/messages", Status: 200, InBytes: 500, OutBytes: 500, RespBytes: 120, Latency: 30 * time.Millisecond})
	m.RecordRequest(RequestRecord{Endpoint: "/v1/responses", Status: 502, InBytes: 100, Latency: 10 * time.Millisecond, ErrMsg: "upstream request failed", UpstreamErr: true})

	s := m.Snapshot()
	if s.Requests != 3 {
		t.Errorf("Requests = %d, want 3", s.Requests)
	}
	if s.Compressed != 1 {
		t.Errorf("Compressed = %d, want 1", s.Compressed)
	}
	if s.Errors != 1 {
		t.Errorf("Errors = %d, want 1", s.Errors)
	}
	if s.UpstreamErrors != 1 {
		t.Errorf("UpstreamErrors = %d, want 1", s.UpstreamErrors)
	}
	if s.RespBytes != 420 {
		t.Errorf("RespBytes = %d, want 420", s.RespBytes)
	}
	if s.Recent[0].RespBytes != 300 {
		t.Errorf("Recent[0].RespBytes = %d, want 300", s.Recent[0].RespBytes)
	}
	if s.BytesIn != 1600 {
		t.Errorf("BytesIn = %d, want 1600", s.BytesIn)
	}
	if s.BytesOut != 700 {
		t.Errorf("BytesOut = %d, want 700", s.BytesOut)
	}
	if s.BytesSaved != 900 {
		t.Errorf("BytesSaved = %d, want 900", s.BytesSaved)
	}
	if s.AvgLatMs != 30 {
		t.Errorf("AvgLatMs = %d, want 30", s.AvgLatMs)
	}
	if len(s.ByEndpoint) != 2 {
		t.Errorf("ByEndpoint len = %d, want 2", len(s.ByEndpoint))
	}
	msg := s.ByEndpoint["/v1/messages"]
	if msg.Requests != 2 || msg.Compressed != 1 {
		t.Errorf("messages stats = %+v", msg)
	}
}

func TestMetricsRingBufferBounded(t *testing.T) {
	m := NewMetrics(3)
	for i := 0; i < 5; i++ {
		m.RecordRequest(RequestRecord{Endpoint: "/v1/messages", Status: 200, InBytes: 10, OutBytes: 10, Latency: time.Millisecond})
	}
	s := m.Snapshot()
	if len(s.Recent) != 3 {
		t.Fatalf("Recent len = %d, want 3 (bounded)", len(s.Recent))
	}
	// Newest should be seq 5
	if s.Recent[len(s.Recent)-1].Seq != 5 {
		t.Errorf("newest Seq = %d, want 5", s.Recent[len(s.Recent)-1].Seq)
	}
	// Oldest retained should be seq 3
	if s.Recent[0].Seq != 3 {
		t.Errorf("oldest Seq = %d, want 3", s.Recent[0].Seq)
	}
}

func TestStatsEndpoint(t *testing.T) {
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.metrics.RecordRequest(RequestRecord{Endpoint: "/v1/messages", Status: 200, InBytes: 1000, OutBytes: 200, Compressed: true, Latency: 40 * time.Millisecond})

	w := httptest.NewRecorder()
	srv.handleStats(w, httptest.NewRequest("GET", "/stats", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	var snap Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode stats: %v", err)
	}
	if snap.Requests != 1 || snap.Compressed != 1 || snap.BytesSaved != 800 {
		t.Errorf("unexpected snapshot: %+v", snap)
	}
	if snap.ByEndpoint["/v1/messages"] == nil {
		t.Error("by_endpoint missing /v1/messages")
	}
}

func TestUIEndpoint(t *testing.T) {
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	w := httptest.NewRecorder()
	srv.handleUI(w, httptest.NewRequest("GET", "/ui", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		"<title>Silphium Gateway</title>",
		"/stats",
		"按端点统计",
		"最近请求",
		"/api/providers",
		"/api/providers/models",
		"/api/default-model",
		"添加厂商",
		"获取模型",
		"model-picker-menu",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("UI missing %q", want)
		}
	}
}

func TestProxyRecordsMetrics(t *testing.T) {
	var receivedBody []byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	srv := NewServer(newTestConfig(upstream.URL))

	largeTool := "2024-01-15 10:30:45 ERROR boom\n" + strings.Repeat("2024-01-15 10:30:46 INFO line\n", 200)
	messages := []interface{}{
		map[string]interface{}{
			"role": "assistant",
			"content": []interface{}{
				map[string]interface{}{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": map[string]interface{}{}},
			},
		},
	}
	// 1 old + 4 recent tool results (keepRecent=4)
	messages = append(messages, map[string]interface{}{
		"role": "user",
		"content": []interface{}{
			map[string]interface{}{"type": "tool_result", "tool_use_id": "toolu_1", "content": largeTool},
		},
	})
	for i := 0; i < 4; i++ {
		messages = append(messages, map[string]interface{}{
			"role": "user",
			"content": []interface{}{
				map[string]interface{}{"type": "tool_result", "tool_use_id": "recent", "content": "ok"},
			},
		})
	}
	payload, _ := json.Marshal(map[string]interface{}{"model": "claude-test", "messages": messages})

	req := httptest.NewRequest("POST", "/v1/messages", bytes.NewReader(payload))
	w := httptest.NewRecorder()
	srv.handleAnthropicMessages(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	snap := srv.metrics.Snapshot()
	if snap.Requests != 1 || snap.Compressed != 1 {
		t.Errorf("metrics = %+v", snap)
	}
	if snap.BytesIn <= snap.BytesOut {
		t.Errorf("expected BytesIn (%d) > BytesOut (%d)", snap.BytesIn, snap.BytesOut)
	}
	if len(receivedBody) == 0 {
		t.Error("upstream did not receive body")
	}
}
