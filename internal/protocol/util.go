package protocol

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
)

func strVal(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func mapVal(m map[string]any, key string) map[string]any {
	v, _ := m[key].(map[string]any)
	return v
}

func sliceVal(m map[string]any, key string) []any {
	v, _ := m[key].([]any)
	return v
}

func intVal(m map[string]any, key string) int {
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	}
	return 0
}

func floatVal(v any) *float64 {
	switch n := v.(type) {
	case float64:
		return &n
	case int:
		f := float64(n)
		return &f
	case int64:
		f := float64(n)
		return &f
	case json.Number:
		f, err := n.Float64()
		if err == nil {
			return &f
		}
	}
	return nil
}

func floatPtr(m map[string]any, key string) *float64 {
	return floatVal(m[key])
}

func boolVal(m map[string]any, key string) bool {
	v, _ := m[key].(bool)
	return v
}

func rawJSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

func schemaOrDefault(raw json.RawMessage) json.RawMessage {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return json.RawMessage(`{"type":"object","properties":{}}`)
	}
	return raw
}

func stringSlice(v any) []string {
	switch x := v.(type) {
	case string:
		if x == "" {
			return nil
		}
		return []string{x}
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func valueToString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

func valueToText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []any:
		var b strings.Builder
		for _, item := range x {
			b.WriteString(valueToText(item))
		}
		return b.String()
	case map[string]any:
		if text := strVal(x, "text"); text != "" {
			return text
		}
		if content, ok := x["content"]; ok {
			return valueToText(content)
		}
		return valueToString(x)
	default:
		return valueToString(x)
	}
}

func randomHex(n int) string {
	buf := make([]byte, (n+1)/2)
	if _, err := rand.Read(buf); err != nil {
		return strings.Repeat("0", n)
	}
	return hex.EncodeToString(buf)[:n]
}

func nonNegative(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

func usageFromOpenAI(prompt, completion, total, cached int) Usage {
	if total == 0 {
		total = prompt + completion
	}
	return Usage{
		PromptTokens:     prompt,
		CompletionTokens: completion,
		TotalTokens:      total,
		CachedTokens:     cached,
	}
}

func usageFromAnthropic(input, output, cacheRead, cacheCreate int) Usage {
	totalInput := input + cacheRead + cacheCreate
	return Usage{
		PromptTokens:     totalInput,
		CompletionTokens: output,
		TotalTokens:      totalInput + output,
		CachedTokens:     cacheRead,
		CacheWriteTokens: cacheCreate,
	}
}

func usageToOpenAI(u Usage) map[string]any {
	total := u.TotalTokens
	if total == 0 {
		total = u.PromptTokens + u.CompletionTokens
	}
	out := map[string]any{
		"prompt_tokens":     u.PromptTokens,
		"completion_tokens": u.CompletionTokens,
		"total_tokens":      total,
	}
	if u.CachedTokens > 0 || u.CacheWriteTokens > 0 {
		details := map[string]any{"cached_tokens": u.CachedTokens}
		if u.CacheWriteTokens > 0 {
			details["cache_write_tokens"] = u.CacheWriteTokens
		}
		out["prompt_tokens_details"] = details
	}
	if u.ReasoningTokens > 0 {
		out["completion_tokens_details"] = map[string]any{"reasoning_tokens": u.ReasoningTokens}
	}
	return out
}

func usageToResponses(u Usage) map[string]any {
	total := u.TotalTokens
	if total == 0 {
		total = u.PromptTokens + u.CompletionTokens
	}
	out := map[string]any{
		"input_tokens":  u.PromptTokens,
		"output_tokens": u.CompletionTokens,
		"total_tokens":  total,
	}
	if u.CachedTokens > 0 || u.CacheWriteTokens > 0 {
		out["input_tokens_details"] = map[string]any{
			"cached_tokens":         u.CachedTokens,
			"cache_creation_tokens": u.CacheWriteTokens,
		}
	}
	if u.ReasoningTokens > 0 {
		out["output_tokens_details"] = map[string]any{"reasoning_tokens": u.ReasoningTokens}
	}
	return out
}

func usageToAnthropic(u Usage) map[string]any {
	input := u.PromptTokens - u.CachedTokens - u.CacheWriteTokens
	if input < 0 {
		input = 0
	}
	return map[string]any{
		"input_tokens":                input,
		"output_tokens":               u.CompletionTokens,
		"cache_read_input_tokens":     u.CachedTokens,
		"cache_creation_input_tokens": u.CacheWriteTokens,
	}
}

func normalizeOpenAIFinish(finish string) string {
	switch finish {
	case "function_call":
		return "tool_calls"
	}
	return finish
}

func normalizeAnthropicFinish(stop string) string {
	switch stop {
	case "end_turn", "stop_sequence", "pause_turn":
		return "stop"
	case "max_tokens":
		return "length"
	case "tool_use":
		return "tool_calls"
	case "refusal":
		return "content_filter"
	}
	return stop
}

func anthropicStopReason(finish string) string {
	switch finish {
	case "", "stop":
		return "end_turn"
	case "length":
		return "max_tokens"
	case "tool_calls", "function_call":
		return "tool_use"
	case "content_filter":
		return "refusal"
	}
	return finish
}

func stringOrFloat(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	}
	return ""
}

func boolPtrVal(v any) *bool {
	b, ok := v.(bool)
	if !ok {
		return nil
	}
	return &b
}

