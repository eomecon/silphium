package moonshot

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestIsEndpoint(t *testing.T) {
	tests := []struct {
		url  string
		want bool
	}{
		{"https://api.moonshot.cn/v1", true},
		{"https://api.moonshot.ai/anthropic", true},
		{"https://api.kimi.ai/coding/", true},
		{"https://MOONSHOT.CN/v1", true},
		{"https://gateway.proxy.example.com", false},
		{"https://api.moonshot.cn.evil.com/v1", false},
		{"https://api.openai.com/v1", false},
		{"", false},
		{"not a url", false},
	}
	for _, tt := range tests {
		if got := IsEndpoint(tt.url); got != tt.want {
			t.Errorf("IsEndpoint(%q) = %v, want %v", tt.url, got, tt.want)
		}
	}
}

func TestAdaptChatK3(t *testing.T) {
	longStop := strings.Repeat("stop", 12)
	req := map[string]any{
		"model":                   "kimi-k3.1-pro-highspeed",
		"temperature":             0.7,
		"top_p":                   0.9,
		"top_k":                   40,
		"n":                       2,
		"presence_penalty":        0.1,
		"frequency_penalty":       0.2,
		"logit_bias":              map[string]any{"123": 1},
		"seed":                    7,
		"service_tier":            "default",
		"user":                    "u1",
		"max_tokens":              2000000,
		"reasoning_effort":        "MEDIUM",
		"enable_thinking":         true,
		"thinking_budget":         2048,
		"preserve_thinking":       true,
		"chat_template_kwargs":    map[string]any{"enable_thinking": false},
		"prompt_cache_key":        "session-1",
		"prompt_cache_breakpoint": true,
		"stop":                    []any{"", longStop, "one", "two", "three", "four", "five"},
		"tool_choice":             map[string]any{"type": "tool", "name": "lookup"},
		"response_format":         map[string]any{"type": "json_object"},
		"tools": []any{
			map[string]any{
				"type":     "function",
				"function": map[string]any{"name": "lookup", "cache_control": map[string]any{"type": "ephemeral"}},
			},
		},
		"messages": []any{
			map[string]any{"role": "developer", "content": "rules"},
			map[string]any{
				"role":              "assistant",
				"content":           "thinking...",
				"reasoning_content": "kept reasoning",
				"encrypted_content": "drop me",
				"tool_calls": []any{
					map[string]any{
						"id":       "call_1",
						"type":     "function",
						"function": map[string]any{"name": "lookup", "arguments": "{}"},
					},
				},
			},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{
						"type":          "text",
						"text":          "hello",
						"cache_control": map[string]any{"type": "ephemeral", "ttl": "1h"},
					},
					map[string]any{
						"type":          "text",
						"text":          "world",
						"cache_control": map[string]any{"type": "ephemeral", "ttl": "5m"},
					},
				},
			},
		},
	}

	AdaptRequest("openai", "kimi-k3.1-pro-highspeed", req)

	if got := req["reasoning_effort"]; got != "high" {
		t.Fatalf("reasoning_effort = %v, want high", got)
	}
	for _, key := range []string{
		"temperature", "top_p", "top_k", "n", "presence_penalty", "frequency_penalty",
		"logit_bias", "seed", "service_tier", "user", "max_tokens", "enable_thinking",
		"thinking_budget", "preserve_thinking", "chat_template_kwargs", "thinking",
	} {
		if _, ok := req[key]; ok {
			t.Errorf("%s should be removed", key)
		}
	}
	if got := req["max_completion_tokens"]; got != k3MaxOutputTokens {
		t.Errorf("max_completion_tokens = %v, want %d", got, k3MaxOutputTokens)
	}
	if req["prompt_cache_key"] != "session-1" {
		t.Errorf("prompt_cache_key lost: %v", req["prompt_cache_key"])
	}
	opts, ok := req["prompt_cache_options"].(map[string]any)
	if !ok {
		t.Fatalf("prompt_cache_options = %#v", req["prompt_cache_options"])
	}
	if opts["mode"] != "implicit" || opts["ttl"] != "1h" {
		t.Errorf("prompt_cache_options = %#v, want implicit/1h", opts)
	}
	if _, ok := req["prompt_cache_breakpoint"]; ok {
		t.Error("prompt_cache_breakpoint not stripped")
	}
	if countMarkers(req) != 0 {
		t.Errorf("found %d cache_control markers", countMarkers(req))
	}

	choice, ok := req["tool_choice"].(map[string]any)
	if !ok || choice["type"] != "function" {
		t.Fatalf("tool_choice = %#v", req["tool_choice"])
	}
	fn, _ := choice["function"].(map[string]any)
	if fn["name"] != "lookup" {
		t.Errorf("tool_choice function = %#v", choice)
	}

	stops, ok := req["stop"].([]any)
	if !ok {
		t.Fatalf("stop = %#v", req["stop"])
	}
	if len(stops) != maxStopItems {
		t.Errorf("len(stop) = %d, want %d", len(stops), maxStopItems)
	}
	for _, item := range stops {
		s := item.(string)
		if s == "" || len(s) > maxStopBytes {
			t.Errorf("invalid stop item %q (len %d)", s, len(s))
		}
	}

	messages := req["messages"].([]any)
	if messages[0].(map[string]any)["role"] != "system" {
		t.Errorf("developer role not downgraded: %#v", messages[0])
	}
	assistant := messages[1].(map[string]any)
	if assistant["reasoning_content"] != "kept reasoning" {
		t.Errorf("assistant reasoning_content lost: %#v", assistant)
	}
	if _, ok := assistant["encrypted_content"]; ok {
		t.Error("assistant encrypted_content not stripped")
	}
	if calls, ok := assistant["tool_calls"].([]any); !ok || len(calls) != 1 {
		t.Errorf("assistant tool_calls lost: %#v", assistant["tool_calls"])
	}
}

