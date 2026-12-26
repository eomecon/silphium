package gemini

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestIsEndpoint(t *testing.T) {
	cases := []struct {
		url  string
		want bool
	}{
		{"https://generativelanguage.googleapis.com/v1beta/openai/", true},
		{"https://generativelanguage.googleapis.com", true},
		{"https://aiplatform.googleapis.com/v1", true},
		{"https://us-central1-aiplatform.googleapis.com/v1", true},
		{"https://llm-proxy.corp.example/v1", false},
		{"https://api.example.com/v1", false},
		{"", false},
		{"://bad", false},
	}
	for _, tc := range cases {
		if got := IsEndpoint(tc.url); got != tc.want {
			t.Errorf("IsEndpoint(%q) = %v, want %v", tc.url, got, tc.want)
		}
	}
}

func TestNormalizePath(t *testing.T) {
	cases := []struct {
		base string
		path string
		want string
	}{
		{"https://generativelanguage.googleapis.com/v1beta/openai/", "/v1/chat/completions", "/chat/completions"},
		{"https://generativelanguage.googleapis.com/v1beta/openai", "/v1/models", "/models"},
		{"https://generativelanguage.googleapis.com/v1beta/openai", "/v1/responses", "/responses"},
		{"https://generativelanguage.googleapis.com/v1beta", "/v1/chat/completions", "/openai/chat/completions"},
		{"https://generativelanguage.googleapis.com", "/v1/models", "/v1beta/openai/models"},
		{"https://proxy.example.com/gemini/v1beta/openai", "/v1/chat/completions", "/chat/completions"},
		{"https://generativelanguage.googleapis.com/custom", "/v1/chat/completions", "/v1/chat/completions"},
		{"https://api.example.com/v1beta/openai", "/v1/chat/completions", "/chat/completions"},
		{"https://api.example.com/v1", "/v1/chat/completions", "/v1/chat/completions"},
		{"https://generativelanguage.googleapis.com/v1beta/openai", "/v1beta/other", "/v1beta/other"},
		{"https://generativelanguage.googleapis.com/v1beta/openai", "/v1/messages", "/v1/messages"},
		{"https://generativelanguage.googleapis.com/v1beta/openai", "/v1/unknown", "/v1/unknown"},
		{"", "/v1/chat/completions", "/v1/chat/completions"},
		{"://bad", "/v1/chat/completions", "/v1/chat/completions"},
	}
	for _, tc := range cases {
		if got := NormalizePath(tc.base, tc.path); got != tc.want {
			t.Errorf("NormalizePath(%q, %q) = %q, want %q", tc.base, tc.path, got, tc.want)
		}
	}
}

func mustMap(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return m
}

func TestAdaptOpenAIReasoningEffort(t *testing.T) {
	cases := []struct {
		name   string
		model  string
		effort string
		want   string
	}{
		{"gemini4 carbon xhigh clamps to high", "gemini-4-carbon", "xhigh", "high"},
		{"gemini4 carbon minimal clamps to low", "gemini-4-carbon", "minimal", "low"},
		{"gemini4 carbon none survives as low", "gemini-4-carbon", "none", "low"},
		{"gemini4 neon xhigh allowed", "gemini-4-neon", "xhigh", "xhigh"},
		{"gemini4 neon minimal clamps to low", "gemini-4-neon", "minimal", "low"},
		{"gemini4 hydrogen xhigh allowed", "gemini-4-hydrogen", "xhigh", "xhigh"},
		{"helium minimal allowed", "gemini-helium", "minimal", "minimal"},
		{"helium xhigh allowed", "gemini-helium", "max", "xhigh"},
		{"allows provider prefix", "google/gemini-4-neon", "xhigh", "xhigh"},
		{"gemini3 flash minimal allowed", "gemini-3-flash-preview", "minimal", "minimal"},
		{"gemini3 flash xhigh clamps to high", "gemini-3-flash-preview", "xhigh", "high"},
		{"gemini3 pro medium falls to low", "gemini-3-pro-preview", "medium", "low"},
		{"gemini3 pro high allowed", "gemini-3-pro-preview", "high", "high"},
		{"gemini3 pro none falls to low", "gemini-3-pro-preview", "off", "low"},
		{"gemini25 none disables", "gemini-2.5-flash", "none", "none"},
		{"gemini25 minimal stays", "gemini-2.5-flash", "minimal", "minimal"},
		{"gemini25 medium stays", "gemini-2.5-pro", "medium", "medium"},
		{"gemini25 xhigh clamps to high", "gemini-2.5-pro", "xhigh", "high"},
		{"unknown model keeps canonical effort", "gemini-unknown", "max", "xhigh"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := map[string]any{"model": tc.model, "reasoning_effort": tc.effort}
			AdaptRequest("openai", tc.model, req)
			if got := req["reasoning_effort"]; got != tc.want {
				t.Fatalf("reasoning_effort = %#v, want %q", got, tc.want)
			}
		})
	}
}