func intPtrVal(v any) *int {
	switch n := v.(type) {
	case float64:
		i := int(n)
		return &i
	case int:
		i := n
		return &i
	case int64:
		i := int(n)
		return &i
	case json.Number:
		i, err := n.Int64()
		if err == nil {
			v := int(i)
			return &v
		}
	}
	return nil
}

func cacheControlOf(v any) map[string]any {
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return nil
	}
	return m
}

func contentCacheControl(v any) map[string]any {
	items, ok := v.([]any)
	if !ok {
		return nil
	}
	var marker map[string]any
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if cc := cacheControlOf(m["cache_control"]); cc != nil {
			marker = cc
		}
	}
	return marker
}

func firstMarker(a, b map[string]any) map[string]any {
	if a != nil {
		return a
	}
	return b
}

func openAIContent(content string, cc map[string]any) any {
	if cc == nil {
		return content
	}
	return []any{map[string]any{"type": "text", "text": content, "cache_control": cc}}
}

func decodeOpenAIReasoning(raw map[string]any) ReasoningConfig {
	var r ReasoningConfig
	if v, ok := raw["enable_thinking"]; ok {
		r.Enabled = boolPtrVal(v)
	}
	if r.Enabled == nil {
		if kwargs := mapVal(raw, "chat_template_kwargs"); kwargs != nil {
			if v, ok := kwargs["enable_thinking"]; ok {
				r.Enabled = boolPtrVal(v)
			}
		}
	}
	r.Effort = strings.TrimSpace(strVal(raw, "reasoning_effort"))
	if b := intPtrVal(raw["thinking_budget"]); b != nil {
		r.Budget = b
	}
	if v, ok := raw["preserve_thinking"]; ok {
		r.PreserveThinking = boolPtrVal(v)
	}
	if thinking := mapVal(raw, "thinking"); thinking != nil {
		applyThinkingObject(&r, thinking)
	}
	return r
}

func decodeAnthropicReasoning(raw map[string]any) ReasoningConfig {
	var r ReasoningConfig
	if thinking := mapVal(raw, "thinking"); thinking != nil {
		applyThinkingObject(&r, thinking)
	}
	if effort := strings.TrimSpace(strVal(raw, "reasoning_effort")); effort != "" {
		r.Effort = effort
	}
	if oc := mapVal(raw, "output_config"); oc != nil {
		if effort := strings.TrimSpace(strVal(oc, "effort")); effort != "" {
			r.Effort = effort
		}
	}
	if v, ok := raw["preserve_thinking"]; ok {
		r.PreserveThinking = boolPtrVal(v)
	}
	return r
}

func decodeResponsesReasoning(raw map[string]any) ReasoningConfig {
	r := decodeOpenAIReasoning(raw)
	if reasoning := mapVal(raw, "reasoning"); reasoning != nil {
		if effort := strings.TrimSpace(strVal(reasoning, "effort")); effort != "" {
			r.Effort = effort
		}
	}
	return r
}

func applyThinkingObject(r *ReasoningConfig, thinking map[string]any) {
	typ := strings.ToLower(strings.TrimSpace(strVal(thinking, "type")))
	switch typ {
	case "enabled":
		v := true
		r.Enabled = &v
	case "disabled":
		v := false
		r.Enabled = &v
	case "":
		if _, ok := thinking["budget_tokens"]; !ok {
			return
		}
	case "adaptive":
		v := true
		r.Enabled = &v
		r.Type = typ
	default:
		r.Type = typ
	}
	if b := intPtrVal(thinking["budget_tokens"]); b != nil {
		r.Budget = b
	}
	if display := strings.TrimSpace(strVal(thinking, "display")); display != "" {
		r.Display = display
	}
}

func applyOpenAIReasoning(payload map[string]any, r ReasoningConfig) {
	disabled := false
	if r.Enabled != nil {
		payload["enable_thinking"] = *r.Enabled
		disabled = !*r.Enabled
	} else if r.Type == "disabled" {
		payload["enable_thinking"] = false
		disabled = true
	} else if r.Type == "enabled" || r.Type == "adaptive" {
		payload["enable_thinking"] = true
	}
	if !disabled {
		if r.Effort != "" {
			payload["reasoning_effort"] = r.Effort
		}
		if r.Budget != nil {
			payload["thinking_budget"] = *r.Budget
		}
	}
	if r.PreserveThinking != nil {
		payload["preserve_thinking"] = *r.PreserveThinking
	}
}

func applyAnthropicReasoning(payload map[string]any, r ReasoningConfig) {
	thinking := map[string]any{}
	if r.Type != "" {
		thinking["type"] = r.Type
	} else if r.Enabled != nil {
		if *r.Enabled {
			thinking["type"] = "enabled"
		} else {
			thinking["type"] = "disabled"
		}
	} else if r.Budget != nil {
		thinking["type"] = "enabled"
	}
	disabled := r.Enabled != nil && !*r.Enabled
	if disabled {
		thinking["type"] = "disabled"
	}
	if typ, _ := thinking["type"].(string); (typ == "enabled" || typ == "adaptive") && !disabled {
		if r.Budget != nil {
			thinking["budget_tokens"] = *r.Budget
		}
		if r.Display != "" {
			thinking["display"] = r.Display
		}
	}
	if len(thinking) > 0 {
		payload["thinking"] = thinking
	}
	if r.Effort != "" && !disabled {
		oc := map[string]any{}
		for k, v := range mapVal(payload, "output_config") {
			oc[k] = v
		}
		oc["effort"] = r.Effort
		payload["output_config"] = oc
	}
}