func TestAdaptChatK3EffortMatrix(t *testing.T) {
	tests := []struct {
		name string
		req  map[string]any
		want string
	}{
		{"default omitted", map[string]any{}, ""},
		{"low", map[string]any{"reasoning_effort": "low"}, "low"},
		{"minimal maps low", map[string]any{"reasoning_effort": "minimal"}, "low"},
		{"medium maps high", map[string]any{"reasoning_effort": "medium"}, "high"},
		{"high", map[string]any{"reasoning_effort": "high"}, "high"},
		{"xhigh maps max", map[string]any{"reasoning_effort": "xhigh"}, "max"},
		{"max", map[string]any{"reasoning_effort": "max"}, "max"},
		{"none maps low", map[string]any{"reasoning_effort": "none"}, "low"},
		{"thinking disabled maps low", map[string]any{"thinking": map[string]any{"type": "disabled"}}, "low"},
		{"enable_thinking false maps low", map[string]any{"enable_thinking": false}, "low"},
		{"unknown effort omitted", map[string]any{"reasoning_effort": "bogus"}, ""},
		{"anthropic output_config", map[string]any{"output_config": map[string]any{"effort": "high"}}, "high"},
		{"disabled overrides effort", map[string]any{
			"thinking":         map[string]any{"type": "disabled"},
			"reasoning_effort": "max",
		}, "low"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.req["model"] = "kimi-k3"
			AdaptRequest("openai", "kimi-k3", tt.req)
			got, _ := tt.req["reasoning_effort"].(string)
			if got != tt.want {
				t.Errorf("reasoning_effort = %q, want %q", got, tt.want)
			}
			if _, ok := tt.req["thinking"]; ok {
				t.Error("thinking must not be sent to K3")
			}
		})
	}
}

