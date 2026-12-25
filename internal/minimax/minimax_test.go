package minimax

import (
	"encoding/json"
	"testing"
)

func TestIsEndpoint(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"https://api.minimax.cn/v1", true},
		{"https://api.minimax.cn/anthropic", true},
		{"https://api.minimaxi.com/v1", true},
		{"https://api.minimax.chat/v1", true},
		{"https://MINIMAX.CN/v1", true},
		{"https://minimax.cn", true},
		{"", false},
		{"https://minimax.cn.evil.example/v1", false},
		{"https://notminimax.cn/v1", false},
		{"not a url", false},
	} {
		if got := IsEndpoint(tc.url); got != tc.want {
			t.Errorf("IsEndpoint(%q) = %v, want %v", tc.url, got, tc.want)
		}
	}
}

func TestAdaptRequestOpenAIForcedThinking(t *testing.T) {
	req := map[string]any{
		"model":            "MiniMax-M4",
		"thinking":         map[string]any{"type": "disabled"},
		"enable_thinking":  false,
		"reasoning_effort": "medium",
		"temperature":      0.2,
		"top_p":            0.8,
		"service_tier":     "priority",
		"n":                2,
		"tool_choice": map[string]any{
			"type":     "function",
			"function": map[string]any{"name": "read"},
		},
		"messages": []any{
			map[string]any{"role": "developer", "content": "rules"},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "text", "text": "hi", "cache_control": map[string]any{"type": "ephemeral"}},
				},
			},
		},
	}
	AdaptRequest("openai", "MiniMax-M4", req)

	thinking := req["thinking"].(map[string]any)
	if thinking["type"] != "adaptive" {
		t.Fatalf("thinking = %#v", thinking)
	}
	if req["reasoning_effort"] != "low" {
		t.Fatalf("reasoning_effort = %#v, want low", req["reasoning_effort"])
	}
	if _, ok := req["enable_thinking"]; ok {
		t.Fatalf("enable_thinking = %#v, want removed", req["enable_thinking"])
	}
	if req["tool_choice"] != "auto" {
		t.Fatalf("tool_choice = %#v, want auto", req["tool_choice"])
	}
	if got := req["messages"].([]any)[0].(map[string]any)["role"]; got != "system" {
		t.Fatalf("developer role = %#v, want system", got)
	}
	if n, ok := req["n"].(int); !ok || n != 1 {
		t.Fatalf("n = %#v, want 1", req["n"])
	}
	for _, key := range []string{"temperature", "top_p", "service_tier"} {
		if _, ok := req[key]; ok {
			t.Fatalf("%s = %#v, want removed", key, req[key])
		}
	}
	raw, _ := json.Marshal(req)
	if containsCacheMarker(raw) {
		t.Fatalf("cache_control marker was not stripped: %s", raw)
	}
}

func TestAdaptRequestOpenAIThinkingMatrix(t *testing.T) {
	for _, tc := range []struct {
		name     string
		model    string
		fields   map[string]any
		wantType string
		wantEff  string
	}{
		{
			name:     "M4 none clamps low",
			model:    "MiniMax-M4-Highspeed",
			fields:   map[string]any{"reasoning_effort": "none"},
			wantType: "adaptive",
			wantEff:  "low",
		},
		{
			name:     "M4 minimal clamps low",
			model:    "MiniMax-M4",
			fields:   map[string]any{"reasoning_effort": "minimal"},
			wantType: "adaptive",
			wantEff:  "low",
		},
		{
			name:     "M3.1 max preserved",
			model:    "MiniMax-M3.1-Flash",
			fields:   map[string]any{"thinking": map[string]any{"type": "adaptive"}, "reasoning_effort": "max"},
			wantType: "adaptive",
			wantEff:  "max",
		},
		{
			name:     "M4 invalid effort removed",
			model:    "MiniMax-M4",
			fields:   map[string]any{"reasoning_effort": "turbo"},
			wantType: "",
			wantEff:  "",
		},
		{
			name:     "M3 disabled kept without effort",
			model:    "MiniMax-M3",
			fields:   map[string]any{"thinking": map[string]any{"type": "disabled"}, "reasoning_effort": "high", "service_tier": "priority"},
			wantType: "disabled",
			wantEff:  "",
		},
		{
			name:     "M3 enabled maps adaptive",
			model:    "MiniMax-M3",
			fields:   map[string]any{"thinking": map[string]any{"type": "enabled"}, "reasoning_effort": "high"},
			wantType: "adaptive",
			wantEff:  "",
		},
		{
			name:     "M3 none disables",
			model:    "MiniMax-M3",
			fields:   map[string]any{"reasoning_effort": "none"},
			wantType: "disabled",
			wantEff:  "",
		},
		{
			name:     "DeepSeek effort none disables",
			model:    "DeepSeek-Flash",
			fields:   map[string]any{"reasoning_effort": "none"},
			wantType: "disabled",
			wantEff:  "",
		},
		{
			name:     "DeepSeek minimal maps low",
			model:    "DeepSeek-Flash",
			fields:   map[string]any{"enable_thinking": true, "reasoning_effort": "minimal"},
			wantType: "adaptive",
			wantEff:  "low",
		},
		{
			name:     "DeepSeek effort preserved",
			model:    "DeepSeek-Flash",
			fields:   map[string]any{"thinking": map[string]any{"type": "enabled"}, "reasoning_effort": "xhigh"},
			wantType: "adaptive",
			wantEff:  "xhigh",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := map[string]any{"model": tc.model}
			for k, v := range tc.fields {
				req[k] = v
			}
			AdaptRequest("openai", tc.model, req)

			if tc.wantType == "" {
				if _, ok := req["thinking"]; ok {
					t.Fatalf("thinking = %#v, want absent", req["thinking"])
				}
			} else if got := req["thinking"].(map[string]any)["type"]; got != tc.wantType {
				t.Fatalf("thinking.type = %#v, want %s", got, tc.wantType)
			}
			if tc.wantEff == "" {
				if _, ok := req["reasoning_effort"]; ok {
					t.Fatalf("reasoning_effort = %#v, want absent", req["reasoning_effort"])
				}
			} else if got := req["reasoning_effort"]; got != tc.wantEff {
				t.Fatalf("reasoning_effort = %#v, want %s", got, tc.wantEff)
			}
		})
	}
}

