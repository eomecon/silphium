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

func TestGatewayAdaptsMiniMaxOpenAIRequests(t *testing.T) {
	body := `{"model":"MiniMax-M4","reasoning_effort":"none","tool_choice":"required","n":2,"temperature":0.2,"top_p":0.2,"service_tier":"priority","messages":[` +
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
		{
			name:        "minimax.cn endpoint",
			baseURL:     "https://api.minimax.cn/v1",
			wantAdapted: true,
			wantPath:    "/v1/chat/completions",
		},
		{
			name:        "minimaxi.com endpoint",
			baseURL:     "https://api.minimaxi.com/v1",
			wantAdapted: true,
			wantPath:    "/v1/chat/completions",
		},
		{
			name:        "other endpoint",
			baseURL:     "https://api.example.com/v1",
			wantAdapted: false,
			wantPath:    "/v1/chat/completions",
		},
		{
			name:        "explicit minimax behind transparent proxy",
			baseURL:     "https://llm-proxy.corp.example/v1",
			vendor:      "minimax",
			wantAdapted: true,
			wantPath:    "/v1/chat/completions",
		},
		{
			name:        "explicit generic disables minimax rules",
			baseURL:     "https://api.minimax.cn/v1",
			vendor:      "generic",
			wantAdapted: false,
			wantPath:    "/v1/chat/completions",
		},
		{
			name:        "model vendor override enables minimax",
			baseURL:     "https://llm-proxy.corp.example/v1",
			vendor:      "generic",
			modelVendor: map[string]string{"MiniMax-M4": "minimax"},
			wantAdapted: true,
			wantPath:    "/v1/chat/completions",
		},
		{
			name:        "model vendor override disables minimax",
			baseURL:     "https://api.minimax.cn/v1",
			vendor:      "auto",
			modelVendor: map[string]string{"MiniMax-M4": "generic"},
			wantAdapted: false,
			wantPath:    "/v1/chat/completions",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newProviderTestConfig(service.ProviderConfig{
				Name:         "provider",
				BaseURL:      tc.baseURL,
				APIKey:       "test-key",
				APIType:      "openai",
				Vendor:       tc.vendor,
				ModelVendors: tc.modelVendor,
				Models:       []string{"MiniMax-M4"},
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
				resp := `{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"MiniMax-M4","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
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
				thinking, _ := captured["thinking"].(map[string]any)
				if thinking["type"] != "adaptive" {
					t.Fatalf("thinking = %#v", captured["thinking"])
				}
				if captured["reasoning_effort"] != "low" {
					t.Fatalf("reasoning_effort = %#v, want low", captured["reasoning_effort"])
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
				if n, ok := captured["n"].(float64); !ok || n != 1 {
					t.Fatalf("n = %#v, want 1", captured["n"])
				}
				for _, key := range []string{"temperature", "top_p", "service_tier"} {
					if _, ok := captured[key]; ok {
						t.Fatalf("%s = %#v, want removed", key, captured[key])
					}
				}
			} else {
				if captured["reasoning_effort"] != "none" {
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
				if captured["service_tier"] != "priority" {
					t.Fatalf("service_tier changed: %#v", captured["service_tier"])
				}
			}
		})
	}
}

func TestGatewayAdaptsMiniMaxAnthropicMessages(t *testing.T) {
	body := `{"model":"MiniMax-M4","max_tokens":64,"thinking":{"type":"enabled","budget_tokens":1024,"display":"omitted"},"output_config":{"effort":"high"},"tool_choice":{"type":"any"},"temperature":0.3,"top_p":0.7,"service_tier":"priority","messages":[` +
		`{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]}`
	cfg := newProviderTestConfig(service.ProviderConfig{
		Name:    "minimax",
		BaseURL: "https://api.minimax.cn/anthropic",
		APIKey:  "test-key",
		APIType: "anthropic",
		Vendor:  "auto",
		Models:  []string{"MiniMax-M4"},
	})
	cfg.TokenFile = filepath.Join(t.TempDir(), "tokens.json")
	srv := NewServer(cfg)
	var captured map[string]any
	var capturedPath, capturedKey, capturedVersion string
	srv.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		capturedPath = r.URL.Path
		capturedKey = r.Header.Get("x-api-key")
		capturedVersion = r.Header.Get("Anthropic-Version")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &captured)
		resp := `{"id":"msg_1","type":"message","role":"assistant","model":"MiniMax-M4","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`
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
	if capturedPath != "/anthropic/v1/messages" {
		t.Fatalf("upstream path = %q, want /anthropic/v1/messages", capturedPath)
	}
	if capturedKey != "test-key" {
		t.Fatalf("x-api-key = %q", capturedKey)
	}
	if capturedVersion == "" {
		t.Fatal("Anthropic-Version header is missing")
	}
	thinking, _ := captured["thinking"].(map[string]any)
	if thinking["type"] != "adaptive" || len(thinking) != 1 {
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
	for _, key := range []string{"temperature", "top_p", "service_tier"} {
		if _, ok := captured[key]; ok {
			t.Fatalf("%s = %#v, want removed", key, captured[key])
		}
	}
}

func TestGatewayUsesStableCompressionForMiniMax(t *testing.T) {
	cfg := newProviderTestConfig(service.ProviderConfig{
		Name:    "minimax",
		BaseURL: "https://api.minimax.cn/v1",
		APIKey:  "test-key",
		APIType: "openai",
		Vendor:  "auto",
		Models:  []string{"MiniMax-M4"},
	})
	cfg.TokenFile = filepath.Join(t.TempDir(), "tokens.json")
	srv := NewServer(cfg)
	first := json.RawMessage(`{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"MiniMax-M4","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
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
		body := `{"model":"MiniMax-M4","messages":[` +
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