func TestAdaptChatK2Thinking(t *testing.T) {
	tests := []struct {
		name  string
		model string
		req   map[string]any
		want  map[string]any
	}{
		{
			name:  "k2.6 enabled default omitted",
			model: "kimi-k2.6",
			req:   map[string]any{},
			want:  nil,
		},
		{
			name:  "k2.6 thinking disabled",
			model: "kimi-k2.6",
			req:   map[string]any{"thinking": map[string]any{"type": "disabled"}},
			want:  map[string]any{"type": "disabled"},
		},
		{
			name:  "k2.6 thinking enabled",
			model: "kimi-k2.6",
			req:   map[string]any{"thinking": map[string]any{"type": "enabled"}},
			want:  map[string]any{"type": "enabled"},
		},
		{
			name:  "k2.6 preserve thinking",
			model: "kimi-k2.6",
			req:   map[string]any{"thinking": map[string]any{"type": "enabled"}, "preserve_thinking": true},
			want:  map[string]any{"type": "enabled", "keep": "all"},
		},
		{
			name:  "k2.6 disabled drops keep",
			model: "kimi-k2.6",
			req:   map[string]any{"thinking": map[string]any{"type": "disabled", "keep": "all"}},
			want:  map[string]any{"type": "disabled"},
		},
		{
			name:  "k2.6 effort none disables",
			model: "kimi-k2.6",
			req:   map[string]any{"reasoning_effort": "none"},
			want:  map[string]any{"type": "disabled"},
		},
		{
			name:  "k2.6 effort high enables",
			model: "kimi-k2.6",
			req:   map[string]any{"reasoning_effort": "high"},
			want:  map[string]any{"type": "enabled"},
		},
		{
			name:  "k2.6 enable false disables",
			model: "kimi-k2.6",
			req:   map[string]any{"enable_thinking": false},
			want:  map[string]any{"type": "disabled"},
		},
		{
			name:  "k2.7 cannot disable",
			model: "kimi-k2.7-code",
			req:   map[string]any{"thinking": map[string]any{"type": "disabled"}},
			want:  map[string]any{"type": "enabled"},
		},
		{
			name:  "k2.7 highspeed preserve",
			model: "kimi-k2.7-code-highspeed",
			req:   map[string]any{"reasoning_effort": "high", "preserve_thinking": true},
			want:  map[string]any{"type": "enabled", "keep": "all"},
		},
		{
			name:  "k2.7 no control omitted",
			model: "kimi-k2.7-code",
			req:   map[string]any{},
			want:  nil,
		},
		{
			name:  "k2.7 invalid keep ignored",
			model: "kimi-k2.7-code",
			req:   map[string]any{"thinking": map[string]any{"type": "enabled", "keep": "bogus"}},
			want:  map[string]any{"type": "enabled"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.req["model"] = tt.model
			AdaptRequest("openai", tt.model, tt.req)
			got, ok := tt.req["thinking"].(map[string]any)
			if tt.want == nil {
				if ok {
					t.Fatalf("thinking = %#v, want absent", got)
				}
			} else {
				if !ok {
					t.Fatalf("thinking = %#v, want %#v", tt.req["thinking"], tt.want)
				}
				if len(got) != len(tt.want) {
					t.Errorf("thinking = %#v, want %#v", got, tt.want)
				}
				for k, v := range tt.want {
					if got[k] != v {
						t.Errorf("thinking[%q] = %v, want %v", k, got[k], v)
					}
				}
			}
			if _, ok := tt.req["reasoning_effort"]; ok {
				t.Error("reasoning_effort should not be sent to K2")
			}
		})
	}
}