func TestAdaptRequestAnthropic(t *testing.T) {
	req := map[string]any{
		"model": "MiniMax-M4",
		"thinking": map[string]any{
			"type":          "enabled",
			"budget_tokens": 1200,
			"display":       "omitted",
		},
		"output_config": map[string]any{"effort": "none", "other": "keep"},
		"tool_choice": map[string]any{
			"type": "tool",
			"name": "read",
		},
		"temperature":  0.3,
		"top_p":        0.7,
		"service_tier": "priority",
		"system": []any{
			map[string]any{"type": "text", "text": "rules", "cache_control": map[string]any{"type": "ephemeral"}},
		},
		"messages": []any{
			map[string]any{"role": "developer", "content": "rules"},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "text", "text": "hi", "cache_control": map[string]any{"type": "ephemeral"}},
				},
			},
		},
	}
	AdaptRequest("anthropic", "MiniMax-M4", req)

	thinking := req["thinking"].(map[string]any)
	if thinking["type"] != "adaptive" {
		t.Fatalf("thinking = %#v", thinking)
	}
	if _, ok := thinking["budget_tokens"]; ok {
		t.Fatalf("budget_tokens = %#v, want removed", thinking["budget_tokens"])
	}
	if _, ok := thinking["display"]; ok {
		t.Fatalf("display = %#v, want removed for M4", thinking["display"])
	}
	oc := req["output_config"].(map[string]any)
	if oc["effort"] != "low" || oc["other"] != "keep" {
		t.Fatalf("output_config = %#v", oc)
	}
	if req["tool_choice"].(map[string]any)["type"] != "auto" {
		t.Fatalf("tool_choice = %#v", req["tool_choice"])
	}
	if got := req["messages"].([]any)[0].(map[string]any)["role"]; got != "system" {
		t.Fatalf("developer role = %#v, want system", got)
	}
	for _, key := range []string{"temperature", "top_p", "service_tier"} {
		if _, ok := req[key]; ok {
			t.Fatalf("%s = %#v, want removed", key, req[key])
		}
	}
	raw, _ := json.Marshal(req)
	if containsCacheMarker(raw) {
		t.Fatalf("cache_control marker was not stripped: %s", raw)
	}
}

func TestAdaptRequestAnthropicInternalDisplay(t *testing.T) {
	req := map[string]any{
		"model": "MiniMax-Internal-Model",
		"thinking": map[string]any{
			"type":    "adaptive",
			"display": "summarized",
		},
		"output_config": map[string]any{"effort": "xhigh"},
	}
	AdaptRequest("anthropic", "MiniMax-Internal-Model", req)

	thinking := req["thinking"].(map[string]any)
	if thinking["type"] != "adaptive" || thinking["display"] != "summarized" {
		t.Fatalf("thinking = %#v", thinking)
	}
	if req["output_config"].(map[string]any)["effort"] != "xhigh" {
		t.Fatalf("output_config = %#v", req["output_config"])
	}
}