func TestAdaptOpenAIThinkingSwitches(t *testing.T) {
	cases := []struct {
		name  string
		model string
		body  string
		want  any
	}{
		{"gemini3 disabled cannot turn off", "gemini-3-flash-preview", `{"model":"gemini-3-flash-preview","thinking":{"type":"disabled"}}`, "minimal"},
		{"gemini4 disabled falls to low", "gemini-4-neon", `{"model":"gemini-4-neon","thinking":{"type":"disabled"}}`, "low"},
		{"gemini25 disabled maps to none", "gemini-2.5-flash", `{"model":"gemini-2.5-flash","thinking":{"type":"disabled"}}`, "none"},
		{"gemini25 enable_thinking false", "gemini-2.5-flash", `{"model":"gemini-2.5-flash","enable_thinking":false}`, "none"},
		{"gemini25 zero budget disables", "gemini-2.5-flash", `{"model":"gemini-2.5-flash","thinking":{"type":"enabled","budget_tokens":0}}`, "none"},
		{"gemini3 budget maps to level", "gemini-3-flash-preview", `{"model":"gemini-3-flash-preview","thinking":{"type":"enabled","budget_tokens":4096}}`, "medium"},
		{"anthropic effort field maps", "gemini-4-neon", `{"model":"gemini-4-neon","output_config":{"effort":"xhigh"}}`, "xhigh"},
		{"responses effort field maps", "gemini-4-carbon", `{"model":"gemini-4-carbon","reasoning":{"effort":"xhigh"}}`, "high"},
		{"enabled without effort leaves default", "gemini-4-neon", `{"model":"gemini-4-neon","thinking":{"type":"enabled"}}`, nil},
		{"invalid effort removed", "gemini-4-neon", `{"model":"gemini-4-neon","reasoning_effort":"weird"}`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := mustMap(t, tc.body)
			AdaptRequest("openai", tc.model, req)
			got, ok := req["reasoning_effort"]
			if tc.want == nil {
				if ok {
					t.Fatalf("reasoning_effort = %#v, want absent", got)
				}
			} else if got != tc.want {
				t.Fatalf("reasoning_effort = %#v, want %q", got, tc.want)
			}
			for _, key := range []string{"thinking", "output_config", "reasoning", "enable_thinking", "thinking_budget", "preserve_thinking"} {
				if _, ok := req[key]; ok {
					t.Errorf("%s should be removed: %#v", key, req[key])
				}
			}
		})
	}
}

