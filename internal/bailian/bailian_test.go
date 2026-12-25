package bailian

import (
	"strings"
	"testing"
)

func TestIsEndpoint(t *testing.T) {
	tests := map[string]bool{
		"https://dashscope.aliyuncs.com/compatible-mode/v1":                  true,
		"https://coding.dashscope.aliyuncs.com/v1":                           true,
		"https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1": true,
		"https://dashscope-intl.aliyuncs.com/compatible-mode/v1":             true,
		"https://dashscope.aliyuncs.com/apps/anthropic":                      true,
		"https://api.openai.com/v1":                                          false,
		"https://example.com/dashscope.aliyuncs.com":                         false,
		"not a url": false,
	}
	for raw, want := range tests {
		if got := IsEndpoint(raw); got != want {
			t.Errorf("IsEndpoint(%q) = %v, want %v", raw, got, want)
		}
	}
}

func longText() string { return strings.Repeat("a", 4200) }

func countMarkers(v any) int {
	found := 0
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if k == "cache_control" {
				found++
				continue
			}
			found += countMarkers(child)
		}
	case []any:
		for _, child := range x {
			found += countMarkers(child)
		}
	}
	return found
}

func TestOpenAICacheInjection(t *testing.T) {
	req := map[string]any{
		"model": "qwen3.7-plus",
		"messages": []any{
			map[string]any{"role": "system", "content": longText()},
			map[string]any{"role": "user", "content": "hi"},
		},
	}
	AdaptRequest("openai", "qwen3.7-plus", req)
	if countMarkers(req) != 2 {
		t.Fatalf("expected system and tail markers, got %d: %+v", countMarkers(req), req)
	}
	msgs := req["messages"].([]any)
	sysContent := msgs[0].(map[string]any)["content"].([]any)
	if cc := sysContent[0].(map[string]any)["cache_control"].(map[string]any); cc["type"] != "ephemeral" {
		t.Fatalf("system marker = %+v", cc)
	}
	userContent := msgs[1].(map[string]any)["content"].([]any)
	if userContent[0].(map[string]any)["cache_control"] == nil {
		t.Fatalf("tail marker missing: %+v", userContent)
	}
}

func TestCacheInjectionSkippedBelowMinimum(t *testing.T) {
	req := map[string]any{
		"model":    "qwen3.7-plus",
		"messages": []any{map[string]any{"role": "user", "content": "short"}},
	}
	AdaptRequest("openai", "qwen3.7-plus", req)
	if countMarkers(req) != 0 {
		t.Fatalf("short prompt should not get markers: %+v", req)
	}
}

func TestImplicitOnlyModelStripsMarkers(t *testing.T) {
	req := map[string]any{
		"model":         "deepseek-v4.1-flash-1214",
		"cache_control": map[string]any{"type": "ephemeral"},
		"system":        []any{map[string]any{"type": "text", "text": "sys", "cache_control": map[string]any{"type": "ephemeral"}}},
		"messages": []any{
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "text", "text": "hi", "cache_control": map[string]any{"type": "ephemeral"}},
			}},
		},
	}
	AdaptRequest("anthropic", "deepseek-v4.1-flash-1214", req)
	if got := countMarkers(req); got != 0 {
		t.Fatalf("deepseek only supports implicit cache, left %d markers: %+v", got, req)
	}
}