func TestAdaptRequestAnthropicM3AndDeepSeek(t *testing.T) {
	t.Run("M3 depth ignored and service tier kept", func(t *testing.T) {
		req := map[string]any{
			"model":         "MiniMax-M3",
			"thinking":      map[string]any{"type": "enabled"},
			"output_config": map[string]any{"effort": "max"},
			"service_tier":  "priority",
			"temperature":   0.4,
			"top_p":         0.8,
		}
		AdaptRequest("anthropic", "MiniMax-M3", req)
		if req["thinking"].(map[string]any)["type"] != "adaptive" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if _, ok := req["output_config"]; ok {
			t.Fatalf("output_config = %#v, want removed", req["output_config"])
		}
		if req["service_tier"] != "priority" {
			t.Fatalf("service_tier = %#v", req["service_tier"])
		}
		if _, ok := req["temperature"]; ok {
			t.Fatalf("temperature = %#v, want removed", req["temperature"])
		}
		if _, ok := req["top_p"]; ok {
			t.Fatalf("top_p = %#v, want removed", req["top_p"])
		}
	})

	t.Run("M3 effort none disables", func(t *testing.T) {
		req := map[string]any{
			"model":         "MiniMax-M3",
			"output_config": map[string]any{"effort": "none"},
		}
		AdaptRequest("anthropic", "MiniMax-M3", req)
		if req["thinking"].(map[string]any)["type"] != "disabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if _, ok := req["output_config"]; ok {
			t.Fatalf("output_config = %#v, want removed", req["output_config"])
		}
	})

	t.Run("DeepSeek thinking on keeps top_p in range", func(t *testing.T) {
		req := map[string]any{
			"model":         "DeepSeek-Flash",
			"thinking":      map[string]any{"type": "enabled"},
			"output_config": map[string]any{"effort": "max"},
			"service_tier":  "priority",
			"temperature":   0.5,
			"top_p":         0.8,
		}
		AdaptRequest("anthropic", "DeepSeek-Flash", req)
		if req["thinking"].(map[string]any)["type"] != "adaptive" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if req["output_config"].(map[string]any)["effort"] != "max" {
			t.Fatalf("output_config = %#v", req["output_config"])
		}
		if _, ok := req["temperature"]; ok {
			t.Fatalf("temperature = %#v, want removed", req["temperature"])
		}
		if req["top_p"] != 0.95 {
			t.Fatalf("top_p = %#v, want 0.95", req["top_p"])
		}
		if _, ok := req["service_tier"]; ok {
			t.Fatalf("service_tier = %#v, want removed", req["service_tier"])
		}
	})

	t.Run("DeepSeek thinking off adjusts sampling", func(t *testing.T) {
		req := map[string]any{
			"model":         "DeepSeek-Flash",
			"thinking":      map[string]any{"type": "disabled"},
			"output_config": map[string]any{"effort": "max"},
			"temperature":   3.0,
			"top_p":         0.5,
		}
		AdaptRequest("anthropic", "DeepSeek-Flash", req)
		if req["thinking"].(map[string]any)["type"] != "disabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if _, ok := req["output_config"]; ok {
			t.Fatalf("output_config = %#v, want removed", req["output_config"])
		}
		if req["temperature"] != 2.0 {
			t.Fatalf("temperature = %#v, want 2", req["temperature"])
		}
		if _, ok := req["top_p"]; ok {
			t.Fatalf("top_p = %#v, want removed", req["top_p"])
		}
	})
}