func TestAdaptChatCommonRules(t *testing.T) {
	req := map[string]any{
		"model": "kimi-k2.6",
		"messages": []any{
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{
						"type":          "text",
						"text":          "hi",
						"cache_control": map[string]any{"type": "ephemeral"},
					},
				},
			},
		},
		"max_completion_tokens": 0,
		"stop":                  "abcdefghijklmnopqrstuvwxyz0123456789",
		"tool_choice":           "any",
	}
	AdaptRequest("openai", "kimi-k2.6", req)
	if req["max_completion_tokens"] != 1 {
		t.Errorf("max_completion_tokens = %v, want 1", req["max_completion_tokens"])
	}
	if req["stop"] != strings.Repeat("abcdefghijklmnopqrstuvwxyz012345", 1) {
		t.Errorf("stop = %q", req["stop"])
	}
	if req["tool_choice"] != "required" {
		t.Errorf("tool_choice = %v, want required", req["tool_choice"])
	}
	opts, ok := req["prompt_cache_options"].(map[string]any)
	if !ok || opts["mode"] != "implicit" || opts["ttl"] != "5m" {
		t.Errorf("prompt_cache_options = %#v, want implicit/5m", req["prompt_cache_options"])
	}
	if countMarkers(req) != 0 {
		t.Error("nested cache_control not stripped")
	}
}

func TestAdaptChatToolChoiceForms(t *testing.T) {
	tests := []struct {
		name string
		in   any
		want any
		keep bool
	}{
		{"auto", "auto", "auto", true},
		{"none", "none", "none", true},
		{"required", "required", "required", true},
		{"any", "any", "required", true},
		{"anthropic auto map", map[string]any{"type": "auto"}, "auto", true},
		{"anthropic tool map", map[string]any{"type": "tool", "name": "calc"}, map[string]any{
			"type":     "function",
			"function": map[string]any{"name": "calc"},
		}, true},
		{"openai function map", map[string]any{
			"type":     "function",
			"function": map[string]any{"name": "calc", "strict": true},
		}, map[string]any{
			"type":     "function",
			"function": map[string]any{"name": "calc"},
		}, true},
		{"invalid", map[string]any{"type": "weird"}, nil, false},
		{"invalid string", "weird", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := map[string]any{"model": "kimi-k3", "tool_choice": tt.in}
			AdaptRequest("openai", "kimi-k3", req)
			got, ok := req["tool_choice"]
			if !tt.keep {
				if ok {
					t.Fatalf("tool_choice = %#v, want removed", got)
				}
				return
			}
			if !ok {
				t.Fatalf("tool_choice missing, want %#v", tt.want)
			}
			assertEqualValue(t, got, tt.want)
		})
	}
}

func TestAdaptResponsesK3(t *testing.T) {
	req := map[string]any{
		"model":        "kimi-k3.1-pro",
		"instructions": "be nice",
		"input": []any{
			map[string]any{"role": "system", "content": "rules"},
			map[string]any{"role": "developer", "content": "dev rules"},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{
						"type":          "input_text",
						"text":          "hello",
						"cache_control": map[string]any{"type": "ephemeral", "ttl": "1h"},
					},
				},
			},
		},
		"temperature":             0.5,
		"top_p":                   0.8,
		"top_k":                   10,
		"n":                       2,
		"service_tier":            "default",
		"max_tokens":              2000000,
		"reasoning_effort":        "medium",
		"thinking":                map[string]any{"type": "enabled"},
		"output_config":           map[string]any{"format": "drop"},
		"enable_thinking":         true,
		"tool_choice":             map[string]any{"type": "function", "name": "calc"},
		"prompt_cache_key":        "resp-session",
		"prompt_cache_breakpoint": map[string]any{"type": "ephemeral"},
		"text":                    map[string]any{"format": map[string]any{"type": "json_schema"}},
	}
	AdaptRequest("responses", "kimi-k3.1-pro", req)

	reasoning, ok := req["reasoning"].(map[string]any)
	if !ok || reasoning["effort"] != "high" {
		t.Fatalf("reasoning = %#v, want effort high", req["reasoning"])
	}
	for _, key := range []string{
		"temperature", "top_p", "top_k", "n", "service_tier", "max_tokens",
		"reasoning_effort", "thinking", "output_config", "enable_thinking",
		"prompt_cache_breakpoint",
	} {
		if _, ok := req[key]; ok {
			t.Errorf("%s should be removed", key)
		}
	}
	if req["max_output_tokens"] != k3MaxOutputTokens {
		t.Errorf("max_output_tokens = %v, want %d", req["max_output_tokens"], k3MaxOutputTokens)
	}
	if req["tool_choice"] != "auto" {
		t.Errorf("tool_choice = %v, want auto", req["tool_choice"])
	}
	opts, ok := req["prompt_cache_options"].(map[string]any)
	if !ok || opts["mode"] != "implicit" || opts["ttl"] != "1h" {
		t.Errorf("prompt_cache_options = %#v", req["prompt_cache_options"])
	}
	if countMarkers(req) != 0 {
		t.Error("cache markers not stripped")
	}
	input := req["input"].([]any)
	if input[0].(map[string]any)["role"] != "developer" {
		t.Errorf("system role not normalized: %#v", input[0])
	}
	if input[1].(map[string]any)["role"] != "developer" {
		t.Errorf("developer role changed: %#v", input[1])
	}
}