func TestMarkerLimitAndTTL(t *testing.T) {
	msgs := make([]any, 0, 6)
	for i := 0; i < 6; i++ {
		msgs = append(msgs, map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "x", "cache_control": map[string]any{"type": "ephemeral"}},
		}})
	}
	req := map[string]any{"model": "qwen3.7-plus", "messages": msgs}
	AdaptRequest("openai", "qwen3.7-plus", req)
	if got := countMarkers(req); got != 4 {
		t.Fatalf("marker count = %d, want 4", got)
	}
	for i := 0; i < 2; i++ {
		block := msgs[i].(map[string]any)["content"].([]any)[0].(map[string]any)
		if _, ok := block["cache_control"]; ok {
			t.Fatalf("old marker %d should have been dropped", i)
		}
	}
	for i := 2; i < 6; i++ {
		block := msgs[i].(map[string]any)["content"].([]any)[0].(map[string]any)
		if _, ok := block["cache_control"]; !ok {
			t.Fatalf("recent marker %d should remain", i)
		}
	}

	ttlReq := map[string]any{
		"model": "qwen3.7-plus",
		"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "x", "cache_control": map[string]any{"type": "ephemeral", "ttl": "1h"}},
		}}},
	}
	AdaptRequest("openai", "qwen3.7-plus", ttlReq)
	cc := ttlReq["messages"].([]any)[0].(map[string]any)["content"].([]any)[0].(map[string]any)["cache_control"].(map[string]any)
	if _, ok := cc["ttl"]; ok {
		t.Fatalf("1h ttl is only valid for kimi-k3, got %+v", cc)
	}

	kimiReq := map[string]any{
		"model": "kimi-k3.1-pro",
		"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "x", "cache_control": map[string]any{"type": "ephemeral", "ttl": "1h"}},
		}}},
	}
	AdaptRequest("openai", "kimi-k3.1-pro", kimiReq)
	cc = kimiReq["messages"].([]any)[0].(map[string]any)["content"].([]any)[0].(map[string]any)["cache_control"].(map[string]any)
	if cc["ttl"] != "1h" {
		t.Fatalf("kimi 1h ttl should be preserved, got %+v", cc)
	}

	badReq := map[string]any{
		"model": "qwen3.7-plus",
		"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "x", "cache_control": map[string]any{"type": "persistent"}},
		}}},
	}
	AdaptRequest("openai", "qwen3.7-plus", badReq)
	if got := countMarkers(badReq); got != 0 {
		t.Fatalf("invalid marker type should be dropped, got %d", got)
	}
}

func TestAnthropicCacheInjection(t *testing.T) {
	req := map[string]any{
		"model":    "qwen3.7-plus",
		"system":   longText(),
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}
	AdaptRequest("anthropic", "qwen3.7-plus", req)
	system := req["system"].([]any)
	if system[0].(map[string]any)["cache_control"] == nil {
		t.Fatalf("system block not marked: %+v", system)
	}
	msg := req["messages"].([]any)[0].(map[string]any)
	content := msg["content"].([]any)
	if content[0].(map[string]any)["cache_control"] == nil {
		t.Fatalf("last message not marked: %+v", content)
	}
}

