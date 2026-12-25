package protocol

import "testing"

func TestConvertAnthropicPreservesCacheAndReasoning(t *testing.T) {
	raw := map[string]any{
		"model":      "qwen3.7-plus",
		"max_tokens": 1024,
		"system": []any{
			map[string]any{"type": "text", "text": "be brief"},
			map[string]any{"type": "text", "text": " stable", "cache_control": map[string]any{"type": "ephemeral"}},
		},
		"thinking":      map[string]any{"type": "enabled", "budget_tokens": 2048, "display": "summarized"},
		"output_config": map[string]any{"effort": "high"},
		"messages": []any{
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "text", "text": "hello", "cache_control": map[string]any{"type": "ephemeral"}},
			}},
			map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "text", "text": "calling"},
				map[string]any{"type": "tool_use", "id": "toolu_1", "name": "read", "input": map[string]any{}, "cache_control": map[string]any{"type": "ephemeral"}},
			}},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": "body", "cache_control": map[string]any{"type": "ephemeral"}},
			}},
		},
	}
	got, err := ConvertRequest(Anthropic, OpenAI, raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if got["enable_thinking"] != true || got["thinking_budget"] != 2048 || got["reasoning_effort"] != "high" {
		t.Fatalf("reasoning fields = %+v", got)
	}
	msgs := got["messages"].([]any)
	sys := msgs[0].(map[string]any)
	sysContent, ok := sys["content"].([]any)
	if !ok || len(sysContent) != 1 {
		t.Fatalf("system content = %+v, want marked array", sys["content"])
	}
	if cc := sysContent[0].(map[string]any)["cache_control"]; cc == nil {
		t.Fatalf("system cache_control lost: %+v", sysContent[0])
	}
	user := msgs[1].(map[string]any)["content"].([]any)[0].(map[string]any)
	if user["cache_control"] == nil {
		t.Fatalf("user cache_control lost: %+v", user)
	}
	var toolMsg map[string]any
	for _, item := range msgs {
		m := item.(map[string]any)
		if m["role"] == "tool" {
			toolMsg = m
		}
	}
	if toolMsg == nil {
		t.Fatalf("missing tool message: %+v", msgs)
	}
	toolContent := toolMsg["content"].([]any)[0].(map[string]any)
	if toolContent["cache_control"] == nil {
		t.Fatalf("tool_result cache_control lost: %+v", toolContent)
	}
}

func TestConvertOpenAIPreservesCacheAndReasoning(t *testing.T) {
	raw := map[string]any{
		"model":      "qwen3.7-plus",
		"max_tokens": 1024,
		"messages": []any{
			map[string]any{"role": "system", "content": []any{
				map[string]any{"type": "text", "text": "sys", "cache_control": map[string]any{"type": "ephemeral"}},
			}},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "text", "text": "hello", "cache_control": map[string]any{"type": "ephemeral"}},
			}},
			map[string]any{"role": "assistant", "content": "calling", "tool_calls": []any{
				map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "read", "arguments": "{}"}},
			}},
			map[string]any{"role": "tool", "tool_call_id": "call_1", "content": []any{
				map[string]any{"type": "text", "text": "body", "cache_control": map[string]any{"type": "ephemeral"}},
			}},
		},
		"enable_thinking":   true,
		"reasoning_effort":  "high",
		"thinking_budget":   4096,
		"preserve_thinking": true,
	}
	got, err := ConvertRequest(OpenAI, Anthropic, raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	sys, ok := got["system"].([]any)
	if !ok || len(sys) != 1 || sys[0].(map[string]any)["cache_control"] == nil {
		t.Fatalf("system = %+v, want marked blocks", got["system"])
	}
	thinking, ok := got["thinking"].(map[string]any)
	if !ok || thinking["type"] != "enabled" || thinking["budget_tokens"] != 4096 {
		t.Fatalf("thinking = %+v", got["thinking"])
	}
	oc, ok := got["output_config"].(map[string]any)
	if !ok || oc["effort"] != "high" {
		t.Fatalf("output_config = %+v", got["output_config"])
	}
	if _, present := got["preserve_thinking"]; present {
		t.Fatalf("preserve_thinking should not be sent to Anthropic: %+v", got)
	}
	msgs := got["messages"].([]any)
	userBlocks := msgs[0].(map[string]any)["content"].([]any)
	if userBlocks[0].(map[string]any)["cache_control"] == nil {
		t.Fatalf("user marker lost: %+v", userBlocks)
	}
	toolBlocks := msgs[2].(map[string]any)["content"].([]any)
	if toolBlocks[0].(map[string]any)["cache_control"] == nil {
		t.Fatalf("tool_result marker lost: %+v", toolBlocks)
	}
}