func TestAdaptOpenAIGoogleThinkingConfig(t *testing.T) {
	t.Run("gemini4 clamps thinking_level and drops reasoning_effort", func(t *testing.T) {
		req := mustMap(t, `{"model":"gemini-4-carbon","reasoning_effort":"low","extra_body":{"google":{"thinking_config":{"thinking_level":"xhigh","include_thoughts":true}}}}`)
		AdaptRequest("openai", "gemini-4-carbon", req)
		if _, ok := req["reasoning_effort"]; ok {
			t.Fatalf("reasoning_effort should be removed: %#v", req["reasoning_effort"])
		}
		cfg := req["extra_body"].(map[string]any)["google"].(map[string]any)["thinking_config"].(map[string]any)
		if cfg["thinking_level"] != "high" || cfg["include_thoughts"] != true {
			t.Fatalf("thinking_config = %#v", cfg)
		}
	})
	t.Run("gemini3 converts budget to thinking_level", func(t *testing.T) {
		req := mustMap(t, `{"model":"gemini-3-flash-preview","google":{"thinking_config":{"thinking_budget":16000}}}`)
		AdaptRequest("openai", "gemini-3-flash-preview", req)
		cfg := req["google"].(map[string]any)["thinking_config"].(map[string]any)
		if cfg["thinking_level"] != "high" {
			t.Fatalf("thinking_config = %#v", cfg)
		}
		if _, ok := cfg["thinking_budget"]; ok {
			t.Fatalf("thinking_budget should be removed: %#v", cfg)
		}
	})
	t.Run("gemini4 level drops conflicting budget", func(t *testing.T) {
		req := mustMap(t, `{"model":"gemini-4-neon","thinking_config":{"thinking_level":"xhigh","thinking_budget":2048}}`)
		AdaptRequest("openai", "gemini-4-neon", req)
		cfg := req["thinking_config"].(map[string]any)
		if cfg["thinking_level"] != "xhigh" {
			t.Fatalf("thinking_config = %#v", cfg)
		}
		if _, ok := cfg["thinking_budget"]; ok {
			t.Fatalf("thinking_budget should be removed: %#v", cfg)
		}
	})
	t.Run("gemini25 converts level to budget", func(t *testing.T) {
		req := mustMap(t, `{"model":"gemini-2.5-flash","extra_body":{"google":{"thinking_config":{"thinking_level":"high"}}}}`)
		AdaptRequest("openai", "gemini-2.5-flash", req)
		cfg := req["extra_body"].(map[string]any)["google"].(map[string]any)["thinking_config"].(map[string]any)
		if cfg["thinking_budget"] != float64(24576) {
			t.Fatalf("thinking_config = %#v", cfg)
		}
		if _, ok := cfg["thinking_level"]; ok {
			t.Fatalf("thinking_level should be removed: %#v", cfg)
		}
	})
	t.Run("gemini25 negative budget clamped", func(t *testing.T) {
		req := mustMap(t, `{"model":"gemini-2.5-flash","google":{"thinking_config":{"thinking_budget":-10}}}`)
		AdaptRequest("openai", "gemini-2.5-flash", req)
		cfg := req["google"].(map[string]any)["thinking_config"].(map[string]any)
		if cfg["thinking_budget"] != float64(0) {
			t.Fatalf("thinking_config = %#v", cfg)
		}
	})
}

func TestAdaptOpenAICleansFields(t *testing.T) {
	req := mustMap(t, `{"model":"gemini-4-neon","service_tier":"PRIORITY","thinking_budget":2048,"preserve_thinking":true,"chat_template_kwargs":{"enable_thinking":true},"messages":[`+
		`{"role":"developer","content":[{"type":"text","text":"rules","cache_control":{"type":"ephemeral"}}]},`+
		`{"role":"user","content":"hi","prompt_cache_breakpoint":{"mode":"explicit"}}]}`)
	AdaptRequest("openai", "gemini-4-neon", req)
	if req["service_tier"] != "priority" {
		t.Fatalf("service_tier = %#v", req["service_tier"])
	}
	if _, ok := req["thinking_budget"]; ok {
		t.Fatal("thinking_budget should be removed")
	}
	if _, ok := req["preserve_thinking"]; ok {
		t.Fatal("preserve_thinking should be removed")
	}
	if _, ok := req["chat_template_kwargs"]; ok {
		t.Fatalf("chat_template_kwargs should be removed: %#v", req["chat_template_kwargs"])
	}
	raw, _ := json.Marshal(req)
	if string(raw) == "" || contains(raw, "cache_control") || contains(raw, "prompt_cache_breakpoint") {
		t.Fatalf("cache markers remain: %s", raw)
	}
	msgs := req["messages"].([]any)
	if msgs[0].(map[string]any)["role"] != "system" {
		t.Fatalf("developer role not downgraded: %#v", msgs[0])
	}
	req["service_tier"] = "turbo"
	AdaptRequest("openai", "gemini-4-neon", req)
	if _, ok := req["service_tier"]; ok {
		t.Fatalf("invalid service_tier should be removed: %#v", req["service_tier"])
	}
}

func contains(raw []byte, needle string) bool {
	return strings.Contains(string(raw), needle)
}