func TestAdaptResponsesK3Controls(t *testing.T) {
	tests := []struct {
		name string
		req  map[string]any
		want string
	}{
		{"default omitted", map[string]any{}, ""},
		{"effort medium", map[string]any{"reasoning": map[string]any{"effort": "medium"}}, "high"},
		{"thinking disabled", map[string]any{"thinking": map[string]any{"type": "disabled"}}, "low"},
		{"enable false", map[string]any{"enable_thinking": false}, "low"},
		{"invalid effort omitted", map[string]any{"reasoning_effort": "bogus"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.req["model"] = "kimi-k3"
			AdaptRequest("responses", "kimi-k3", tt.req)
			got := ""
			if reasoning, ok := tt.req["reasoning"].(map[string]any); ok {
				got, _ = reasoning["effort"].(string)
				if len(reasoning) != 1 {
					t.Errorf("unexpected reasoning fields: %#v", reasoning)
				}
			}
			if got != tt.want {
				t.Errorf("reasoning.effort = %q, want %q", got, tt.want)
			}
		})
	}
	req := map[string]any{"model": "kimi-k3", "tool_choice": "auto"}
	AdaptRequest("responses", "kimi-k3", req)
	if req["tool_choice"] != "auto" {
		t.Errorf("auto tool_choice changed: %#v", req["tool_choice"])
	}
}

