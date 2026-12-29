package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/driver"
)

type fakeKBService struct {
	tool   string
	actor  driver.Actor
	args   map[string]any
	result any
	err    error
}

func (f *fakeKBService) Call(_ context.Context, tool string, actor driver.Actor, args map[string]any) (any, error) {
	f.tool = tool
	f.actor = actor
	f.args = args
	return f.result, f.err
}

func TestKBToolsEndpoint(t *testing.T) {
	s := NewServer(newTestConfig("http://127.0.0.1:1"))
	req := httptest.NewRequest(http.MethodGet, "/api/kb/tools", nil)
	w := httptest.NewRecorder()
	s.handleKBTools(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var payload struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(payload.Tools) != 31 || payload.Tools[0].Name != "kb_search" || payload.Tools[30].Name != "memory_search" {
		t.Fatalf("tools = %+v", payload.Tools)
	}
}

func TestKBStatsEndpoint(t *testing.T) {
	fake := &fakeKBService{result: map[string]any{"memory": map[string]any{"total": 3}}}
	s := NewServer(newTestConfig("http://127.0.0.1:1"))
	req := httptest.NewRequest(http.MethodGet, "/api/kb/stats?days=14", nil)
	w := httptest.NewRecorder()
	s.handleKBStats(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil service status = %d", w.Code)
	}

	s.SetKB(fake)
	req = httptest.NewRequest(http.MethodGet, "/api/kb/stats?days=14", nil)
	w = httptest.NewRecorder()
	s.handleKBStats(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if fake.tool != "kb_stats" || fake.args["days"] != 14 || fake.actor != (driver.Actor{}) {
		t.Fatalf("call saw tool=%q args=%v actor=%+v", fake.tool, fake.args, fake.actor)
	}

	fake.tool, fake.args = "", nil
	req = httptest.NewRequest(http.MethodGet, "/api/kb/stats", nil)
	w = httptest.NewRecorder()
	s.handleKBStats(w, req)
	if w.Code != http.StatusOK || fake.tool != "kb_stats" || fake.args["days"] != 7 {
		t.Fatalf("default call status=%d tool=%q args=%v", w.Code, fake.tool, fake.args)
	}

	for _, bad := range []string{"abc", "0", "181"} {
		req = httptest.NewRequest(http.MethodGet, "/api/kb/stats?days="+bad, nil)
		w = httptest.NewRecorder()
		s.handleKBStats(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("days=%s status = %d", bad, w.Code)
		}
	}
}

func TestKBToolCallEndpoint(t *testing.T) {
	fake := &fakeKBService{result: map[string]any{"count": 1, "items": []any{}}}
	s := NewServer(newTestConfig("http://127.0.0.1:1"))
	s.SetKB(fake)

	req := httptest.NewRequest(http.MethodPost, "/api/kb/tools/kb_search", strings.NewReader(`{"query":"go","limit":3}`))
	req.SetPathValue("tool", "kb_search")
	w := httptest.NewRecorder()
	s.handleKBToolCall(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if fake.tool != "kb_search" || fake.args["query"] != "go" || fake.actor != (driver.Actor{}) {
		t.Fatalf("call saw tool=%q args=%v actor=%+v", fake.tool, fake.args, fake.actor)
	}
	var payload map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload["count"] != float64(1) {
		t.Fatalf("payload = %v", payload)
	}

	// Empty body is allowed (tools with no arguments).
	req = httptest.NewRequest(http.MethodPost, "/api/kb/tools/kb_stats", nil)
	req.SetPathValue("tool", "kb_stats")
	w = httptest.NewRecorder()
	s.handleKBToolCall(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("empty body status = %d, body = %s", w.Code, w.Body.String())
	}
}

func TestKBToolCallErrors(t *testing.T) {
	s := NewServer(newTestConfig("http://127.0.0.1:1"))
	req := httptest.NewRequest(http.MethodPost, "/api/kb/tools/kb_search", strings.NewReader(`{}`))
	req.SetPathValue("tool", "kb_search")
	w := httptest.NewRecorder()
	s.handleKBToolCall(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil service status = %d", w.Code)
	}

	s.SetKB(&fakeKBService{err: errors.New("缺少 query")})
	req = httptest.NewRequest(http.MethodPost, "/api/kb/tools/kb_search", strings.NewReader(`{}`))
	req.SetPathValue("tool", "kb_search")
	w = httptest.NewRecorder()
	s.handleKBToolCall(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("tool error status = %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "缺少 query") {
		t.Fatalf("tool error body = %s", w.Body.String())
	}

	s.SetKB(&fakeKBService{})
	req = httptest.NewRequest(http.MethodPost, "/api/kb/tools/kb_search", strings.NewReader(`not-json`))
	req.SetPathValue("tool", "kb_search")
	w = httptest.NewRecorder()
	s.handleKBToolCall(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d", w.Code)
	}
}