func TestReasoningOpenAIMappings(t *testing.T) {
	tests := []struct {
		name   string
		model  string
		in     map[string]any
		checks func(t *testing.T, req map[string]any)
	}{
		{
			name:  "deepseek low maps to high and drops unsupported controls",
			model: "deepseek-v4.1-flash-1214",
			in: map[string]any{
				"reasoning_effort": "low", "thinking_budget": 1024, "preserve_thinking": true, "enable_thinking": true,
			},
			checks: func(t *testing.T, req map[string]any) {
				if req["reasoning_effort"] != "high" || req["enable_thinking"] != true {
					t.Fatalf("reasoning = %+v", req)
				}
				if _, ok := req["thinking_budget"]; ok {
					t.Fatalf("deepseek should not get thinking_budget: %+v", req)
				}
				if _, ok := req["preserve_thinking"]; ok {
					t.Fatalf("deepseek should not get preserve_thinking: %+v", req)
				}
			},
		},
		{
			name:  "deepseek xhigh maps to max",
			model: "deepseek-v4.1-flash-1214",
			in:    map[string]any{"reasoning_effort": "xhigh"},
			checks: func(t *testing.T, req map[string]any) {
				if req["reasoning_effort"] != "max" {
					t.Fatalf("reasoning_effort = %v", req["reasoning_effort"])
				}
			},
		},
		{
			name:  "qwen3.8 effort mapping",
			model: "qwen3.8-max",
			in:    map[string]any{"reasoning_effort": "high"},
			checks: func(t *testing.T, req map[string]any) {
				if req["reasoning_effort"] != "xhigh" {
					t.Fatalf("reasoning_effort = %v", req["reasoning_effort"])
				}
			},
		},
		{
			name:  "qwen3.8 prefers budget over effort",
			model: "qwen3.8-max",
			in:    map[string]any{"reasoning_effort": "high", "thinking_budget": 5000},
			checks: func(t *testing.T, req map[string]any) {
				if _, ok := req["reasoning_effort"]; ok {
					t.Fatalf("conflicting effort should be removed: %+v", req)
				}
				if req["thinking_budget"] != 5000 {
					t.Fatalf("thinking_budget = %v", req["thinking_budget"])
				}
			},
		},
		{
			name:  "qwen3.7 maps effort to budget",
			model: "qwen3.7-plus",
			in:    map[string]any{"reasoning_effort": "high"},
			checks: func(t *testing.T, req map[string]any) {
				if _, ok := req["reasoning_effort"]; ok {
					t.Fatalf("qwen3.7 does not accept reasoning_effort: %+v", req)
				}
				if req["thinking_budget"] != 16384 {
					t.Fatalf("thinking_budget = %v", req["thinking_budget"])
				}
			},
		},
		{
			name:  "qwen3.7 none disables thinking",
			model: "qwen3.7-plus",
			in:    map[string]any{"reasoning_effort": "none"},
			checks: func(t *testing.T, req map[string]any) {
				if req["enable_thinking"] != false {
					t.Fatalf("enable_thinking = %v", req["enable_thinking"])
				}
				if _, ok := req["thinking_budget"]; ok {
					t.Fatalf("budget should be cleared when disabled: %+v", req)
				}
			},
		},
		{
			name:  "qwen3.7 keeps explicit budget",
			model: "qwen3.7-plus",
			in:    map[string]any{"reasoning_effort": "high", "thinking_budget": 5000},
			checks: func(t *testing.T, req map[string]any) {
				if _, ok := req["reasoning_effort"]; ok {
					t.Fatalf("effort should be dropped: %+v", req)
				}
				if req["thinking_budget"] != 5000 {
					t.Fatalf("thinking_budget = %v", req["thinking_budget"])
				}
			},
		},
		{
			name:  "disabled qwen clears reasoning controls",
			model: "qwen3.7-plus",
			in:    map[string]any{"enable_thinking": false, "reasoning_effort": "high", "thinking_budget": 5000},
			checks: func(t *testing.T, req map[string]any) {
				if req["enable_thinking"] != false {
					t.Fatalf("enable_thinking = %v", req["enable_thinking"])
				}
				if _, ok := req["reasoning_effort"]; ok {
					t.Fatalf("effort should be cleared: %+v", req)
				}
				if _, ok := req["thinking_budget"]; ok {
					t.Fatalf("budget should be cleared: %+v", req)
				}
			},
		},
		{
			name:  "always think model drops disable switch",
			model: "glm-5.3",
			in: map[string]any{
				"enable_thinking": false, "reasoning_effort": "medium", "preserve_thinking": true,
			},
			checks: func(t *testing.T, req map[string]any) {
				if _, ok := req["enable_thinking"]; ok {
					t.Fatalf("always-think model must not receive enable_thinking: %+v", req)
				}
				if req["reasoning_effort"] != "high" {
					t.Fatalf("reasoning_effort = %v", req["reasoning_effort"])
				}
				if _, ok := req["preserve_thinking"]; ok {
					t.Fatalf("glm does not support preserve_thinking: %+v", req)
				}
			},
		},
		{
			name:  "kimi clamps effort and keeps preserve",
			model: "kimi-k3.1-pro",
			in:    map[string]any{"reasoning_effort": "xhigh", "preserve_thinking": true, "thinking_budget": 1000},
			checks: func(t *testing.T, req map[string]any) {
				if req["reasoning_effort"] != "max" {
					t.Fatalf("reasoning_effort = %v", req["reasoning_effort"])
				}
				if req["preserve_thinking"] != true {
					t.Fatalf("preserve_thinking lost: %+v", req)
				}
				if _, ok := req["thinking_budget"]; ok {
					t.Fatalf("kimi-k3.1-pro has no thinking_budget: %+v", req)
				}
			},
		},
		{
			name:  "unknown model untouched",
			model: "other-model",
			in:    map[string]any{"reasoning_effort": "low", "enable_thinking": false},
			checks: func(t *testing.T, req map[string]any) {
				if req["reasoning_effort"] != "low" || req["enable_thinking"] != false {
					t.Fatalf("unknown model changed: %+v", req)
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := map[string]any{"model": tc.model}
			for k, v := range tc.in {
				req[k] = v
			}
			AdaptRequest("openai", tc.model, req)
			tc.checks(t, req)
		})
	}
}

func TestReasoningAnthropicMappings(t *testing.T) {
	t.Run("qwen3.7 effort maps to budget", func(t *testing.T) {
		req := map[string]any{
			"model":         "qwen3.7-plus",
			"thinking":      map[string]any{"type": "enabled"},
			"output_config": map[string]any{"effort": "high", "format": map[string]any{"type": "json"}},
		}
		AdaptRequest("anthropic", "qwen3.7-plus", req)
		thinking := req["thinking"].(map[string]any)
		if thinking["type"] != "enabled" || thinking["budget_tokens"] != 16384 {
			t.Fatalf("thinking = %+v", thinking)
		}
		oc := req["output_config"].(map[string]any)
		if _, ok := oc["effort"]; ok {
			t.Fatalf("qwen3.7 has no effort: %+v", oc)
		}
		if _, ok := oc["format"]; !ok {
			t.Fatalf("unrelated output_config field dropped: %+v", oc)
		}
	})
	t.Run("deepseek uses output_config effort", func(t *testing.T) {
		req := map[string]any{
			"model":             "deepseek-v4.1-flash-1214",
			"thinking":          map[string]any{"type": "enabled"},
			"output_config":     map[string]any{"effort": "low"},
			"preserve_thinking": true,
		}
		AdaptRequest("anthropic", "deepseek-v4.1-flash-1214", req)
		if _, ok := req["preserve_thinking"]; ok {
			t.Fatalf("preserve_thinking should be removed for Anthropic: %+v", req)
		}
		oc := req["output_config"].(map[string]any)
		if oc["effort"] != "high" {
			t.Fatalf("effort = %v", oc["effort"])
		}
		if thinking := req["thinking"].(map[string]any); thinking["budget_tokens"] != nil {
			t.Fatalf("deepseek thinking should not carry budget: %+v", thinking)
		}
	})
	t.Run("qwen4 keeps budget and display over conflicting effort", func(t *testing.T) {
		req := map[string]any{
			"model":         "qwen4-max",
			"thinking":      map[string]any{"type": "enabled", "budget_tokens": 2048, "display": "summarized"},
			"output_config": map[string]any{"effort": "low"},
		}
		AdaptRequest("anthropic", "qwen4-max", req)
		thinking := req["thinking"].(map[string]any)
		if thinking["budget_tokens"] != 2048 || thinking["display"] != "summarized" {
			t.Fatalf("thinking = %+v", thinking)
		}
		if oc, ok := req["output_config"].(map[string]any); ok && oc["effort"] != nil {
			t.Fatalf("conflicting effort should be removed: %+v", oc)
		}
	})
	t.Run("always think avoids disabled thinking", func(t *testing.T) {
		req := map[string]any{
			"model":           "kimi-k3",
			"enable_thinking": false,
			"thinking":        map[string]any{"type": "disabled"},
		}
		AdaptRequest("anthropic", "kimi-k3", req)
		if _, ok := req["thinking"]; ok {
			t.Fatalf("always-think model should not receive disabled thinking: %+v", req)
		}
		if _, ok := req["enable_thinking"]; ok {
			t.Fatalf("vendor field should be removed on Anthropic: %+v", req)
		}
	})
}