func TestAdaptRequestResponses(t *testing.T) {
	t.Run("forced thinking clamps and cleans", func(t *testing.T) {
		req := map[string]any{
			"model": "MiniMax-M4",
			"reasoning": map[string]any{
				"effort":  "none",
				"summary": "detailed",
			},
			"prompt_cache_key": "cache-route",
			"temperature":      0.2,
			"top_p":            0.8,
			"n":                2,
			"tool_choice": map[string]any{
				"type":     "function",
				"function": map[string]any{"name": "read"},
			},
			"input": []any{
				map[string]any{"role": "developer", "content": "rules"},
				map[string]any{
					"role": "user",
					"content": []any{
						map[string]any{"type": "input_text", "text": "hi", "cache_control": map[string]any{"type": "ephemeral"}},
					},
				},
			},
		}
		AdaptRequest("responses", "MiniMax-M4", req)

		reasoning := req["reasoning"].(map[string]any)
		if reasoning["effort"] != "low" {
			t.Fatalf("reasoning = %#v", reasoning)
		}
		if _, ok := reasoning["summary"]; ok {
			t.Fatalf("summary = %#v, want removed for M4", reasoning["summary"])
		}
		if req["prompt_cache_key"] != "cache-route" {
			t.Fatalf("prompt_cache_key = %#v", req["prompt_cache_key"])
		}
		if req["tool_choice"] != "auto" {
			t.Fatalf("tool_choice = %#v", req["tool_choice"])
		}
		if req["input"].([]any)[0].(map[string]any)["role"] != "system" {
			t.Fatalf("input[0] = %#v", req["input"].([]any)[0])
		}
		for _, key := range []string{"temperature", "top_p"} {
			if _, ok := req[key]; ok {
				t.Fatalf("%s = %#v, want removed", key, req[key])
			}
		}
		if n, ok := req["n"].(int); !ok || n != 1 {
			t.Fatalf("n = %#v, want 1", req["n"])
		}
		raw, _ := json.Marshal(req)
		if containsCacheMarker(raw) {
			t.Fatalf("cache_control marker was not stripped: %s", raw)
		}
	})

	t.Run("internal summary preserved", func(t *testing.T) {
		req := map[string]any{
			"model": "MiniMax-Internal-Model",
			"reasoning": map[string]any{
				"effort":  "max",
				"summary": "detailed",
			},
		}
		AdaptRequest("responses", "MiniMax-Internal-Model", req)
		reasoning := req["reasoning"].(map[string]any)
		if reasoning["effort"] != "max" || reasoning["summary"] != "detailed" {
			t.Fatalf("reasoning = %#v", reasoning)
		}
	})

	t.Run("M3 drops unsupported effort", func(t *testing.T) {
		req := map[string]any{
			"model":     "MiniMax-M3",
			"reasoning": map[string]any{"effort": "max", "summary": "detailed"},
		}
		AdaptRequest("responses", "MiniMax-M3", req)
		if _, ok := req["reasoning"]; ok {
			t.Fatalf("reasoning = %#v, want removed", req["reasoning"])
		}
	})

	t.Run("DeepSeek none disables", func(t *testing.T) {
		req := map[string]any{
			"model":     "DeepSeek-Flash",
			"reasoning": map[string]any{"effort": "none"},
		}
		AdaptRequest("responses", "DeepSeek-Flash", req)
		reasoning := req["reasoning"].(map[string]any)
		if reasoning["effort"] != "none" {
			t.Fatalf("reasoning = %#v", reasoning)
		}
	})

	t.Run("DeepSeek minimal maps low", func(t *testing.T) {
		req := map[string]any{
			"model":       "DeepSeek-Flash",
			"reasoning":   map[string]any{"effort": "minimal"},
			"temperature": 1.5,
		}
		AdaptRequest("responses", "DeepSeek-Flash", req)
		reasoning := req["reasoning"].(map[string]any)
		if reasoning["effort"] != "low" {
			t.Fatalf("reasoning = %#v", reasoning)
		}
		if _, ok := req["temperature"]; ok {
			t.Fatalf("temperature = %#v, want removed when thinking defaults on", req["temperature"])
		}
	})
}

func TestAdaptRequestPreservesReasoningReplay(t *testing.T) {
	req := map[string]any{
		"model": "MiniMax-M4",
		"messages": []any{
			map[string]any{"role": "user", "content": "hi"},
			map[string]any{
				"role":              "assistant",
				"content":           "",
				"reasoning_content": "previous reasoning",
				"encrypted_content": "opaque-signature",
				"tool_calls": []any{
					map[string]any{
						"id":       "call_1",
						"type":     "function",
						"function": map[string]any{"name": "read", "arguments": "{}"},
					},
				},
			},
			map[string]any{"role": "tool", "tool_call_id": "call_1", "content": "ok"},
		},
	}
	AdaptRequest("openai", "MiniMax-M4", req)

	assistant := req["messages"].([]any)[1].(map[string]any)
	if assistant["reasoning_content"] != "previous reasoning" {
		t.Fatalf("reasoning_content = %#v", assistant["reasoning_content"])
	}
	if assistant["encrypted_content"] != "opaque-signature" {
		t.Fatalf("encrypted_content = %#v", assistant["encrypted_content"])
	}
	if calls, ok := assistant["tool_calls"].([]any); !ok || len(calls) != 1 {
		t.Fatalf("tool_calls = %#v", assistant["tool_calls"])
	}
}

func containsCacheMarker(raw []byte) bool {
	return len(raw) > 0 && (json.Valid(raw) && jsonContainsKey(raw, "cache_control"))
}

func jsonContainsKey(raw []byte, key string) bool {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return false
	}
	return walkKey(v, key)
}

func walkKey(v any, key string) bool {
	switch x := v.(type) {
	case map[string]any:
		if _, ok := x[key]; ok {
			return true
		}
		for _, child := range x {
			if walkKey(child, key) {
				return true
			}
		}
	case []any:
		for _, child := range x {
			if walkKey(child, key) {
				return true
			}
		}
	}
	return false
}
