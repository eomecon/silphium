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

func TestGatewayAdaptsMoonshotOpenAIRequests(t *testing.T) {
	body := `{"model":"kimi-k3.1-pro","reasoning_effort":"low","max_tokens":2000000,` +
		`"temperature":0.2,"top_p":0.8,"service_tier":"priority","tool_choice":"any",` +
		`"messages":[{"role":"developer","content":"rules"},` +
		`{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`
	for _, tc := range []struct {
		name        string
		baseURL     string
		vendor      string
		modelVendor map[string]string
		wantModel   string
		wantAdapted bool
		wantPath    string
	}{
		{
			name:        "moonshot cn",
			baseURL:     "https://api.moonshot.cn/v1",
			wantModel:   "kimi-k3.1-pro",
			wantAdapted: true,
			wantPath:    "/v1/chat/completions",
		},
		{
			name:        "moonshot ai",
			baseURL:     "https://api.moonshot.ai/v1",
			wantModel:   "kimi-k3.1-pro",
			wantAdapted: true,
			wantPath:    "/v1/chat/completions",
		},
		{
			name:        "kimi code",
			baseURL:     "https://api.kimi.ai/coding/",
			wantModel:   "kimi-k3.1-pro",
			wantAdapted: true,
			wantPath:    "/coding/v1/chat/completions",
		},
		{
			name:        "other endpoint",
			baseURL:     "https://api.example.com/v1",
			wantModel:   "kimi-k3.1-pro",
			wantAdapted: false,
			wantPath:    "/v1/chat/completions",
		},
		{
			name:        "explicit vendor proxy",
			baseURL:     "https://llm-proxy.corp.example/v1",
			vendor:      "moonshot",
			wantModel:   "kimi-k3.1-pro",
			wantAdapted: true,
			wantPath:    "/v1/chat/completions",
		},
		{
			name:        "explicit generic disables",
			baseURL:     "https://api.moonshot.cn/v1",
			vendor:      "generic",
			wantModel:   "kimi-k3.1-pro",
			wantAdapted: false,
			wantPath:    "/v1/chat/completions",
		},
		{
			name:        "model vendor disables",
			baseURL:     "https://api.moonshot.cn/v1",
			modelVendor: map[string]string{"kimi-k3.1-pro": "generic"},
			wantModel:   "kimi-k3.1-pro",
			wantAdapted: false,
			wantPath:    "/v1/chat/completions",
		},
		{
			name:        "model vendor enables",
			baseURL:     "https://api.example.com/v1",
			modelVendor: map[string]string{"kimi-k3.1-pro": "moonshot"},
			wantModel:   "kimi-k3.1-pro",
			wantAdapted: true,
			wantPath:    "/v1/chat/completions",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			models := []string{"kimi-k3.1-pro"}
			if tc.wantModel != "kimi-k3.1-pro" {
				models = append(models, tc.wantModel)
			}
			mv := tc.modelVendor
			if mv == nil {
				mv = map[string]string{}
			}
			cfg := newProviderTestConfig(service.ProviderConfig{
				Name:         "provider",
				BaseURL:      tc.baseURL,
				APIKey:       "test-key",
				APIType:      "openai",
				Vendor:       tc.vendor,
				ModelVendors: mv,
				Models:       models,
			})
			cfg.TokenFile = filepath.Join(t.TempDir(), "tokens.json")
			srv := NewServer(cfg)
			var capturedPath string
			var captured map[string]any
			var auth string
			srv.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				capturedPath = r.URL.Path
				auth = r.Header.Get("Authorization")
				b, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(b, &captured)
				h := make(http.Header)
				h.Set("Content-Type", "application/json")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     h,
					Body:       io.NopCloser(strings.NewReader(`{"id":"x","object":"chat.completion","created":1,"model":"kimi-k3.1-pro","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)),
					Request:    r,
				}, nil
			})}
			raw := strings.Replace(body, `"model":"kimi-k3.1-pro"`, `"model":"`+tc.wantModel+`"`, 1)
			w := httptest.NewRecorder()
			srv.handleChatCompletions(w, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(raw)))
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
			}
			if capturedPath != tc.wantPath {
				t.Fatalf("path = %q, want %q", capturedPath, tc.wantPath)
			}
			if auth != "Bearer test-key" {
				t.Fatalf("Authorization = %q", auth)
			}
			if tc.wantAdapted {
				if _, ok := captured["temperature"]; ok {
					t.Fatalf("temperature should be removed: %v", captured["temperature"])
				}
				if _, ok := captured["service_tier"]; ok {
					t.Fatalf("service_tier should be removed: %v", captured["service_tier"])
				}
				if got := captured["tool_choice"]; got != "required" {
					t.Fatalf("tool_choice = %v, want required", got)
				}
				if got := captured["max_completion_tokens"]; got != float64(1048576) {
					t.Fatalf("max_completion_tokens = %v, want 1048576", got)
				}
				if _, ok := captured["max_tokens"]; ok {
					t.Fatalf("max_tokens should be moved")
				}
				if got := captured["reasoning_effort"]; got != "low" {
					t.Fatalf("reasoning_effort = %v, want low", got)
				}
				msgs := captured["messages"].([]any)
				if got := msgs[0].(map[string]any)["role"]; got != "system" {
					t.Fatalf("first role = %v, want system", got)
				}
				if n := countCacheMarkers(captured); n != 0 {
					t.Fatalf("cache markers = %d, want 0", n)
				}
				opts, _ := captured["prompt_cache_options"].(map[string]any)
				if opts["mode"] != "implicit" || opts["ttl"] != "1h" {
					t.Fatalf("prompt_cache_options = %v", opts)
				}
			} else {
				if got := captured["temperature"]; got != 0.2 {
					t.Fatalf("temperature = %v, want 0.2", got)
				}
				if got := captured["service_tier"]; got != "priority" {
					t.Fatalf("service_tier = %v, want priority", got)
				}
				if got := captured["tool_choice"]; got != "any" {
					t.Fatalf("tool_choice = %v, want any", got)
				}
				if got := captured["max_tokens"]; got != float64(2000000) {
					t.Fatalf("max_tokens = %v, want 2000000", got)
				}
				if _, ok := captured["prompt_cache_options"]; ok {
					t.Fatalf("prompt_cache_options should be absent")
				}
				if n := countCacheMarkers(captured); n != 1 {
					t.Fatalf("cache markers = %d, want 1", n)
				}
			}
		})
	}
}

func TestGatewayAdaptsMoonshotAnthropicMessages(t *testing.T) {
	body := `{"model":"kimi-k3.1-pro","max_tokens":64,` +
		`"thinking":{"type":"enabled","budget_tokens":2048},` +
		`"output_config":{"effort":"high","format":{"type":"json_schema","schema":{"type":"object"}},"extra":"drop"},` +
		`"tool_choice":{"type":"tool","name":"lookup"},"temperature":0.3,"top_p":0.7,` +
		`"metadata":{"user_id":"stable-user"},` +
		`"system":[{"type":"text","text":"rules","cache_control":{"type":"ephemeral","ttl":"1h"}}],` +
		`"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]},` +
		`{"role":"assistant","content":[{"type":"thinking","thinking":"previous","signature":"sig-1"},{"type":"tool_use","id":"toolu_1","name":"lookup","input":{"q":"x"}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]}]}`
	for _, tc := range []struct {
		name        string
		baseURL     string
		vendor      string
		wantAdapted bool
		wantBearer  bool
	}{
		{
			name:        "native endpoint",
			baseURL:     "https://api.moonshot.cn/anthropic",
			wantAdapted: true,
			wantBearer:  true,
		},
		{
			name:        "explicit vendor proxy",
			baseURL:     "https://llm-proxy.corp.example/anthropic",
			vendor:      "moonshot",
			wantAdapted: true,
			wantBearer:  true,
		},
		{
			name:        "generic uses api key",
			baseURL:     "https://api.moonshot.cn/anthropic",
			vendor:      "generic",
			wantAdapted: false,
			wantBearer:  false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newProviderTestConfig(service.ProviderConfig{
				Name:    "provider",
				BaseURL: tc.baseURL,
				APIKey:  "test-key",
				APIType: "anthropic",
				Vendor:  tc.vendor,
				Models:  []string{"kimi-k3.1-pro"},
			})
			cfg.TokenFile = filepath.Join(t.TempDir(), "tokens.json")
			srv := NewServer(cfg)
			var capturedPath string
			var captured map[string]any
			var auth, apiKey, version string
			srv.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				capturedPath = r.URL.Path
				auth = r.Header.Get("Authorization")
				apiKey = r.Header.Get("x-api-key")
				version = r.Header.Get("Anthropic-Version")
				b, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(b, &captured)
				h := make(http.Header)
				h.Set("Content-Type", "application/json")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     h,
					Body:       io.NopCloser(strings.NewReader(`{"id":"msg_1","type":"message","role":"assistant","model":"kimi-k3.1-pro","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)),
					Request:    r,
				}, nil
			})}
			w := httptest.NewRecorder()
			srv.handleAnthropicMessages(w, httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body)))
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
			}
			if capturedPath != "/anthropic/v1/messages" {
				t.Fatalf("path = %q, want /anthropic/v1/messages", capturedPath)
			}
			if version == "" {
				t.Fatalf("Anthropic-Version header missing")
			}
			if tc.wantBearer {
				if auth != "Bearer test-key" || apiKey != "" {
					t.Fatalf("auth headers Authorization=%q x-api-key=%q", auth, apiKey)
				}
			} else if auth != "" || apiKey != "test-key" {
				t.Fatalf("auth headers Authorization=%q x-api-key=%q", auth, apiKey)
			}
			if tc.wantAdapted {
				if _, ok := captured["thinking"]; ok {
					t.Fatalf("thinking should be removed: %v", captured["thinking"])
				}
				if _, ok := captured["temperature"]; ok {
					t.Fatalf("temperature should be removed: %v", captured["temperature"])
				}
				if _, ok := captured["top_p"]; ok {
					t.Fatalf("top_p should be removed: %v", captured["top_p"])
				}
				if got := captured["tool_choice"].(map[string]any)["type"]; got != "any" {
					t.Fatalf("tool_choice type = %v, want any", got)
				}
				oc, _ := captured["output_config"].(map[string]any)
				if oc["effort"] != "high" {
					t.Fatalf("output_config.effort = %v, want high", oc["effort"])
				}
				if oc["format"] == nil {
					t.Fatalf("output_config.format should be kept")
				}
				if _, ok := oc["extra"]; ok {
					t.Fatalf("output_config.extra should be removed")
				}
				cc, _ := captured["cache_control"].(map[string]any)
				if cc["type"] != "ephemeral" || cc["ttl"] != "1h" {
					t.Fatalf("cache_control = %v", cc)
				}
				if n := countCacheMarkers(captured); n != 1 {
					t.Fatalf("cache markers = %d, want 1", n)
				}
				meta, _ := captured["metadata"].(map[string]any)
				if meta["user_id"] != "stable-user" {
					t.Fatalf("metadata = %v", meta)
				}
				assistant := captured["messages"].([]any)[1].(map[string]any)
				blocks := assistant["content"].([]any)
				thinking := blocks[0].(map[string]any)
				if thinking["thinking"] != "previous" || thinking["signature"] != "sig-1" {
					t.Fatalf("thinking block changed: %v", thinking)
				}
				toolUse := blocks[1].(map[string]any)
				if toolUse["type"] != "tool_use" || toolUse["id"] != "toolu_1" {
					t.Fatalf("tool_use block changed: %v", toolUse)
				}
			} else {
				if got := captured["tool_choice"].(map[string]any)["type"]; got != "tool" {
					t.Fatalf("tool_choice type = %v, want tool", got)
				}
				if _, ok := captured["cache_control"]; ok {
					t.Fatalf("top-level cache_control should be absent")
				}
				if n := countCacheMarkers(captured); n != 2 {
					t.Fatalf("cache markers = %d, want 2", n)
				}
				if _, ok := captured["thinking"]; !ok {
					t.Fatalf("thinking should be kept")
				}
			}
		})
	}
}

func TestGatewayBridgesAnthropicClientToMoonshotChat(t *testing.T) {
	cfg := newProviderTestConfig(service.ProviderConfig{
		Name:    "provider",
		BaseURL: "https://api.moonshot.cn/v1",
		APIKey:  "test-key",
		APIType: "openai",
		Models:  []string{"kimi-k3.1-pro"},
	})
	cfg.TokenFile = filepath.Join(t.TempDir(), "tokens.json")
	srv := NewServer(cfg)
	var capturedPath string
	var captured map[string]any
	var auth string
	srv.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		capturedPath = r.URL.Path
		auth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &captured)
		h := make(http.Header)
		h.Set("Content-Type", "application/json")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     h,
			Body: io.NopCloser(strings.NewReader(`{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"kimi-k3.1-pro",` +
				`"choices":[{"index":0,"message":{"role":"assistant","content":"ok","reasoning_content":"think"},"finish_reason":"stop"}],` +
				`"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"prompt_tokens_details":{"cached_tokens":30,"cache_write_tokens":40}}}`)),
			Request: r,
		}, nil
	})}
	body := `{"model":"kimi-k3.1-pro","max_tokens":512,"output_config":{"effort":"high"},` +
		`"system":[{"type":"text","text":"rules","cache_control":{"type":"ephemeral","ttl":"1h"}}],` +
		`"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]},` +
		`{"role":"assistant","content":[{"type":"thinking","thinking":"prev","signature":"sig"},{"type":"text","text":"ok"}]},` +
		`{"role":"user","content":"next"}]}`
	w := httptest.NewRecorder()
	srv.handleAnthropicMessages(w, httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	if capturedPath != "/v1/chat/completions" {
		t.Fatalf("path = %q, want /v1/chat/completions", capturedPath)
	}
	if auth != "Bearer test-key" {
		t.Fatalf("Authorization = %q", auth)
	}
	if n := countCacheMarkers(captured); n != 0 {
		t.Fatalf("cache markers = %d, want 0", n)
	}
	opts, _ := captured["prompt_cache_options"].(map[string]any)
	if opts["mode"] != "implicit" || opts["ttl"] != "1h" {
		t.Fatalf("prompt_cache_options = %v", opts)
	}
	if got := captured["reasoning_effort"]; got != "high" {
		t.Fatalf("reasoning_effort = %v, want high", got)
	}
	if got := captured["max_completion_tokens"]; got != float64(512) {
		t.Fatalf("max_completion_tokens = %v, want 512", got)
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	usage, _ := out["usage"].(map[string]any)
	if usage["input_tokens"] != float64(30) ||
		usage["cache_read_input_tokens"] != float64(30) ||
		usage["cache_creation_input_tokens"] != float64(40) ||
		usage["output_tokens"] != float64(20) {
		t.Fatalf("usage = %v", usage)
	}
	content, _ := out["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("content is empty")
	}
	var hasThinking, hasText bool
	for _, item := range content {
		block, _ := item.(map[string]any)
		switch block["type"] {
		case "thinking":
			hasThinking = block["thinking"] == "think"
		case "text":
			hasText = block["text"] == "ok"
		}
	}
	if !hasThinking || !hasText {
		t.Fatalf("content = %v, want thinking and text", content)
	}
}

func TestGatewayUsesStableCompressionForMoonshot(t *testing.T) {
	body := strings.Repeat("line of stable compression content\n", 40)
	msg := `{"role":"tool","tool_call_id":"t1","content":` + mustJSON(body) + `}`
	raw := []byte(`{"model":"kimi-k3.1-pro","messages":[` + msg + `,` + msg + `,` + msg + `]}`)
	for _, tc := range []struct {
		name           string
		baseURL        string
		vendor         string
		wantCompressed bool
	}{
		{name: "moonshot endpoint", baseURL: "https://api.moonshot.cn/v1", wantCompressed: false},
		{name: "other endpoint", baseURL: "https://api.example.com/v1", wantCompressed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newProviderTestConfig(service.ProviderConfig{
				Name:    "provider",
				BaseURL: tc.baseURL,
				APIKey:  "test-key",
				APIType: "openai",
				Vendor:  tc.vendor,
				Models:  []string{"kimi-k3.1-pro"},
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
					Body:       io.NopCloser(strings.NewReader(`{"id":"x","object":"chat.completion","created":1,"model":"kimi-k3.1-pro","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)),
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

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
