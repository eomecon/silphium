package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// completeServer answers one non-streaming request.
func completeServer(t *testing.T, body string, status int) (*httptest.Server, *capturedRequest) {
	t.Helper()
	captured := &capturedRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		captured.raw = raw
		captured.path = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, captured
}

type capturedRequest struct {
	raw  []byte
	path string
}

func TestCompleteReturnsText(t *testing.T) {
	srv, captured := completeServer(t, `{"choices":[{"message":{"role":"assistant","content":"[]"},"finish_reason":"stop"}]}`, http.StatusOK)
	client := NewOpenAI(Config{BaseURL: srv.URL, Model: "small", Timeout: 5 * time.Second})

	reply, err := client.Complete(context.Background(), Request{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if reply.Text != "[]" || reply.Code != "" {
		t.Fatalf("reply = %+v", reply)
	}
	if captured.path != "/chat/completions" {
		t.Fatalf("path = %q", captured.path)
	}
	// A non-streaming request must not carry stream / stream_options.
	var body map[string]any
	if err := json.Unmarshal(captured.raw, &body); err != nil {
		t.Fatalf("请求体不是 JSON: %v", err)
	}
	if _, ok := body["stream"]; ok {
		t.Fatalf("non-streaming body carries stream: %s", captured.raw)
	}
	if _, ok := body["stream_options"]; ok {
		t.Fatalf("non-streaming body carries stream_options: %s", captured.raw)
	}
	if body["model"] != "small" {
		t.Fatalf("model = %v", body["model"])
	}
}

func TestCompleteMapsHTTPError(t *testing.T) {
	srv, _ := completeServer(t, `{"error":{"message":"boom"}}`, http.StatusInternalServerError)
	client := NewOpenAI(Config{BaseURL: srv.URL, Model: "small"})

	reply, err := client.Complete(context.Background(), Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("HTTP error must not be a returned error: %v", err)
	}
	if reply.Code != "HTTP_500" || !strings.Contains(reply.Message, "boom") {
		t.Fatalf("reply = %+v", reply)
	}
}

func TestCompleteMapsBadBody(t *testing.T) {
	t.Run("not json", func(t *testing.T) {
		srv, _ := completeServer(t, `<html>oops</html>`, http.StatusOK)
		client := NewOpenAI(Config{BaseURL: srv.URL, Model: "small"})
		reply, err := client.Complete(context.Background(), Request{Messages: []Message{{Role: "user", Content: "hi"}}})
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		if reply.Code != CodeBadResponse {
			t.Fatalf("reply = %+v", reply)
		}
	})

	t.Run("error object in 200", func(t *testing.T) {
		srv, _ := completeServer(t, `{"error":{"message":"model overloaded","type":"server_error"}}`, http.StatusOK)
		client := NewOpenAI(Config{BaseURL: srv.URL, Model: "small"})
		reply, err := client.Complete(context.Background(), Request{Messages: []Message{{Role: "user", Content: "hi"}}})
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		if reply.Code != CodeUpstreamError || !strings.Contains(reply.Message, "overloaded") {
			t.Fatalf("reply = %+v", reply)
		}
	})
}

func TestCompleteArgumentErrors(t *testing.T) {
	client := NewOpenAI(Config{BaseURL: "http://127.0.0.1:1", Model: "m"})
	if _, err := client.Complete(context.Background(), Request{}); err == nil {
		t.Fatal("empty messages should fail")
	}
	if _, err := NewOpenAI(Config{Model: "m"}).Complete(context.Background(), Request{Messages: []Message{{Role: "user", Content: "x"}}}); err == nil {
		t.Fatal("missing base url should fail")
	}
	if _, err := client.Complete(context.Background(), Request{Messages: []Message{{Role: "user", Content: "x"}}}); err == nil {
		t.Fatal("unreachable endpoint should fail")
	}
}
