// Package deepseek adapts gateway requests to DeepSeek API rules.
//
// DeepSeek caches prefixes automatically (no cache_control markers), accepts
// its own reasoning controls rather than provider-generic thinking switches,
// and rejects or mis-handles several tool_choice forms while thinking is on.
// The gateway adjusts requests only when the target is DeepSeek.
package deepseek

import (
	"net/url"
	"strings"
)

// IsEndpoint reports whether baseURL points at a DeepSeek API endpoint,
// including the /anthropic and /beta variants.
func IsEndpoint(baseURL string) bool {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "deepseek.com" || strings.HasSuffix(host, ".deepseek.com")
}

// AdaptRequest adjusts req in place for DeepSeek. upstream is the resolved
// upstream protocol ("openai" or "anthropic").
func AdaptRequest(upstream, model string, req map[string]any) {
	_ = model
	stripCacheMarkers(req)
	if strings.EqualFold(upstream, "anthropic") {
		adaptAnthropic(req)
		return
	}
	adaptOpenAI(req)
}

type thinkingState struct {
	// explicitType is the user-supplied thinking.type when present.
	explicitType string
	// hadThinkingObject indicates the request carried a thinking object.
	hadThinkingObject bool
	// enableThinking is from generic enable_thinking switches.
	enableThinking *bool
	// hadEnableThinking indicates a generic switch was present.
	hadEnableThinking bool
	// effortRaw is the raw effort string from whichever field applies.
	effortRaw string
	// hadEffort indicates an effort field was present.
	hadEffort bool
}

func (s *thinkingState) resolve() (enabled bool, evidence bool) {
	if s.explicitType == "disabled" {
		return false, true
	}
	if s.explicitType == "enabled" || s.explicitType == "adaptive" {
		return true, true
	}
	if s.enableThinking != nil {
		return *s.enableThinking, true
	}
	if s.hadEffort {
		if canonicalEffort(s.effortRaw) == "none" {
			return false, true
		}
	}
	return true, s.hadThinkingObject || s.hadEnableThinking || s.hadEffort
}

func canonicalEffort(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "none":
		return "none"
	case "minimal", "low":
		return "low"
	case "medium", "high", "xhigh":
		return "high"
	case "ultra", "max":
		return "max"
	}
	return ""
}

func readThinkingState(req map[string]any) thinkingState {
	var s thinkingState
	if thinking, ok := req["thinking"].(map[string]any); ok {
		s.hadThinkingObject = true
		typ, _ := thinking["type"].(string)
		switch strings.ToLower(strings.TrimSpace(typ)) {
		case "enabled":
			s.explicitType = "enabled"
		case "disabled":
			s.explicitType = "disabled"
		case "adaptive":
			s.explicitType = "adaptive"
		}
	}
	if v, ok := boolValue(req["enable_thinking"]); ok {
		s.enableThinking = &v
		s.hadEnableThinking = true
	}
	if kwargs, ok := req["chat_template_kwargs"].(map[string]any); ok {
		if v, ok := boolValue(kwargs["enable_thinking"]); ok {
			s.enableThinking = &v
			s.hadEnableThinking = true
		}
	}
	if effort, ok := req["reasoning_effort"].(string); ok && strings.TrimSpace(effort) != "" {
		s.effortRaw = effort
		s.hadEffort = true
	}
	if oc, ok := req["output_config"].(map[string]any); ok {
		if effort, ok := oc["effort"].(string); ok && strings.TrimSpace(effort) != "" {
			s.effortRaw = effort
			s.hadEffort = true
		}
	}
	return s
}

func boolValue(v any) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	}
	return false, false
}

func cleanGenericThinkingFields(req map[string]any) {
	delete(req, "enable_thinking")
	delete(req, "thinking_budget")
	delete(req, "preserve_thinking")
	if kwargs, ok := req["chat_template_kwargs"].(map[string]any); ok {
		delete(kwargs, "enable_thinking")
		if len(kwargs) == 0 {
			delete(req, "chat_template_kwargs")
		}
	}
}