func TestAdaptAnthropicK3(t *testing.T) {
	longStop := strings.Repeat("界", 20)
	req := map[string]any{
		"model": "kimi-k3.1-pro",
		"system": []any{
			map[string]any{
				"type":          "text",
				"text":          "rules",
				"cache_control": map[string]any{"type": "ephemeral", "ttl": "1h"},
			},
		},
		"messages": []any{
			map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{
						"type":      "thinking",
						"thinking":  "plan",
						"signature": "sig-exact",
					},
					map[string]any{"type": "text", "text": "answer"},
					map[string]any{
						"type": "tool_use", "id": "toolu_1", "name": "calc", "input": map[string]any{"x": 1},
					},
				},
			},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{
						"type": "tool_result", "tool_use_id": "toolu_1",
						"content":       "42",
						"cache_control": map[string]any{"type": "ephemeral", "ttl": "5m"},
					},
				},
			},
		},
		"metadata":                map[string]any{"user_id": "user-123"},
		"temperature":             0.5,
		"top_p":                   0.9,
		"top_k":                   20,
		"service_tier":            "auto",
		"thinking":                map[string]any{"type": "enabled"},
		"reasoning_effort":        "low",
		"enable_thinking":         true,
		"preserve_thinking":       true,
		"prompt_cache_breakpoint": true,
		"output_config": map[string]any{
			"effort": "MEDIUM",
			"format": map[string]any{"type": "json_schema"},
			"extra":  "drop",
		},
		"tool_choice": map[string]any{"type": "tool", "name": "calc"},
		"stop_sequences": []any{
			longStop, "a", "b", "c", "d", "e", "f",
		},
	}
	AdaptRequest("anthropic", "kimi-k3.1-pro", req)

	if _, ok := req["max_tokens"]; !ok || req["max_tokens"] != defaultAnthropicMaxToken {
		t.Errorf("max_tokens = %v, want %d", req["max_tokens"], defaultAnthropicMaxToken)
	}
	for _, key := range []string{
		"temperature", "top_p", "top_k", "service_tier", "thinking",
		"reasoning_effort", "enable_thinking", "preserve_thinking", "prompt_cache_breakpoint",
	} {
		if _, ok := req[key]; ok {
			t.Errorf("%s should be removed", key)
		}
	}
	oc, ok := req["output_config"].(map[string]any)
	if !ok || oc["effort"] != "high" || oc["format"] == nil {
		t.Fatalf("output_config = %#v", req["output_config"])
	}
	if _, ok := oc["extra"]; ok {
		t.Errorf("output_config extra field not removed: %#v", oc)
	}
	cc, ok := req["cache_control"].(map[string]any)
	if !ok || cc["type"] != "ephemeral" || cc["ttl"] != "1h" {
		t.Fatalf("cache_control = %#v, want ephemeral/1h", req["cache_control"])
	}
	if countMarkers(req) != 1 {
		t.Errorf("cache markers = %d, want only top-level marker", countMarkers(req))
	}
	if countMarkers(req["messages"]) != 0 || countMarkers(req["system"]) != 0 {
		t.Error("nested Anthropic cache markers not stripped")
	}
	choice, ok := req["tool_choice"].(map[string]any)
	if !ok || choice["type"] != "any" {
		t.Errorf("tool_choice = %#v, want any", req["tool_choice"])
	}
	stops, ok := req["stop_sequences"].([]any)
	if !ok || len(stops) != maxStopItems {
		t.Fatalf("stop_sequences = %#v", req["stop_sequences"])
	}
	for _, item := range stops {
		s := item.(string)
		if len(s) > maxStopBytes || !utf8.ValidString(s) {
			t.Errorf("invalid stop sequence %q len=%d", s, len(s))
		}
	}
	if req["metadata"].(map[string]any)["user_id"] != "user-123" {
		t.Errorf("metadata changed: %#v", req["metadata"])
	}
	msgs := req["messages"].([]any)
	blocks := msgs[0].(map[string]any)["content"].([]any)
	thinking := blocks[0].(map[string]any)
	if thinking["thinking"] != "plan" || thinking["signature"] != "sig-exact" {
		t.Errorf("thinking block/signature not preserved: %#v", thinking)
	}
	if blocks[2].(map[string]any)["type"] != "tool_use" {
		t.Errorf("tool_use block lost: %#v", blocks[2])
	}
}

func TestAdaptAnthropicK2AndControls(t *testing.T) {
	req := map[string]any{
		"model":         "kimi-k3",
		"messages":      []any{},
		"max_tokens":    0,
		"output_config": map[string]any{"effort": "high", "format": map[string]any{"type": "json_schema"}},
		"thinking":      map[string]any{"type": "disabled"},
	}
	AdaptRequest("anthropic", "kimi-k3", req)
	if req["max_tokens"] != 1 {
		t.Errorf("max_tokens = %v, want 1", req["max_tokens"])
	}
	oc := req["output_config"].(map[string]any)
	if oc["effort"] != "low" {
		t.Errorf("output_config.effort = %v, want low", oc["effort"])
	}
	if _, ok := oc["format"]; !ok {
		t.Error("output_config.format lost")
	}
	if _, ok := req["cache_control"]; ok {
		t.Error("cache_control should stay absent without markers")
	}

	k2 := map[string]any{
		"model":         "kimi-k2.6",
		"messages":      []any{},
		"output_config": map[string]any{"effort": "high", "format": map[string]any{"type": "json_schema"}},
		"thinking":      map[string]any{"type": "enabled"},
	}
	AdaptRequest("anthropic", "kimi-k2.6", k2)
	oc = k2["output_config"].(map[string]any)
	if _, ok := oc["effort"]; ok {
		t.Errorf("K2 should not receive output_config.effort: %#v", oc)
	}
	if _, ok := oc["format"]; !ok {
		t.Error("K2 format lost")
	}
	if _, ok := k2["thinking"]; ok {
		t.Error("K2 Anthropic thinking field must be removed")
	}
}

