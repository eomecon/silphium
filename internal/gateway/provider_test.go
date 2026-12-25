package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/eomecon/silphium/internal/service"
)

type capturedRequest struct {
	path   string
	body   map[string]interface{}
	header http.Header
}

func newProviderTestConfig(providers ...service.ProviderConfig) *service.GatewayConfig {
	return &service.GatewayConfig{
		Port:         0,
		Host:         "127.0.0.1",
		Compress:     false,
		CompressMin:  100,
		CompressKeep: 4,
		LogFile:      "/tmp/test-gateway.log",
		Providers:    providers,
	}
}

func captureUpstream() (*httptest.Server, func() []capturedRequest) {
	var mu sync.Mutex
	var got []capturedRequest
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]interface{}
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		got = append(got, capturedRequest{
			path:   r.URL.Path,
			body:   body,
			header: r.Header.Clone(),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	return upstream, func() []capturedRequest {
		mu.Lock()
		defer mu.Unlock()
		out := make([]capturedRequest, len(got))
		copy(out, got)
		return out
	}
}

func postChat(srv *Server, model string) *httptest.ResponseRecorder {
	body := `{"model":"` + model + `","messages":[{"role":"user","content":"hi"}]}`
	w := httptest.NewRecorder()
	srv.handleChatCompletions(w, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body)))
	return w
}

func TestProviderRoutingByModelAndPrefix(t *testing.T) {
	upA, gotA := captureUpstream()
	defer upA.Close()
	upB, gotB := captureUpstream()
	defer upB.Close()

	srv := NewServer(newProviderTestConfig(
		service.ProviderConfig{
			Name:    "alpha",
			BaseURL: upA.URL + "/v1",
			APIKey:  "key-a",
			APIType: "openai",
			Models:  []string{"model-a"},
		},
		service.ProviderConfig{
			Name:    "beta",
			BaseURL: upB.URL + "/v1",
			APIKey:  "key-b",
			APIType: "openai",
			Models:  []string{"model-b"},
		},
	))

	if w := postChat(srv, "model-b"); w.Code != http.StatusOK {
		t.Fatalf("model-b status = %d, body: %s", w.Code, w.Body.String())
	}
	if reqs := gotA(); len(reqs) != 0 {
		t.Fatalf("alpha got %d requests, want 0", len(reqs))
	}
	if reqs := gotB(); len(reqs) != 1 {
		t.Fatalf("beta got %d requests, want 1", len(reqs))
	} else {
		if reqs[0].body["model"] != "model-b" {
			t.Errorf("beta model = %v, want model-b", reqs[0].body["model"])
		}
		if reqs[0].path != "/v1/chat/completions" {
			t.Errorf("beta path = %q", reqs[0].path)
		}
		if reqs[0].header.Get("Authorization") != "Bearer key-b" {
			t.Errorf("beta Authorization = %q, want provider key", reqs[0].header.Get("Authorization"))
		}
	}

	// An explicit "<provider>/<model>" prefix selects the provider and strips
	// the prefix before forwarding.
	if w := postChat(srv, "alpha/model-a"); w.Code != http.StatusOK {
		t.Fatalf("alpha/model-a status = %d, body: %s", w.Code, w.Body.String())
	}
	if reqs := gotA(); len(reqs) != 1 {
		t.Fatalf("alpha got %d requests, want 1", len(reqs))
	} else {
		if reqs[0].body["model"] != "model-a" {
			t.Errorf("alpha model = %v, want model-a", reqs[0].body["model"])
		}
		if reqs[0].header.Get("Authorization") != "Bearer key-a" {
			t.Errorf("alpha Authorization = %q, want provider key", reqs[0].header.Get("Authorization"))
		}
	}

	// Explicit prefix also works for a model not listed in Models.
	if w := postChat(srv, "beta/explicit-model"); w.Code != http.StatusOK {
		t.Fatalf("beta/explicit-model status = %d, body: %s", w.Code, w.Body.String())
	}
	if reqs := gotB(); len(reqs) != 2 || reqs[1].body["model"] != "explicit-model" {
		t.Errorf("beta requests = %+v, want second request with model explicit-model", reqs)
	}

	// With multiple providers, an unknown model must not fall back anywhere.
	if w := postChat(srv, "unknown-model"); w.Code != http.StatusBadRequest {
		t.Errorf("unknown model status = %d, want 400", w.Code)
	}
	if len(gotA()) != 1 || len(gotB()) != 2 {
		t.Errorf("unknown model reached a provider: alpha=%d beta=%d", len(gotA()), len(gotB()))
	}
}

