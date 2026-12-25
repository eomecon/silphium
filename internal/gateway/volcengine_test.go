package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/service"
)

func TestGatewayAdaptsVolcengineRequests(t *testing.T) {
	body := `{"model":"doubao-seed-2-1-pro","reasoning_effort":"medium","tool_choice":"required","messages":[` +
		`{"role":"developer","content":"rules"},` +
		`{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]}`
	for _, tc := range []struct {
		name        string
		baseURL     string
		vendor      string
		modelVendor map[string]string
		wantAdapted bool
		wantPath    string
	}{
		{name: "ark endpoint", baseURL: "https://ark.cn-beijing.volces.com/api/v3", wantAdapted: true, wantPath: "/api/v3/chat/completions"},
		{name: "ark compatible endpoint", baseURL: "https://ark.cn-beijing.volces.com/api/compatible", wantAdapted: true, wantPath: "/api/compatible/v1/chat/completions"},
		{name: "other endpoint", baseURL: "https://api.example.com/v1", wantAdapted: false, wantPath: "/v1/chat/completions"},
		{name: "explicit volcengine behind transparent proxy", baseURL: "https://llm-proxy.corp.example/v1", vendor: "volcengine", wantAdapted: true, wantPath: "/v1/chat/completions"},
		{name: "explicit generic disables volcengine rules", baseURL: "https://ark.cn-beijing.volces.com/api/v3", vendor: "generic", wantAdapted: false, wantPath: "/api/v3/chat/completions"},
		{name: "model vendor override enables volcengine", baseURL: "https://llm-proxy.corp.example/api/v3", vendor: "generic", modelVendor: map[string]string{"doubao-seed-2-1-pro": "volcengine"}, wantAdapted: true, wantPath: "/api/v3/chat/completions"},
		{name: "model vendor override disables volcengine", baseURL: "https://ark.cn-beijing.volces.com/api/v3", vendor: "auto", modelVendor: map[string]string{"doubao-seed-2-1-pro": "generic"}, wantAdapted: false, wantPath: "/api/v3/chat/completions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newProviderTestConfig(service.ProviderConfig{
				Name:         "provider",
				BaseURL:      tc.baseURL,
				APIKey:       "test-key",
				APIType:      "openai",
				Vendor:       tc.vendor,
				ModelVendors: tc.modelVendor,
				Models:       []string{"doubao-seed-2-1-pro"},
			})
			cfg.TokenFile = filepath.Join(t.TempDir(), "tokens.json")
			srv := NewServer(cfg)
			var captured map[string]any
			var capturedPath, capturedAuth string
			srv.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				capturedPath = r.URL.Path
				capturedAuth = r.Header.Get("Authorization")
				raw, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(raw, &captured)
				resp := `{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"doubao-seed-2-1-pro","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
				header := make(http.Header)
				header.Set("Content-Type", "application/json")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     header,
					Body:       io.NopCloser(strings.NewReader(resp)),
					Request:    r,
				}, nil
			})}
			w := httptest.NewRecorder()
			srv.handleChatCompletions(w, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body)))
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
			}
			if capturedPath != tc.wantPath {
				t.Fatalf("upstream path = %q, want %q", capturedPath, tc.wantPath)
			}
			if capturedAuth != "Bearer test-key" {
				t.Fatalf("auth = %q", capturedAuth)
			}
			markers := countCacheMarkers(captured)
			if tc.wantAdapted {
				if captured["reasoning_effort"] != "medium" {
					t.Fatalf("reasoning_effort not normalized: %+v", captured)
				}
				thinking, _ := captured["thinking"].(map[string]any)
				if thinking["type"] != "enabled" {
					t.Fatalf("thinking = %#v", captured["thinking"])
				}
				if captured["tool_choice"] != "auto" {
					t.Fatalf("tool_choice not downgraded: %+v", captured["tool_choice"])
				}
				if markers != 0 {
					t.Fatalf("cache markers remain: %d", markers)
				}
				msgs := captured["messages"].([]any)
				if msgs[0].(map[string]any)["role"] != "system" {
					t.Fatalf("role = %#v", msgs[0])
				}
			} else {
				if captured["reasoning_effort"] != "medium" {
					t.Fatalf("reasoning_effort changed: %+v", captured)
				}
				if _, ok := captured["thinking"]; ok {
					t.Fatalf("unexpected thinking: %#v", captured["thinking"])
				}
				if captured["tool_choice"] != "required" {
					t.Fatalf("tool_choice changed: %+v", captured["tool_choice"])
				}
				if markers == 0 {
					t.Fatal("cache markers should be preserved without adaptation")
				}
			}
		})
	}
}

func TestGatewayAdaptsVolcengineAnthropicMessages(t *testing.T) {
	body := `{"model":"doubao-seed-2-1-pro","max_tokens":64,"thinking":{"type":"enabled","budget_tokens":1024},"output_config":{"effort":"high"},"tool_choice":{"type":"any"},"messages":[` +
		`{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]}`
	cfg := newProviderTestConfig(service.ProviderConfig{
		Name:    "ark",
		BaseURL: "https://ark.cn-beijing.volces.com/api/compatible",
		APIKey:  "test-key",
		APIType: "anthropic",
		Vendor:  "auto",
		Models:  []string{"doubao-seed-2-1-pro"},
	})
	cfg.TokenFile = filepath.Join(t.TempDir(), "tokens.json")
	srv := NewServer(cfg)
	var captured map[string]any
	var capturedPath, capturedKey string
	srv.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		capturedPath = r.URL.Path
		capturedKey = r.Header.Get("x-api-key")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &captured)
		resp := `{"id":"msg_1","type":"message","role":"assistant","model":"doubao-seed-2-1-pro","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`
		header := make(http.Header)
		header.Set("Content-Type", "application/json")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     header,
			Body:       io.NopCloser(strings.NewReader(resp)),
			Request:    r,
		}, nil
	})}
	w := httptest.NewRecorder()
	srv.handleAnthropicMessages(w, httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	if capturedPath != "/api/compatible/v1/messages" {
		t.Fatalf("upstream path = %q", capturedPath)
	}
	if capturedKey != "test-key" {
		t.Fatalf("x-api-key = %q", capturedKey)
	}
	thinking, _ := captured["thinking"].(map[string]any)
	if thinking["type"] != "enabled" || len(thinking) != 1 {
		t.Fatalf("thinking = %#v", captured["thinking"])
	}
	oc, _ := captured["output_config"].(map[string]any)
	if oc["effort"] != "high" {
		t.Fatalf("output_config = %#v", captured["output_config"])
	}
	tc, _ := captured["tool_choice"].(map[string]any)
	if tc["type"] != "auto" {
		t.Fatalf("tool_choice = %#v", captured["tool_choice"])
	}
	if countCacheMarkers(captured) != 0 {
		t.Fatalf("cache markers remain: %+v", captured)
	}
}

