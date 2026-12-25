package deepseek

import (
	"testing"
)

func TestIsEndpoint(t *testing.T) {
	cases := []struct {
		url  string
		want bool
	}{
		{"https://api.deepseek.com", true},
		{"https://api.deepseek.com/v1", true},
		{"https://api.deepseek.com/anthropic", true},
		{"https://api.deepseek.com/beta", true},
		{"https://deepseek.com", true},
		{"http://API.DEEPSEEK.COM:8080/v1", true},
		{"https://proxy.example.com/deepseek", false},
		{"https://api.deepseek.com.evil.example", false},
		{"https://example.com", false},
		{"", false},
		{"://bad", false},
	}
	for _, c := range cases {
		if got := IsEndpoint(c.url); got != c.want {
			t.Errorf("IsEndpoint(%q) = %v, want %v", c.url, got, c.want)
		}
	}
}

func TestAdaptOpenAIThinking(t *testing.T) {
	t.Run("defaults untouched", func(t *testing.T) {
		req := map[string]any{"model": "deepseek-flash"}
		AdaptRequest("openai", "deepseek-flash", req)
		if _, ok := req["thinking"]; ok {
			t.Fatalf("unexpected thinking: %#v", req["thinking"])
		}
		if _, ok := req["reasoning_effort"]; ok {
			t.Fatalf("unexpected reasoning_effort: %#v", req["reasoning_effort"])
		}
	})
	t.Run("enable_thinking false disables", func(t *testing.T) {
		req := map[string]any{
			"model":             "deepseek-v4-pro",
			"enable_thinking":   false,
			"thinking_budget":   1024,
			"preserve_thinking": true,
			"reasoning_effort":  "high",
		}
		AdaptRequest("openai", "deepseek-v4-pro", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "disabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		for _, k := range []string{"enable_thinking", "thinking_budget", "preserve_thinking", "reasoning_effort"} {
			if _, ok := req[k]; ok {
				t.Errorf("expected %s removed", k)
			}
		}
	})
	t.Run("enable_thinking true maps to enabled and drops budget", func(t *testing.T) {
		req := map[string]any{
			"model":           "deepseek-flash",
			"enable_thinking": true,
			"chat_template_kwargs": map[string]any{
				"enable_thinking": true,
				"other":           "keep",
			},
			"thinking_budget": 2048,
		}
		AdaptRequest("openai", "deepseek-flash", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "enabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if _, ok := req["enable_thinking"]; ok {
			t.Error("enable_thinking should be removed")
		}
		if _, ok := req["thinking_budget"]; ok {
			t.Error("thinking_budget should be removed")
		}
		kwargs, _ := req["chat_template_kwargs"].(map[string]any)
		if _, ok := kwargs["enable_thinking"]; ok {
			t.Error("kwargs enable_thinking should be removed")
		}
		if kwargs["other"] != "keep" {
			t.Errorf("kwargs other = %#v", kwargs["other"])
		}
	})
	t.Run("effort aliases", func(t *testing.T) {
		cases := map[string]string{
			"minimal": "low",
			"low":     "low",
			"medium":  "high",
			"high":    "high",
			"xhigh":   "high",
			"ultra":   "max",
			"max":     "max",
		}
		for in, want := range cases {
			req := map[string]any{"model": "deepseek-flash", "reasoning_effort": in}
			AdaptRequest("openai", "deepseek-flash", req)
			if req["reasoning_effort"] != want {
				t.Errorf("effort %q -> %#v, want %q", in, req["reasoning_effort"], want)
			}
			if _, ok := req["thinking"]; ok {
				t.Errorf("effort %q should not force thinking object: %#v", in, req["thinking"])
			}
		}
	})
	t.Run("effort none disables", func(t *testing.T) {
		req := map[string]any{"model": "deepseek-flash", "reasoning_effort": "none"}
		AdaptRequest("openai", "deepseek-flash", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "disabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if _, ok := req["reasoning_effort"]; ok {
			t.Fatal("reasoning_effort should be removed")
		}
	})
	t.Run("explicit thinking overrides effort none", func(t *testing.T) {
		req := map[string]any{
			"model":            "deepseek-flash",
			"thinking":         map[string]any{"type": "enabled", "budget_tokens": 4096},
			"reasoning_effort": "none",
		}
		AdaptRequest("openai", "deepseek-flash", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "enabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if _, ok := thinking["budget_tokens"]; ok {
			t.Error("budget_tokens should be removed")
		}
		if _, ok := req["reasoning_effort"]; ok {
			t.Error("reasoning_effort none should be removed")
		}
	})
	t.Run("explicit disabled ignores effort", func(t *testing.T) {
		req := map[string]any{
			"model":            "deepseek-flash",
			"thinking":         map[string]any{"type": "disabled"},
			"reasoning_effort": "max",
		}
		AdaptRequest("openai", "deepseek-flash", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "disabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if _, ok := req["reasoning_effort"]; ok {
			t.Error("reasoning_effort should be removed")
		}
	})
	t.Run("adaptive maps to enabled for OpenAI", func(t *testing.T) {
		req := map[string]any{
			"model":    "deepseek-flash",
			"thinking": map[string]any{"type": "adaptive"},
		}
		AdaptRequest("openai", "deepseek-flash", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "enabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
	})
	t.Run("unknown effort dropped", func(t *testing.T) {
		req := map[string]any{"model": "deepseek-flash", "reasoning_effort": "extreme"}
		AdaptRequest("openai", "deepseek-flash", req)
		if _, ok := req["reasoning_effort"]; ok {
			t.Fatalf("reasoning_effort = %#v", req["reasoning_effort"])
		}
	})
}

func TestAdaptOpenAIToolChoiceAndRoles(t *testing.T) {
	t.Run("required downgraded while thinking", func(t *testing.T) {
		req := map[string]any{
			"model":       "deepseek-v4-pro",
			"tool_choice": "required",
			"tools":       []any{map[string]any{"type": "function"}},
			"messages": []any{
				map[string]any{"role": "developer", "content": "rules"},
				map[string]any{"role": "user", "content": "hi"},
			},
		}
		AdaptRequest("openai", "deepseek-v4-pro", req)
		if req["tool_choice"] != "auto" {
			t.Fatalf("tool_choice = %#v", req["tool_choice"])
		}
		msgs := req["messages"].([]any)
		role := msgs[0].(map[string]any)["role"]
		if role != "system" {
			t.Fatalf("developer role = %#v", role)
		}
	})
	t.Run("named function downgraded while thinking", func(t *testing.T) {
		req := map[string]any{
			"model": "deepseek-v4-pro",
			"tool_choice": map[string]any{
				"type":     "function",
				"function": map[string]any{"name": "lookup"},
			},
		}
		AdaptRequest("openai", "deepseek-v4-pro", req)
		if req["tool_choice"] != "auto" {
			t.Fatalf("tool_choice = %#v", req["tool_choice"])
		}
	})
	t.Run("none preserved", func(t *testing.T) {
		req := map[string]any{"model": "deepseek-v4-pro", "tool_choice": "none"}
		AdaptRequest("openai", "deepseek-v4-pro", req)
		if req["tool_choice"] != "none" {
			t.Fatalf("tool_choice = %#v", req["tool_choice"])
		}
	})
	t.Run("required preserved when thinking disabled", func(t *testing.T) {
		req := map[string]any{
			"model":       "deepseek-v4-pro",
			"thinking":    map[string]any{"type": "disabled"},
			"tool_choice": "required",
		}
		AdaptRequest("openai", "deepseek-v4-pro", req)
		if req["tool_choice"] != "required" {
			t.Fatalf("tool_choice = %#v", req["tool_choice"])
		}
	})
	t.Run("named preserved when thinking disabled", func(t *testing.T) {
		req := map[string]any{
			"model":    "deepseek-v4-pro",
			"thinking": map[string]any{"type": "disabled"},
			"tool_choice": map[string]any{
				"type":     "function",
				"function": map[string]any{"name": "lookup"},
			},
		}
		AdaptRequest("openai", "deepseek-v4-pro", req)
		tc, _ := req["tool_choice"].(map[string]any)
		if tc["type"] != "function" {
			t.Fatalf("tool_choice = %#v", req["tool_choice"])
		}
	})
}

func TestAdaptAnthropicThinking(t *testing.T) {
	t.Run("defaults untouched", func(t *testing.T) {
		req := map[string]any{"model": "deepseek-v4-pro"}
		AdaptRequest("anthropic", "deepseek-v4-pro", req)
		if _, ok := req["thinking"]; ok {
			t.Fatalf("unexpected thinking: %#v", req["thinking"])
		}
		if _, ok := req["output_config"]; ok {
			t.Fatalf("unexpected output_config: %#v", req["output_config"])
		}
	})
	t.Run("explicit enabled drops budget and display", func(t *testing.T) {
		req := map[string]any{
			"model":    "deepseek-v4-pro",
			"thinking": map[string]any{"type": "enabled", "budget_tokens": 12000, "display": "summarized"},
		}
		AdaptRequest("anthropic", "deepseek-v4-pro", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "enabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if len(thinking) != 1 {
			t.Fatalf("thinking should only carry type: %#v", thinking)
		}
	})
	t.Run("adaptive preserved", func(t *testing.T) {
		req := map[string]any{"model": "deepseek-v4-pro", "thinking": map[string]any{"type": "adaptive"}}
		AdaptRequest("anthropic", "deepseek-v4-pro", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "adaptive" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
	})
	t.Run("output_config effort canonicalized", func(t *testing.T) {
		req := map[string]any{
			"model":            "deepseek-v4-pro",
			"output_config":    map[string]any{"effort": "medium", "keep": true},
			"enable_thinking":  true,
			"reasoning_effort": "low",
		}
		AdaptRequest("anthropic", "deepseek-v4-pro", req)
		oc, _ := req["output_config"].(map[string]any)
		if oc["effort"] != "high" {
			t.Fatalf("output_config = %#v", req["output_config"])
		}
		if oc["keep"] != true {
			t.Fatalf("output_config keep lost: %#v", oc)
		}
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "enabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		for _, k := range []string{"enable_thinking", "reasoning_effort"} {
			if _, ok := req[k]; ok {
				t.Errorf("expected %s removed", k)
			}
		}
	})
	t.Run("reasoning_effort fallback canonicalized", func(t *testing.T) {
		req := map[string]any{"model": "deepseek-flash", "reasoning_effort": "ultra"}
		AdaptRequest("anthropic", "deepseek-flash", req)
		oc, _ := req["output_config"].(map[string]any)
		if oc["effort"] != "max" {
			t.Fatalf("output_config = %#v", req["output_config"])
		}
		if _, ok := req["reasoning_effort"]; ok {
			t.Fatal("reasoning_effort should be removed")
		}
	})
	t.Run("effort none disables", func(t *testing.T) {
		req := map[string]any{
			"model":         "deepseek-v4-pro",
			"output_config": map[string]any{"effort": "none"},
		}
		AdaptRequest("anthropic", "deepseek-v4-pro", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "disabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if _, ok := req["output_config"]; ok {
			t.Fatalf("output_config = %#v", req["output_config"])
		}
	})
	t.Run("explicit thinking enabled wins over effort none", func(t *testing.T) {
		req := map[string]any{
			"model":         "deepseek-v4-pro",
			"thinking":      map[string]any{"type": "enabled"},
			"output_config": map[string]any{"effort": "none"},
		}
		AdaptRequest("anthropic", "deepseek-v4-pro", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "enabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if _, ok := req["output_config"]; ok {
			t.Fatalf("output_config = %#v", req["output_config"])
		}
	})
	t.Run("clean generic fields", func(t *testing.T) {
		req := map[string]any{
			"model":             "deepseek-flash",
			"thinking_budget":   5000,
			"preserve_thinking": true,
			"chat_template_kwargs": map[string]any{
				"enable_thinking": true,
			},
		}
		AdaptRequest("anthropic", "deepseek-flash", req)
		for _, k := range []string{"thinking_budget", "preserve_thinking", "chat_template_kwargs"} {
			if _, ok := req[k]; ok {
				t.Errorf("expected %s removed", k)
			}
		}
	})
}

func TestAdaptAnthropicToolChoice(t *testing.T) {
	t.Run("named tool downgraded while thinking", func(t *testing.T) {
		req := map[string]any{
			"model": "deepseek-v4-pro",
			"tool_choice": map[string]any{
				"type": "tool",
				"name": "lookup",
			},
		}
		AdaptRequest("anthropic", "deepseek-v4-pro", req)
		tc, _ := req["tool_choice"].(map[string]any)
		if tc["type"] != "auto" {
			t.Fatalf("tool_choice = %#v", req["tool_choice"])
		}
	})
	t.Run("any downgraded while thinking", func(t *testing.T) {
		req := map[string]any{
			"model":       "deepseek-v4-pro",
			"tool_choice": map[string]any{"type": "any", "disable_parallel_tool_use": true},
		}
		AdaptRequest("anthropic", "deepseek-v4-pro", req)
		tc, _ := req["tool_choice"].(map[string]any)
		if tc["type"] != "auto" {
			t.Fatalf("tool_choice = %#v", req["tool_choice"])
		}
		if _, ok := tc["disable_parallel_tool_use"]; ok {
			t.Fatalf("disable_parallel_tool_use should be removed: %#v", tc)
		}
	})
	t.Run("named tool preserved when thinking disabled", func(t *testing.T) {
		req := map[string]any{
			"model":       "deepseek-v4-pro",
			"thinking":    map[string]any{"type": "disabled"},
			"tool_choice": map[string]any{"type": "tool", "name": "lookup"},
		}
		AdaptRequest("anthropic", "deepseek-v4-pro", req)
		tc, _ := req["tool_choice"].(map[string]any)
		if tc["type"] != "tool" || tc["name"] != "lookup" {
			t.Fatalf("tool_choice = %#v", req["tool_choice"])
		}
	})
	t.Run("none preserved", func(t *testing.T) {
		req := map[string]any{
			"model":       "deepseek-v4-pro",
			"tool_choice": map[string]any{"type": "none", "disable_parallel_tool_use": true},
		}
		AdaptRequest("anthropic", "deepseek-v4-pro", req)
		tc, _ := req["tool_choice"].(map[string]any)
		if tc["type"] != "none" {
			t.Fatalf("tool_choice = %#v", req["tool_choice"])
		}
		if _, ok := tc["disable_parallel_tool_use"]; ok {
			t.Fatalf("disable_parallel_tool_use should be removed: %#v", tc)
		}
	})
}

func TestAdaptCacheMarkersStripped(t *testing.T) {
	req := map[string]any{
		"model":         "deepseek-v4-pro",
		"cache_control": map[string]any{"type": "ephemeral"},
		"system": []any{
			map[string]any{"type": "text", "text": "rules", "cache_control": map[string]any{"type": "ephemeral"}},
		},
		"messages": []any{
			map[string]any{
				"role":          "user",
				"cache_control": map[string]any{"type": "ephemeral"},
				"content": []any{
					map[string]any{"type": "text", "text": "hello", "cache_control": map[string]any{"type": "ephemeral"}},
					map[string]any{
						"type":          "tool_result",
						"tool_use_id":   "t1",
						"cache_control": map[string]any{"type": "ephemeral"},
						"content": []any{
							map[string]any{"type": "text", "text": "out", "cache_control": map[string]any{"type": "ephemeral"}},
						},
					},
				},
			},
		},
		"tools": []any{
			map[string]any{
				"name":          "lookup",
				"cache_control": map[string]any{"type": "ephemeral"},
				"input_schema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"cache_control": map[string]any{"type": "string"},
					},
				},
			},
		},
	}
	AdaptRequest("anthropic", "deepseek-v4-pro", req)
	if _, ok := req["cache_control"]; ok {
		t.Error("top-level cache_control not stripped")
	}
	sys := req["system"].([]any)[0].(map[string]any)
	if _, ok := sys["cache_control"]; ok {
		t.Error("system cache_control not stripped")
	}
	msg := req["messages"].([]any)[0].(map[string]any)
	if _, ok := msg["cache_control"]; ok {
		t.Error("message cache_control not stripped")
	}
	blocks := msg["content"].([]any)
	if _, ok := blocks[0].(map[string]any)["cache_control"]; ok {
		t.Error("content block cache_control not stripped")
	}
	tr := blocks[1].(map[string]any)
	if _, ok := tr["cache_control"]; ok {
		t.Error("tool_result cache_control not stripped")
	}
	nested := tr["content"].([]any)[0].(map[string]any)
	if _, ok := nested["cache_control"]; ok {
		t.Error("nested tool_result content cache_control not stripped")
	}
	tool := req["tools"].([]any)[0].(map[string]any)
	if _, ok := tool["cache_control"]; ok {
		t.Error("tool cache_control not stripped")
	}
	props := tool["input_schema"].(map[string]any)["properties"].(map[string]any)
	if props["cache_control"] == nil {
		t.Error("schema property named cache_control must be preserved")
	}
}

