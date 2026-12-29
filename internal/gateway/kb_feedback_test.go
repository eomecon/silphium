package gateway

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKBFeedbackEndpointRecordsVote(t *testing.T) {
	s := NewServer(newTestConfig("http://127.0.0.1:1"))
	fake := &fakeKBService{result: map[string]any{"id": "memory:a"}}
	s.SetKB(fake)

	req := httptest.NewRequest(http.MethodPost, "/api/kb/feedback", strings.NewReader(`{"id":"memory:a","helpful":true,"note":" 有用 "}`))
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if fake.tool != "kb_record" {
		t.Fatalf("tool = %q, want kb_record", fake.tool)
	}
	if fake.args["id"] != "memory:a" || fake.args["outcome"] != "ok" || fake.args["note"] != "有用" {
		t.Fatalf("args = %+v", fake.args)
	}
	if fake.args["source"] != "feedback" || fake.args["who"] != "user" {
		t.Fatalf("audit args = %+v", fake.args)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/kb/feedback", strings.NewReader(`{"id":"memory:b","helpful":false}`))
	w = httptest.NewRecorder()
	s.handleKBFeedback(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("not-helpful status = %d, body = %s", w.Code, w.Body.String())
	}
	if fake.args["outcome"] != "fail" {
		t.Fatalf("not-helpful args = %+v", fake.args)
	}
	if _, ok := fake.args["note"]; ok {
		t.Fatalf("empty note should be omitted: %+v", fake.args)
	}
}

func TestKBFeedbackEndpointRejectsBadRequests(t *testing.T) {
	s := NewServer(newTestConfig("http://127.0.0.1:1"))
	req := httptest.NewRequest(http.MethodPost, "/api/kb/feedback", strings.NewReader(`{"id":"memory:a"}`))
	w := httptest.NewRecorder()
	s.handleKBFeedback(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil service status = %d", w.Code)
	}

	s.SetKB(&fakeKBService{})
	cases := []struct {
		name string
		body string
		want int
	}{
		{"bad json", `not-json`, http.StatusBadRequest},
		{"missing id", `{"helpful":true}`, http.StatusBadRequest},
		{"missing helpful", `{"id":"memory:a"}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/api/kb/feedback", strings.NewReader(tc.body))
		w := httptest.NewRecorder()
		s.handleKBFeedback(w, req)
		if w.Code != tc.want {
			t.Fatalf("%s: status = %d, want %d, body = %s", tc.name, w.Code, tc.want, w.Body.String())
		}
	}

	s.SetKB(&fakeKBService{err: errors.New("记忆不存在")})
	req = httptest.NewRequest(http.MethodPost, "/api/kb/feedback", strings.NewReader(`{"id":"memory:missing","helpful":true}`))
	w = httptest.NewRecorder()
	s.handleKBFeedback(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("service error status = %d", w.Code)
	}
}
