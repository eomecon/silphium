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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGatewayAdaptsBailianRequests(t *testing.T) {
	long := strings.Repeat("a", 4200)
	body := `{"model":"qwen3.7-plus","reasoning_effort":"high","messages":[` +
		`{"role":"system","content":"` + long + `"},` +
		`{"role":"user","content":"hi"}]}`

	for _, tc := range []struct {
		name        string
		baseURL     string
		vendor      string
		modelVendor map[string]string
		wantPath    string
		wantBailian bool
	}{
		{name: "bailian endpoint", baseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", wantPath: "/compatible-mode/v1/chat/completions", wantBailian: true},
		{name: "other endpoint", baseURL: "https://api.example.com/v1", wantPath: "/v1/chat/completions", wantBailian: false},
		{name: "explicit bailian behind transparent proxy", baseURL: "https://llm-proxy.corp.example/v1", vendor: "bailian", wantPath: "/v1/chat/completions", wantBailian: true},
		{name: "explicit generic disables bailian rules", baseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", vendor: "generic", wantPath: "/compatible-mode/v1/chat/completions", wantBailian: false},
		{name: "model vendor override enables bailian", baseURL: "https://llm-proxy.corp.example/v1", vendor: "generic", modelVendor: map[string]string{"qwen3.7-plus": "bailian"}, wantPath: "/v1/chat/completions", wantBailian: true},
		{name: "model vendor override disables bailian", baseURL: "https://llm-proxy.corp.example/v1", vendor: "bailian", modelVendor: map[string]string{"qwen3.7-plus": "generic"}, wantPath: "/v1/chat/completions", wantBailian: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newProviderTestConfig(service.ProviderConfig{
				Name:         "provider",
				BaseURL:      tc.baseURL,
				APIKey:       "test-key",
				APIType:      "openai",
				Vendor:       tc.vendor,
				ModelVendors: tc.modelVendor,
				Models:       []string{"qwen3.7-plus"},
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
				resp := `{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"qwen3.7-plus","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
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
				t.Fatalf("upstream path = %q", capturedPath)
			}
			if capturedAuth != "Bearer test-key" {
				t.Fatalf("auth = %q", capturedAuth)
			}
			markers := countCacheMarkers(captured)
			if tc.wantBailian {
				if captured["reasoning_effort"] != nil || captured["thinking_budget"] != float64(16384) {
					t.Fatalf("reasoning not adapted: %+v", captured)
				}
				if markers != 2 {
					t.Fatalf("cache markers = %d, want 2: %+v", markers, captured)
				}
			} else {
				if captured["reasoning_effort"] != "high" || captured["thinking_budget"] != nil {
					t.Fatalf("non-Bailian request changed: %+v", captured)
				}
				if markers != 0 {
					t.Fatalf("non-Bailian request got cache markers: %+v", captured)
				}
			}
		})
	}
}

func countCacheMarkers(v any) int {
	n := 0
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if k == "cache_control" {
				n++
				continue
			}
			n += countCacheMarkers(child)
		}
	case []any:
		for _, child := range x {
			n += countCacheMarkers(child)
		}
	}
	return n
}

func TestGatewayUsesStableCompressionForBailian(t *testing.T) {
	body := strings.Repeat(`{"key":"value","n":123}`, 20)
	payload := map[string]any{
		"model": "qwen3.7-plus",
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
		{name: "bailian stable", baseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", wantCompressed: false},
		{name: "other sliding", baseURL: "https://api.example.com/v1", wantCompressed: true},
		{name: "explicit bailian proxy stable", baseURL: "https://llm-proxy.corp.example/v1", vendor: "bailian", wantCompressed: false},
		{name: "explicit generic on bailian sliding", baseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", vendor: "generic", wantCompressed: true},
		{name: "model vendor override bailian stable", baseURL: "https://llm-proxy.corp.example/v1", vendor: "generic", modelVendor: map[string]string{"qwen3.7-plus": "bailian"}, wantCompressed: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newProviderTestConfig(service.ProviderConfig{
				Name:         "provider",
				BaseURL:      tc.baseURL,
				APIKey:       "test-key",
				APIType:      "openai",
				Vendor:       tc.vendor,
				ModelVendors: tc.modelVendor,
				Models:       []string{"qwen3.7-plus"},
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
					Body:       io.NopCloser(strings.NewReader(`{"id":"x","object":"chat.completion","created":1,"model":"qwen3.7-plus","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)),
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
