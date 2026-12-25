package volcengine

import "testing"

func TestIsEndpoint(t *testing.T) {
	cases := []struct {
		url  string
		want bool
	}{
		{"https://ark.cn-beijing.volces.com/api/v3", true},
		{"https://ark.cn-beijing.volces.com/api/compatible", true},
		{"http://ARK.CN-BEIJING.VOLCES.COM:8080/api/v3", true},
		{"https://volces.com/api/v3", true},
		{"https://proxy.example.com/volces", false},
		{"https://volces.com.evil.example/api/v3", false},
		{"https://volcengine.com/api/v3", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsEndpoint(tc.url); got != tc.want {
			t.Errorf("IsEndpoint(%q) = %v, want %v", tc.url, got, tc.want)
		}
	}
}

func TestNormalizePath(t *testing.T) {
	cases := []struct {
		base, path, want string
	}{
		{"https://ark.cn-beijing.volces.com/api/v3", "/v1/chat/completions", "/chat/completions"},
		{"https://ark.cn-beijing.volces.com/api/v3", "/v1/responses", "/responses"},
		{"https://ark.cn-beijing.volces.com/api/v3", "/v1/models", "/models"},
		{"https://ark.cn-beijing.volces.com/api/v3", "/chat/completions", "/chat/completions"},
		{"https://ark.cn-beijing.volces.com/v3", "/v1/chat/completions", "/chat/completions"},
		{"https://ark.cn-beijing.volces.com/api/compatible", "/v1/messages", "/v1/messages"},
		{"https://ark.cn-beijing.volces.com/api/v3", "/v1/messages", "/v1/messages"},
		{"https://proxy.example.com/v1", "/v1/chat/completions", "/v1/chat/completions"},
	}
	for _, tc := range cases {
		if got := NormalizePath(tc.base, tc.path); got != tc.want {
			t.Errorf("NormalizePath(%q, %q) = %q, want %q", tc.base, tc.path, got, tc.want)
		}
	}
}

func TestAdaptOpenAIThinking(t *testing.T) {
	t.Run("defaults untouched", func(t *testing.T) {
		req := map[string]any{"model": "doubao-seed-2-1-pro"}
		AdaptRequest("openai", "doubao-seed-2-1-pro", req)
		if _, ok := req["thinking"]; ok {
			t.Fatalf("unexpected thinking: %#v", req["thinking"])
		}
	})
	t.Run("reasoning effort enables thinking", func(t *testing.T) {
		req := map[string]any{"model": "doubao-seed-2-1-pro", "reasoning_effort": "MEDIUM"}
		AdaptRequest("openai", "doubao-seed-2-1-pro", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "enabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if req["reasoning_effort"] != "medium" {
			t.Fatalf("reasoning_effort = %#v", req["reasoning_effort"])
		}
	})
	t.Run("minimal closes thinking and drops effort", func(t *testing.T) {
		req := map[string]any{"model": "doubao-seed-2-1-pro", "reasoning_effort": "minimal"}
		AdaptRequest("openai", "doubao-seed-2-1-pro", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "disabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if _, ok := req["reasoning_effort"]; ok {
			t.Fatalf("reasoning_effort = %#v", req["reasoning_effort"])
		}
	})
	t.Run("none disables and drops effort", func(t *testing.T) {
		req := map[string]any{"model": "doubao-seed-2-1-pro", "reasoning_effort": "off"}
		AdaptRequest("openai", "doubao-seed-2-1-pro", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "disabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if _, ok := req["reasoning_effort"]; ok {
			t.Fatalf("reasoning_effort = %#v", req["reasoning_effort"])
		}
	})
	t.Run("explicit disabled drops effort", func(t *testing.T) {
		req := map[string]any{
			"model":            "doubao-seed-2-1-pro",
			"thinking":         map[string]any{"type": "disabled"},
			"reasoning_effort": "high",
		}
		AdaptRequest("openai", "doubao-seed-2-1-pro", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "disabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if _, ok := req["reasoning_effort"]; ok {
			t.Fatalf("reasoning_effort = %#v", req["reasoning_effort"])
		}
	})
	t.Run("enable_thinking flag normalized", func(t *testing.T) {
		req := map[string]any{
			"model": "doubao-seed-2-1-pro",
			"chat_template_kwargs": map[string]any{
				"enable_thinking": false,
			},
		}
		AdaptRequest("openai", "doubao-seed-2-1-pro", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "disabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if _, ok := req["chat_template_kwargs"]; ok {
			t.Fatalf("chat_template_kwargs = %#v", req["chat_template_kwargs"])
		}
	})
	t.Run("unknown effort ignored", func(t *testing.T) {
		req := map[string]any{"model": "doubao-seed-2-1-pro", "reasoning_effort": "banana"}
		AdaptRequest("openai", "doubao-seed-2-1-pro", req)
		if _, ok := req["thinking"]; ok {
			t.Fatalf("unexpected thinking: %#v", req["thinking"])
		}
		if _, ok := req["reasoning_effort"]; ok {
			t.Fatalf("reasoning_effort = %#v", req["reasoning_effort"])
		}
	})
	t.Run("clean generic fields", func(t *testing.T) {
		req := map[string]any{
			"model":             "doubao-seed-2-1-pro",
			"thinking_budget":   5000,
			"preserve_thinking": true,
			"enable_thinking":   true,
			"chat_template_kwargs": map[string]any{
				"enable_thinking": true,
				"keep":            true,
			},
		}
		AdaptRequest("openai", "doubao-seed-2-1-pro", req)
		for _, k := range []string{"thinking_budget", "preserve_thinking", "enable_thinking"} {
			if _, ok := req[k]; ok {
				t.Errorf("expected %s removed", k)
			}
		}
		ctk, _ := req["chat_template_kwargs"].(map[string]any)
		if ctk["keep"] != true {
			t.Fatalf("chat_template_kwargs = %#v", req["chat_template_kwargs"])
		}
		if _, ok := ctk["enable_thinking"]; ok {
			t.Fatalf("enable_thinking should be removed: %#v", ctk)
		}
	})
}

func TestAdaptOpenAIDeveloperAndToolChoice(t *testing.T) {
	req := map[string]any{
		"model":            "doubao-seed-2-1-pro",
		"reasoning_effort": "high",
		"tool_choice":      "required",
		"messages": []any{
			map[string]any{"role": "developer", "content": "rules"},
			map[string]any{"role": "user", "content": "hi"},
		},
	}
	AdaptRequest("openai", "doubao-seed-2-1-pro", req)
	if req["tool_choice"] != "auto" {
		t.Fatalf("tool_choice = %#v", req["tool_choice"])
	}
	msgs := req["messages"].([]any)
	if msgs[0].(map[string]any)["role"] != "system" {
		t.Fatalf("role = %#v", msgs[0])
	}
}

func TestAdaptOpenAINamedToolChoice(t *testing.T) {
	t.Run("named downgraded while thinking", func(t *testing.T) {
		req := map[string]any{
			"model":            "doubao-seed-2-1-pro",
			"reasoning_effort": "high",
			"tool_choice": map[string]any{
				"type":     "function",
				"function": map[string]any{"name": "lookup"},
			},
		}
		AdaptRequest("openai", "doubao-seed-2-1-pro", req)
		if req["tool_choice"] != "auto" {
			t.Fatalf("tool_choice = %#v", req["tool_choice"])
		}
	})
	t.Run("required preserved when thinking disabled", func(t *testing.T) {
		req := map[string]any{
			"model":       "doubao-seed-2-1-pro",
			"thinking":    map[string]any{"type": "disabled"},
			"tool_choice": "required",
		}
		AdaptRequest("openai", "doubao-seed-2-1-pro", req)
		if req["tool_choice"] != "required" {
			t.Fatalf("tool_choice = %#v", req["tool_choice"])
		}
	})
}

func TestAdaptAnthropicThinking(t *testing.T) {
	t.Run("defaults untouched", func(t *testing.T) {
		req := map[string]any{"model": "doubao-seed-2-1-pro"}
		AdaptRequest("anthropic", "doubao-seed-2-1-pro", req)
		if _, ok := req["thinking"]; ok {
			t.Fatalf("unexpected thinking: %#v", req["thinking"])
		}
		if _, ok := req["output_config"]; ok {
			t.Fatalf("unexpected output_config: %#v", req["output_config"])
		}
	})
	t.Run("explicit enabled drops budget and display", func(t *testing.T) {
		req := map[string]any{
			"model":    "doubao-seed-2-1-pro",
			"thinking": map[string]any{"type": "enabled", "budget_tokens": 12000, "display": "summarized"},
		}
		AdaptRequest("anthropic", "doubao-seed-2-1-pro", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "enabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if len(thinking) != 1 {
			t.Fatalf("thinking should only carry type: %#v", thinking)
		}
	})
	t.Run("output_config effort canonicalized", func(t *testing.T) {
		req := map[string]any{
			"model":           "doubao-seed-2-1-pro",
			"output_config":   map[string]any{"effort": "HIGH", "keep": true},
			"enable_thinking": true,
		}
		AdaptRequest("anthropic", "doubao-seed-2-1-pro", req)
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
		if _, ok := req["enable_thinking"]; ok {
			t.Error("expected enable_thinking removed")
		}
	})
	t.Run("effort none disables", func(t *testing.T) {
		req := map[string]any{
			"model":         "doubao-seed-2-1-pro",
			"output_config": map[string]any{"effort": "none"},
		}
		AdaptRequest("anthropic", "doubao-seed-2-1-pro", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "disabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
		if _, ok := req["output_config"]; ok {
			t.Fatalf("output_config = %#v", req["output_config"])
		}
	})
	t.Run("minimal effort closes thinking", func(t *testing.T) {
		req := map[string]any{
			"model":         "doubao-seed-2-1-pro",
			"thinking":      map[string]any{"type": "enabled"},
			"output_config": map[string]any{"effort": "minimal"},
		}
		AdaptRequest("anthropic", "doubao-seed-2-1-pro", req)
		thinking, _ := req["thinking"].(map[string]any)
		if thinking["type"] != "disabled" {
			t.Fatalf("thinking = %#v", req["thinking"])
		}
	})
}

func TestAdaptAnthropicToolChoice(t *testing.T) {
	t.Run("named tool downgraded while thinking", func(t *testing.T) {
		req := map[string]any{
			"model":       "doubao-seed-2-1-pro",
			"thinking":    map[string]any{"type": "enabled"},
			"tool_choice": map[string]any{"type": "tool", "name": "lookup"},
		}
		AdaptRequest("anthropic", "doubao-seed-2-1-pro", req)
		tc, _ := req["tool_choice"].(map[string]any)
		if tc["type"] != "auto" {
			t.Fatalf("tool_choice = %#v", req["tool_choice"])
		}
	})
	t.Run("any downgraded while thinking", func(t *testing.T) {
		req := map[string]any{
			"model":       "doubao-seed-2-1-pro",
			"thinking":    map[string]any{"type": "enabled"},
			"tool_choice": map[string]any{"type": "any", "disable_parallel_tool_use": true},
		}
		AdaptRequest("anthropic", "doubao-seed-2-1-pro", req)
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
			"model":       "doubao-seed-2-1-pro",
			"thinking":    map[string]any{"type": "disabled"},
			"tool_choice": map[string]any{"type": "tool", "name": "lookup"},
		}
		AdaptRequest("anthropic", "doubao-seed-2-1-pro", req)
		tc, _ := req["tool_choice"].(map[string]any)
		if tc["type"] != "tool" || tc["name"] != "lookup" {
			t.Fatalf("tool_choice = %#v", req["tool_choice"])
		}
	})
}

func TestAdaptCacheMarkersStripped(t *testing.T) {
	req := map[string]any{
		"model":         "doubao-seed-2-1-pro",
		"cache_control": map[string]any{"type": "ephemeral"},
		"caching":       map[string]any{"type": "session"},
		"system": []any{
			map[string]any{
				"type":          "text",
				"text":          "rules",
				"cache_control": map[string]any{"type": "ephemeral"},
			},
		},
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
	}
	AdaptRequest("anthropic", "doubao-seed-2-1-pro", req)
	if countCacheMarkers(req) != 0 {
		t.Fatalf("cache markers remain: %+v", req)
	}
	if _, ok := req["caching"]; !ok {
		t.Fatalf("Ark explicit caching should be preserved: %+v", req)
	}
}

func countCacheMarkers(v any) int {
	count := 0
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if k == "cache_control" {
				count++
			}
			count += countCacheMarkers(child)
		}
	case []any:
		for _, item := range x {
			count += countCacheMarkers(item)
		}
	}
	return count
}
