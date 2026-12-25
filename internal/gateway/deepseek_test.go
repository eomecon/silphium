package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/service"
)

func TestGatewayAdaptsDeepSeekRequests(t *testing.T) {
	t.Run("openai chat", func(t *testing.T) {
		body := `{"model":"deepseek-v4-pro","reasoning_effort":"medium","tool_choice":"required","messages":[` +
			`{"role":"developer","content":"rules"},` +
			`{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]}`
		for _, tc := range []struct {
			name        string
			baseURL     string
			vendor      string
			modelVendor map[string]string
			wantAdapted bool
		}{
			{name: "deepseek endpoint", baseURL: "https://api.deepseek.com/v1", wantAdapted: true},
			{name: "other endpoint", baseURL: "https://api.example.com/v1", wantAdapted: false},
			{name: "explicit deepseek behind transparent proxy", baseURL: "https://llm-proxy.corp.example/v1", vendor: "deepseek", wantAdapted: true},
			{name: "explicit generic disables deepseek rules", baseURL: "https://api.deepseek.com/v1", vendor: "generic", wantAdapted: false},
			{name: "model vendor override enables deepseek", baseURL: "https://llm-proxy.corp.example/v1", vendor: "generic", modelVendor: map[string]string{"deepseek-v4-pro": "deepseek"}, wantAdapted: true},
			{name: "model vendor override disables deepseek", baseURL: "https://api.deepseek.com/v1", vendor: "auto", modelVendor: map[string]string{"deepseek-v4-pro": "generic"}, wantAdapted: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cfg := newProviderTestConfig(service.ProviderConfig{
					Name:         "provider",
					BaseURL:      tc.baseURL,
					APIKey:       "test-key",
					APIType:      "openai",
					Vendor:       tc.vendor,
					ModelVendors: tc.modelVendor,
					Models:       []string{"deepseek-v4-pro"},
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
					resp := `{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"deepseek-v4-pro","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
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
				if capturedPath != "/v1/chat/completions" {
					t.Fatalf("upstream path = %q", capturedPath)
				}
				if capturedAuth != "Bearer test-key" {
					t.Fatalf("auth = %q", capturedAuth)
				}
				markers := countCacheMarkers(captured)
				if tc.wantAdapted {
					if captured["reasoning_effort"] != "high" {
						t.Fatalf("reasoning_effort not canonicalized: %+v", captured)
					}
					if captured["tool_choice"] != "auto" {
						t.Fatalf("tool_choice not downgraded: %+v", captured["tool_choice"])
					}
					if markers != 0 {
						t.Fatalf("cache markers not stripped: %+v", captured)
					}
					msgs := captured["messages"].([]any)
					if msgs[0].(map[string]any)["role"] != "system" {
						t.Fatalf("developer role not normalized: %+v", msgs[0])
					}
				} else {
					if captured["reasoning_effort"] != "medium" {
						t.Fatalf("non-DeepSeek reasoning changed: %+v", captured["reasoning_effort"])
					}
					if captured["tool_choice"] != "required" {
						t.Fatalf("non-DeepSeek tool_choice changed: %+v", captured["tool_choice"])
					}
					if markers != 1 {
						t.Fatalf("non-DeepSeek request cache markers = %d, want 1: %+v", markers, captured)
					}
				}
			})
		}
	})

	t.Run("anthropic messages", func(t *testing.T) {
		body := `{"model":"deepseek-v4-pro","max_tokens":1024,"thinking":{"type":"enabled","budget_tokens":4096},` +
			`"output_config":{"effort":"medium"},"tool_choice":{"type":"tool","name":"lookup"},` +
			`"system":[{"type":"text","text":"rules","cache_control":{"type":"ephemeral"}}],` +
			`"messages":[{"role":"user","content":"hi"}]}`
		for _, tc := range []struct {
			name        string
			baseURL     string
			vendor      string
			wantAdapted bool
		}{
			{name: "deepseek anthropic endpoint", baseURL: "https://api.deepseek.com/anthropic", wantAdapted: true},
			{name: "other anthropic endpoint", baseURL: "https://api.example.com/anthropic", wantAdapted: false},
			{name: "explicit deepseek proxy", baseURL: "https://llm-proxy.corp.example/anthropic", vendor: "deepseek", wantAdapted: true},
			{name: "explicit generic disables", baseURL: "https://api.deepseek.com/anthropic", vendor: "generic", wantAdapted: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cfg := newProviderTestConfig(service.ProviderConfig{
					Name:    "provider",
					BaseURL: tc.baseURL,
					APIKey:  "test-key",
					APIType: "anthropic",
					Vendor:  tc.vendor,
					Models:  []string{"deepseek-v4-pro"},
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
					resp := `{"id":"msg_1","type":"message","role":"assistant","model":"deepseek-v4-pro","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`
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
				if capturedKey != "test-key" {
					t.Fatalf("api key = %q", capturedKey)
				}
				if capturedPath != "/anthropic/v1/messages" {
					t.Fatalf("upstream path = %q", capturedPath)
				}
				if tc.wantAdapted {
					thinking := captured["thinking"].(map[string]any)
					if thinking["type"] != "enabled" || len(thinking) != 1 {
						t.Fatalf("thinking not normalized: %+v", thinking)
					}
					oc := captured["output_config"].(map[string]any)
					if oc["effort"] != "high" {
						t.Fatalf("effort not canonicalized: %+v", oc)
					}
					tcMap := captured["tool_choice"].(map[string]any)
					if tcMap["type"] != "auto" {
						t.Fatalf("tool_choice not downgraded: %+v", tcMap)
					}
					if countCacheMarkers(captured) != 0 {
						t.Fatalf("cache markers not stripped: %+v", captured)
					}
				} else {
					thinking := captured["thinking"].(map[string]any)
					if thinking["budget_tokens"] == nil {
						t.Fatalf("non-DeepSeek thinking changed: %+v", thinking)
					}
					oc := captured["output_config"].(map[string]any)
					if oc["effort"] != "medium" {
						t.Fatalf("non-DeepSeek effort changed: %+v", oc)
					}
					tcMap := captured["tool_choice"].(map[string]any)
					if tcMap["type"] != "tool" {
						t.Fatalf("non-DeepSeek tool_choice changed: %+v", tcMap)
					}
					if countCacheMarkers(captured) != 1 {
						t.Fatalf("non-DeepSeek cache markers stripped: %+v", captured)
					}
				}
			})
		}
	})
}

func TestGatewayUsesStableCompressionForDeepSeek(t *testing.T) {
	body := strings.Repeat(`{"key":"value","n":123}`, 20)
	payload := map[string]any{
		"model": "deepseek-v4-pro",
		"messages": []any{
			map[string]any{"role": "tool", "tool_call_id": "call_1", "content": body},
			map[string]any{"role": "tool", "tool_call_id": "call_2", "content": body},
			map[string]any{"role": "tool", "tool_call_id": "call_3", "content": body},
		},
	}
	raw, _ := json.Marshal(payload)
	for _, tc := range []struct {
		name           string
		baseURL        string
		vendor         string
		modelVendor    map[string]string
		wantCompressed bool
	}{
		{name: "deepseek stable", baseURL: "https://api.deepseek.com/v1", wantCompressed: false},
		{name: "other sliding", baseURL: "https://api.example.com/v1", wantCompressed: true},
		{name: "explicit deepseek proxy stable", baseURL: "https://llm-proxy.corp.example/v1", vendor: "deepseek", wantCompressed: false},
		{name: "explicit generic on deepseek sliding", baseURL: "https://api.deepseek.com/v1", vendor: "generic", wantCompressed: true},
		{name: "model vendor override stable", baseURL: "https://llm-proxy.corp.example/v1", vendor: "generic", modelVendor: map[string]string{"deepseek-v4-pro": "deepseek"}, wantCompressed: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newProviderTestConfig(service.ProviderConfig{
				Name:         "provider",
				BaseURL:      tc.baseURL,
				APIKey:       "test-key",
				APIType:      "openai",
				Vendor:       tc.vendor,
				ModelVendors: tc.modelVendor,
				Models:       []string{"deepseek-v4-pro"},
			})
			cfg.TokenFile = filepath.Join(t.TempDir(), "tokens.json")
			cfg.Compress = true
			cfg.CompressMin = 50
			cfg.CompressKeep = 1
			srv := NewServer(cfg)
			var captured map[string]any
			srv.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				b, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(b, &captured)
				h := make(http.Header)
				h.Set("Content-Type", "application/json")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     h,
					Body:       io.NopCloser(strings.NewReader(`{"id":"x","object":"chat.completion","created":1,"model":"deepseek-v4-pro","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)),
					Request:    r,
				}, nil
			})}
			w := httptest.NewRecorder()
			srv.handleChatCompletions(w, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(string(raw))))
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
			}
			got := captured["messages"].([]any)[0].(map[string]any)["content"]
			changed := got != body
			if changed != tc.wantCompressed {
				t.Fatalf("first tool message changed=%v, want %v (content type %T)", changed, tc.wantCompressed, got)
			}
		})
	}
}