func TestProviderSingleWithoutModelsAcceptsAnyModel(t *testing.T) {
	upstream, got := captureUpstream()
	defer upstream.Close()

	srv := NewServer(newProviderTestConfig(service.ProviderConfig{
		Name:    "solo",
		BaseURL: upstream.URL,
		APIKey:  "key",
		APIType: "openai",
	}))
	if w := postChat(srv, "any-explicit-model"); w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	reqs := got()
	if len(reqs) != 1 {
		t.Fatalf("got %d requests, want 1", len(reqs))
	}
	if reqs[0].body["model"] != "any-explicit-model" {
		t.Errorf("model = %v, want unchanged", reqs[0].body["model"])
	}
	if reqs[0].header.Get("Authorization") != "Bearer key" {
		t.Errorf("Authorization = %q, want provider key", reqs[0].header.Get("Authorization"))
	}
}

func TestProviderMissingTargetOrModel(t *testing.T) {
	srv := NewServer(newProviderTestConfig())
	if w := postChat(srv, "test"); w.Code != http.StatusServiceUnavailable {
		t.Errorf("no providers status = %d, want 503", w.Code)
	}
	if !strings.Contains(postChat(srv, "test").Body.String(), "no providers configured") {
		t.Error("503 body should explain that no providers are configured")
	}

	upstream, _ := captureUpstream()
	defer upstream.Close()
	srv = NewServer(newProviderTestConfig(service.ProviderConfig{
		Name:    "solo",
		BaseURL: upstream.URL,
		APIType: "openai",
	}))
	if w := postChat(srv, ""); w.Code != http.StatusBadRequest {
		t.Errorf("empty model status = %d, want 400", w.Code)
	}
}

func TestProviderAnthropicAuth(t *testing.T) {
	var gotHeader http.Header
	var gotPath string
	var gotBody map[string]interface{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Clone()
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	srv := NewServer(newProviderTestConfig(service.ProviderConfig{
		Name:    "claude",
		BaseURL: upstream.URL,
		APIKey:  "sk-ant-provider",
		APIType: "anthropic",
		Models:  []string{"claude-test"},
	}))
	req := httptest.NewRequest("POST", "/v1/messages",
		strings.NewReader(`{"model":"claude-test","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("x-api-key", "client-key")
	req.Header.Set("Authorization", "Bearer client-token")
	w := httptest.NewRecorder()
	srv.handleAnthropicMessages(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	if gotPath != "/v1/messages" {
		t.Errorf("path = %q, want /v1/messages", gotPath)
	}
	if gotHeader.Get("x-api-key") != "sk-ant-provider" {
		t.Errorf("x-api-key = %q, want provider key", gotHeader.Get("x-api-key"))
	}
	if gotHeader.Get("Authorization") != "" {
		t.Errorf("Authorization leaked upstream: %q", gotHeader.Get("Authorization"))
	}
	if gotBody["model"] != "claude-test" {
		t.Errorf("model = %v, want claude-test", gotBody["model"])
	}
}

func TestProviderAuthReplacesGatewayCredential(t *testing.T) {
	var gotHeader http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	cfg := newProviderTestConfig(service.ProviderConfig{
		Name:    "p",
		BaseURL: upstream.URL,
		APIKey:  "provider-key",
		APIType: "openai",
		Models:  []string{"m"},
	})
	cfg.Token = "gateway-token"
	srv := NewServer(cfg)
	h := srv.guard(srv.routes())

	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"m","messages":[]}`))
	req.RemoteAddr = "10.0.0.5:4321"
	req.Header.Set("Authorization", "Bearer gateway-token")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	if gotHeader.Get("Authorization") != "Bearer provider-key" {
		t.Errorf("Authorization = %q, want provider key, not gateway token", gotHeader.Get("Authorization"))
	}
}

func TestReloadProvidersHotSwaps(t *testing.T) {
	upA, gotA := captureUpstream()
	defer upA.Close()
	upB, gotB := captureUpstream()
	defer upB.Close()

	srv := NewServer(newProviderTestConfig(service.ProviderConfig{
		Name:    "a",
		BaseURL: upA.URL,
		APIType: "openai",
		Models:  []string{"m"},
	}))
	if w := postChat(srv, "m"); w.Code != http.StatusOK || len(gotA()) != 1 {
		t.Fatalf("before reload: status=%d hitsA=%d", w.Code, len(gotA()))
	}

	if err := srv.Reload(newProviderTestConfig(service.ProviderConfig{
		Name:    "b",
		BaseURL: upB.URL,
		APIType: "openai",
		Models:  []string{"m"},
	})); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if w := postChat(srv, "m"); w.Code != http.StatusOK || len(gotB()) != 1 {
		t.Fatalf("after reload: status=%d hitsB=%d", w.Code, len(gotB()))
	}
}