func TestAdaptPreservesReasoningReplay(t *testing.T) {
	// Anthropic tool loop: thinking/tool_use blocks must survive intact.
	req := map[string]any{
		"model": "deepseek-v4-pro",
		"messages": []any{
			map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "thinking", "thinking": "plan", "signature": "sig"},
					map[string]any{"type": "tool_use", "id": "call_1", "name": "lookup", "input": map[string]any{}},
				},
			},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "tool_result", "tool_use_id": "call_1", "content": "ok"},
				},
			},
		},
	}
	AdaptRequest("anthropic", "deepseek-v4-pro", req)
	content := req["messages"].([]any)[0].(map[string]any)["content"].([]any)
	thinking := content[0].(map[string]any)
	if thinking["type"] != "thinking" || thinking["thinking"] != "plan" || thinking["signature"] != "sig" {
		t.Fatalf("thinking block altered: %#v", thinking)
	}

	openaiReq := map[string]any{
		"model": "deepseek-v4-pro",
		"messages": []any{
			map[string]any{
				"role":              "assistant",
				"content":           "",
				"reasoning_content": "plan",
				"tool_calls": []any{
					map[string]any{
						"id":       "call_1",
						"type":     "function",
						"function": map[string]any{"name": "lookup", "arguments": "{}"},
					},
				},
			},
		},
	}
	AdaptRequest("openai", "deepseek-v4-pro", openaiReq)
	msg := openaiReq["messages"].([]any)[0].(map[string]any)
	if msg["reasoning_content"] != "plan" {
		t.Fatalf("reasoning_content lost: %#v", msg)
	}
}