func TestAdaptAnthropicToolChoiceAndCache(t *testing.T) {
	tests := []struct {
		name string
		in   any
		want map[string]any
		keep bool
	}{
		{"auto string", "auto", map[string]any{"type": "auto"}, true},
		{"any string", "any", map[string]any{"type": "any"}, true},
		{"none string", "none", map[string]any{"type": "none"}, true},
		{"tool object", map[string]any{"type": "tool", "name": "x"}, map[string]any{"type": "any"}, true},
		{"invalid", map[string]any{"type": "weird"}, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := map[string]any{"model": "kimi-k3", "messages": []any{}, "tool_choice": tt.in}
			AdaptRequest("anthropic", "kimi-k3", req)
			got, ok := req["tool_choice"].(map[string]any)
			if !tt.keep {
				if ok {
					t.Fatalf("tool_choice = %#v, want removed", got)
				}
				return
			}
			if !ok {
				t.Fatalf("tool_choice = %#v, want %#v", req["tool_choice"], tt.want)
			}
			assertEqualValue(t, got, tt.want)
		})
	}

	req := map[string]any{
		"model":    "kimi-k3",
		"messages": []any{},
		"cache_control": map[string]any{
			"type": "ephemeral",
			"ttl":  "5m",
		},
	}
	AdaptRequest("anthropic", "kimi-k3", req)
	cc := req["cache_control"].(map[string]any)
	if cc["type"] != "ephemeral" || cc["ttl"] != "5m" {
		t.Errorf("top-level cache_control = %#v", cc)
	}
}

func TestUnknownModelAndReasoningReplay(t *testing.T) {
	req := map[string]any{
		"model": "moonshot-v1-8k",
		"messages": []any{
			map[string]any{
				"role":              "assistant",
				"content":           "ok",
				"reasoning_content": "older reasoning",
			},
		},
		"thinking":         map[string]any{"type": "enabled"},
		"reasoning_effort": "high",
		"output_config":    map[string]any{"effort": "high"},
	}
	AdaptRequest("openai", "moonshot-v1-8k", req)
	for _, key := range []string{"thinking", "reasoning_effort", "output_config"} {
		if _, ok := req[key]; ok {
			t.Errorf("unknown family should strip %s", key)
		}
	}
	msg := req["messages"].([]any)[0].(map[string]any)
	if msg["reasoning_content"] != "older reasoning" {
		t.Errorf("reasoning_content lost: %#v", msg)
	}

	prefixed := map[string]any{"model": "moonshot/kimi-k3", "reasoning_effort": "max"}
	AdaptRequest("openai", "moonshot/kimi-k3", prefixed)
	if prefixed["reasoning_effort"] != "max" {
		t.Errorf("prefixed model not detected as K3: %#v", prefixed)
	}
}

func assertEqualValue(t *testing.T, got, want any) {
	t.Helper()
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok || len(g) != len(w) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
		for k, v := range w {
			assertEqualValue(t, g[k], v)
		}
	default:
		if got != want {
			t.Errorf("got %#v, want %#v", got, want)
		}
	}
}

func countMarkers(v any) int {
	count := 0
	var walk func(any)
	walk = func(node any) {
		switch x := node.(type) {
		case map[string]any:
			if _, ok := x["cache_control"]; ok {
				count++
			}
			if _, ok := x["prompt_cache_breakpoint"]; ok {
				count++
			}
			for _, child := range x {
				walk(child)
			}
		case []any:
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(v)
	return count
}