func TestAdaptResponses(t *testing.T) {
	req := mustMap(t, `{"model":"gemini-4-carbon","reasoning_effort":"xhigh","reasoning":{"summary":"auto"},"thinking":{"type":"enabled"},"input":[{"role":"developer","content":"rules"}]}`)
	AdaptRequest("responses", "gemini-4-carbon", req)
	rsn := req["reasoning"].(map[string]any)
	if rsn["effort"] != "high" || rsn["summary"] != "auto" {
		t.Fatalf("reasoning = %#v", rsn)
	}
	if _, ok := req["reasoning_effort"]; ok {
		t.Fatal("reasoning_effort should be removed")
	}
	if _, ok := req["thinking"]; ok {
		t.Fatal("thinking should be removed")
	}
	if req["input"].([]any)[0].(map[string]any)["role"] != "system" {
		t.Fatalf("input role not downgraded: %#v", req["input"])
	}

	req = mustMap(t, `{"model":"gemini-4-neon","reasoning":{"summary":"detailed"}}`)
	AdaptRequest("responses", "gemini-4-neon", req)
	rsn = req["reasoning"].(map[string]any)
	if _, ok := rsn["effort"]; ok {
		t.Fatalf("effort should be absent: %#v", rsn)
	}
	if rsn["summary"] != "detailed" {
		t.Fatalf("summary lost: %#v", rsn)
	}

	req = mustMap(t, `{"model":"gemini-4-carbon","reasoning":{"effort":"low","summary":"auto"},"google":{"thinking_config":{"thinking_level":"xhigh"}}}`)
	AdaptRequest("responses", "gemini-4-carbon", req)
	rsn = req["reasoning"].(map[string]any)
	if _, ok := rsn["effort"]; ok {
		t.Fatalf("effort should defer to google config: %#v", rsn)
	}
	cfg := req["google"].(map[string]any)["thinking_config"].(map[string]any)
	if cfg["thinking_level"] != "high" {
		t.Fatalf("thinking_config = %#v", cfg)
	}

	req = mustMap(t, `{"model":"gemini-4-neon","reasoning":{"effort":"invalid","summary":"auto"}}`)
	AdaptRequest("responses", "gemini-4-neon", req)
	if rsn := req["reasoning"].(map[string]any); rsn["summary"] != "auto" {
		t.Fatalf("reasoning = %#v", rsn)
	}
}

func TestAdaptAnthropic(t *testing.T) {
	t.Run("gemini4 clamps effort and forces thinking", func(t *testing.T) {
		req := mustMap(t, `{"model":"gemini-4-carbon","max_tokens":64,"reasoning_effort":"none","thinking":{"type":"disabled"},"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]}`)
		AdaptRequest("anthropic", "gemini-4-carbon", req)
		thinking := req["thinking"].(map[string]any)
		if thinking["type"] != "enabled" {
			t.Fatalf("thinking = %#v", thinking)
		}
		oc := req["output_config"].(map[string]any)
		if oc["effort"] != "low" {
			t.Fatalf("output_config = %#v", oc)
		}
		if _, ok := req["reasoning_effort"]; ok {
			t.Fatal("reasoning_effort should be removed")
		}
		if contains(mustJSON(t, req), "cache_control") {
			t.Fatalf("cache markers remain: %+v", req)
		}
	})
	t.Run("gemini3 xhigh clamps high", func(t *testing.T) {
		req := mustMap(t, `{"model":"gemini-3-flash-preview","max_tokens":64,"output_config":{"effort":"xhigh"}}`)
		AdaptRequest("anthropic", "gemini-3-flash-preview", req)
		if oc := req["output_config"].(map[string]any); oc["effort"] != "high" {
			t.Fatalf("output_config = %#v", oc)
		}
	})
	t.Run("gemini25 maps effort to budget", func(t *testing.T) {
		req := mustMap(t, `{"model":"gemini-2.5-flash","max_tokens":64,"output_config":{"effort":"high"}}`)
		AdaptRequest("anthropic", "gemini-2.5-flash", req)
		thinking := req["thinking"].(map[string]any)
		if thinking["type"] != "enabled" || thinking["budget_tokens"] != 24576 {
			t.Fatalf("thinking = %#v", thinking)
		}
		if oc := req["output_config"].(map[string]any); oc["effort"] != "high" {
			t.Fatalf("output_config = %#v", oc)
		}
	})
	t.Run("gemini25 none disables thinking", func(t *testing.T) {
		req := mustMap(t, `{"model":"gemini-2.5-flash","max_tokens":64,"thinking":{"type":"enabled","budget_tokens":2048},"output_config":{"effort":"none"}}`)
		AdaptRequest("anthropic", "gemini-2.5-flash", req)
		thinking := req["thinking"].(map[string]any)
		if thinking["type"] != "disabled" || len(thinking) != 1 {
			t.Fatalf("thinking = %#v", thinking)
		}
		if _, ok := req["output_config"]; ok {
			t.Fatalf("output_config should be removed: %#v", req["output_config"])
		}
	})
	t.Run("unknown model keeps output effort only", func(t *testing.T) {
		req := mustMap(t, `{"model":"gemini-unknown","output_config":{"effort":"max"}}`)
		AdaptRequest("anthropic", "gemini-unknown", req)
		if oc := req["output_config"].(map[string]any); oc["effort"] != "xhigh" {
			t.Fatalf("output_config = %#v", oc)
		}
	})
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}