func TestGatewayNormalizesVolcengineModelsPath(t *testing.T) {
	cfg := newProviderTestConfig(service.ProviderConfig{
		Name:    "ark",
		BaseURL: "https://ark.cn-beijing.volces.com/api/v3",
		APIKey:  "test-key",
		APIType: "openai",
		Models:  []string{"doubao-seed-2-1-pro"},
	})
	cfg.TokenFile = filepath.Join(t.TempDir(), "tokens.json")
	srv := NewServer(cfg)
	var capturedPath string
	srv.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		capturedPath = r.URL.Path
		header := make(http.Header)
		header.Set("Content-Type", "application/json")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     header,
			Body:       io.NopCloser(strings.NewReader(`{"data":[{"id":"doubao-seed-2-1-pro"}]}`)),
			Request:    r,
		}, nil
	})}
	models, err := srv.fetchProviderModels(context.Background(), cfg.Providers[0].BaseURL, cfg.Providers[0].APIType, cfg.Providers[0].APIKey)
	if err != nil {
		t.Fatalf("fetchProviderModels: %v", err)
	}
	if capturedPath != "/api/v3/models" {
		t.Fatalf("upstream path = %q", capturedPath)
	}
	if len(models) != 1 || models[0] != "doubao-seed-2-1-pro" {
		t.Fatalf("models = %#v", models)
	}
}

func TestGatewayUsesStableCompressionForVolcengine(t *testing.T) {
	cfg := newProviderTestConfig(service.ProviderConfig{
		Name:    "ark",
		BaseURL: "https://ark.cn-beijing.volces.com/api/v3",
		APIKey:  "test-key",
		APIType: "openai",
		Models:  []string{"doubao-seed-2-1-pro"},
	})
	cfg.TokenFile = filepath.Join(t.TempDir(), "tokens.json")
	srv := NewServer(cfg)
	first := json.RawMessage(`{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"doubao-seed-2-1-pro","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	for i := 0; i < 2; i++ {
		var captured map[string]any
		srv.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &captured)
			header := make(http.Header)
			header.Set("Content-Type", "application/json")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     header,
				Body:       io.NopCloser(strings.NewReader(string(first))),
				Request:    r,
			}, nil
		})}
		body := `{"model":"doubao-seed-2-1-pro","messages":[` +
			`{"role":"user","content":"run"},` +
			`{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read","arguments":"{}"}}]},` +
			`{"role":"tool","tool_call_id":"call_1","content":"{\"path\":\"a.go\",\"rows\":[{\"id\":1,\"name\":\"alpha\"},{\"id\":2,\"name\":\"beta\"},{\"id\":3,\"name\":\"gamma\"},{\"id\":4,\"name\":\"delta\"}],\"note\":\"repeated json payload for stable compression test\"}"}]}`
		w := httptest.NewRecorder()
		srv.handleChatCompletions(w, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body)))
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
		}
		if i == 0 {
			first = json.RawMessage(w.Body.String())
		}
	}
}