func adaptOpenAI(req map[string]any) {
	state := readThinkingState(req)
	cleanGenericThinkingFields(req)

	enabled, _ := state.resolve()
	effort := canonicalEffort(state.effortRaw)
	if state.explicitType == "adaptive" {
		state.explicitType = "enabled"
	}

	if !enabled {
		req["thinking"] = map[string]any{"type": "disabled"}
		delete(req, "reasoning_effort")
	} else {
		if state.explicitType != "" || state.hadEnableThinking || state.hadThinkingObject {
			req["thinking"] = map[string]any{"type": "enabled"}
		}
		if effort == "" || effort == "none" {
			delete(req, "reasoning_effort")
		} else {
			req["reasoning_effort"] = effort
		}
	}
	normalizeDeveloperRole(req)
	if enabled {
		downgradeOpenAIToolChoice(req)
	}
}

func normalizeDeveloperRole(req map[string]any) {
	messages, ok := req["messages"].([]any)
	if !ok {
		return
	}
	for _, item := range messages {
		msg, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if role, _ := msg["role"].(string); role == "developer" {
			msg["role"] = "system"
		}
	}
}

func downgradeOpenAIToolChoice(req map[string]any) {
	choice, ok := req["tool_choice"]
	if !ok {
		return
	}
	switch x := choice.(type) {
	case string:
		if x == "required" {
			req["tool_choice"] = "auto"
		}
	case map[string]any:
		typ, _ := x["type"].(string)
		_, hasFunc := x["function"]
		_, hasName := x["name"]
		if typ == "function" || typ == "tool" || hasFunc || hasName {
			req["tool_choice"] = "auto"
		}
	}
}

func adaptAnthropic(req map[string]any) {
	state := readThinkingState(req)
	cleanGenericThinkingFields(req)
	delete(req, "reasoning_effort")

	enabled, _ := state.resolve()
	effort := canonicalEffort(state.effortRaw)

	thinking := map[string]any{}
	if state.explicitType == "disabled" {
		thinking["type"] = "disabled"
	} else if state.explicitType == "adaptive" {
		thinking["type"] = "adaptive"
	} else if state.explicitType == "enabled" {
		thinking["type"] = "enabled"
	} else if !enabled {
		thinking["type"] = "disabled"
	} else if state.hadEnableThinking || state.hadThinkingObject {
		thinking["type"] = "enabled"
	}
	if len(thinking) > 0 {
		req["thinking"] = thinking
	} else {
		delete(req, "thinking")
	}

	oc, _ := req["output_config"].(map[string]any)
	if oc == nil {
		oc = map[string]any{}
	}
	if !enabled || effort == "none" || effort == "" {
		delete(oc, "effort")
	} else {
		oc["effort"] = effort
	}
	if len(oc) > 0 {
		req["output_config"] = oc
	} else {
		delete(req, "output_config")
	}
	if enabled {
		downgradeAnthropicToolChoice(req)
	}
}

func downgradeAnthropicToolChoice(req map[string]any) {
	choice, ok := req["tool_choice"].(map[string]any)
	if !ok {
		return
	}
	typ, _ := choice["type"].(string)
	switch typ {
	case "tool", "any":
		req["tool_choice"] = map[string]any{"type": "auto"}
	case "auto":
		delete(choice, "disable_parallel_tool_use")
	case "none":
		delete(choice, "disable_parallel_tool_use")
	}
}

func stripCacheMarkers(req map[string]any) {
	delete(req, "cache_control")
	if system, ok := req["system"].([]any); ok {
		for _, item := range system {
			if block, ok := item.(map[string]any); ok {
				stripBlockMarker(block)
			}
		}
	}
	if messages, ok := req["messages"].([]any); ok {
		for _, item := range messages {
			msg, ok := item.(map[string]any)
			if !ok {
				continue
			}
			delete(msg, "cache_control")
			if blocks, ok := msg["content"].([]any); ok {
				for _, b := range blocks {
					if block, ok := b.(map[string]any); ok {
						stripBlockMarker(block)
					}
				}
			}
		}
	}
	if tools, ok := req["tools"].([]any); ok {
		for _, item := range tools {
			if tool, ok := item.(map[string]any); ok {
				delete(tool, "cache_control")
			}
		}
	}
}

func stripBlockMarker(block map[string]any) {
	delete(block, "cache_control")
	if nested, ok := block["content"].([]any); ok {
		for _, item := range nested {
			if part, ok := item.(map[string]any); ok {
				stripBlockMarker(part)
			}
		}
	}
}
