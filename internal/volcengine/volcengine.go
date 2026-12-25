// Package volcengine adapts gateway requests to Volcengine Ark API rules.
//
// Ark accepts thinking switches, effort values, and implicit prefix caching
// under provider-specific fields. Its OpenAI-compatible base URL ends in
// /api/v3 while its Messages-compatible base URL ends in /api/compatible.
package volcengine

import (
	"net/url"
	"strings"
)

// IsEndpoint reports whether baseURL points at a Volcengine Ark endpoint.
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
	return host == "volces.com" || strings.HasSuffix(host, ".volces.com")
}

// NormalizePath adjusts /v1 protocol paths for Ark base URLs that already
// contain /api/v3 (or /v3). Other bases keep the standard gateway path.
func NormalizePath(baseURL, path string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if !strings.HasSuffix(base, "/api/v3") && !strings.HasSuffix(base, "/v3") {
		return path
	}
	switch {
	case strings.HasPrefix(path, "/v1/chat/completions"):
		return strings.TrimPrefix(path, "/v1")
	case strings.HasPrefix(path, "/v1/responses"):
		return strings.TrimPrefix(path, "/v1")
	case strings.HasPrefix(path, "/v1/models"):
		return strings.TrimPrefix(path, "/v1")
	}
	return path
}

// AdaptRequest applies Ark request compatibility rules in place.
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
	explicitType      string
	hadThinkingObject bool
	enableThinking    *bool
	hadEnableThinking bool
	effortRaw         string
	hadEffort         bool
}

func readThinkingState(req map[string]any) thinkingState {
	var s thinkingState
	if thinking, ok := req["thinking"].(map[string]any); ok {
		s.hadThinkingObject = true
		if typ, _ := thinking["type"].(string); typ != "" {
			s.explicitType = strings.ToLower(strings.TrimSpace(typ))
		}
	}
	if v, ok := req["enable_thinking"]; ok {
		if b, ok := v.(bool); ok {
			s.enableThinking = &b
			s.hadEnableThinking = true
		}
	}
	if s.enableThinking == nil {
		if kwargs, ok := req["chat_template_kwargs"].(map[string]any); ok {
			if v, ok := kwargs["enable_thinking"]; ok {
				if b, ok := v.(bool); ok {
					s.enableThinking = &b
					s.hadEnableThinking = true
				}
			}
		}
	}
	if effort, ok := req["reasoning_effort"].(string); ok && strings.TrimSpace(effort) != "" {
		s.effortRaw = effort
		s.hadEffort = true
	}
	if oc, ok := req["output_config"].(map[string]any); ok {
		if effort, ok := oc["effort"].(string); ok && strings.TrimSpace(effort) != "" {
			if s.effortRaw == "" {
				s.effortRaw = effort
			}
			s.hadEffort = true
		}
	}
	if reasoning, ok := req["reasoning"].(map[string]any); ok {
		if effort, ok := reasoning["effort"].(string); ok && strings.TrimSpace(effort) != "" {
			if s.effortRaw == "" {
				s.effortRaw = effort
			}
			s.hadEffort = true
		}
	}
	return s
}

func normalizeEffort(raw string) string {
	effort := strings.ToLower(strings.TrimSpace(raw))
	switch effort {
	case "off", "disabled", "disable":
		return "none"
	case "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
		return effort
	}
	return ""
}

func (s thinkingState) resolve() (enabled bool, active bool) {
	effort := normalizeEffort(s.effortRaw)
	if effort == "none" || effort == "minimal" {
		return false, true
	}
	switch s.explicitType {
	case "disabled":
		return false, true
	case "enabled", "adaptive":
		return true, true
	}
	if s.enableThinking != nil {
		return *s.enableThinking, true
	}
	if effort != "" {
		return true, true
	}
	if s.hadThinkingObject || s.hadEnableThinking {
		return true, true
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
	effort := normalizeEffort(state.effortRaw)
	if state.hadEffort && effort == "" {
		delete(req, "reasoning_effort")
		deleteEffortFromOutputConfig(req)
		if reasoning, ok := req["reasoning"].(map[string]any); ok {
			delete(reasoning, "effort")
		}
	}
	enabled, active := state.resolve()
	cleanGenericThinkingFields(req)
	if active {
		if !enabled {
			req["thinking"] = map[string]any{"type": "disabled"}
			delete(req, "reasoning_effort")
			delete(req, "output_config")
		} else {
			req["thinking"] = map[string]any{"type": "enabled"}
			if effort != "" && effort != "none" && effort != "minimal" {
				req["reasoning_effort"] = effort
			} else {
				delete(req, "reasoning_effort")
			}
			delete(req, "output_config")
		}
	}
	normalizeDeveloperRole(req)
	if active && enabled {
		downgradeOpenAIToolChoice(req)
	}
}

func adaptAnthropic(req map[string]any) {
	state := readThinkingState(req)
	effort := normalizeEffort(state.effortRaw)
	if state.hadEffort && effort == "" {
		delete(req, "reasoning_effort")
		deleteEffortFromOutputConfig(req)
		if reasoning, ok := req["reasoning"].(map[string]any); ok {
			delete(reasoning, "effort")
		}
	}
	enabled, active := state.resolve()
	cleanGenericThinkingFields(req)
	delete(req, "reasoning_effort")
	delete(req, "reasoning")
	if active {
		if !enabled {
			req["thinking"] = map[string]any{"type": "disabled"}
			deleteEffortFromOutputConfig(req)
		} else {
			req["thinking"] = map[string]any{"type": "enabled"}
			if effort != "" && effort != "none" && effort != "minimal" {
				setEffortInOutputConfig(req, effort)
			} else {
				deleteEffortFromOutputConfig(req)
			}
		}
	}
	if active && enabled {
		downgradeAnthropicToolChoice(req)
	}
}

func setEffortInOutputConfig(req map[string]any, effort string) {
	oc, _ := req["output_config"].(map[string]any)
	if oc == nil {
		oc = map[string]any{}
	}
	oc["effort"] = effort
	req["output_config"] = oc
}

func deleteEffortFromOutputConfig(req map[string]any) {
	oc, ok := req["output_config"].(map[string]any)
	if !ok {
		return
	}
	delete(oc, "effort")
	if len(oc) == 0 {
		delete(req, "output_config")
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
	switch v := choice.(type) {
	case string:
		if v == "required" {
			req["tool_choice"] = "auto"
		}
	case map[string]any:
		typ, _ := v["type"].(string)
		if typ == "function" || typ == "tool" || v["name"] != nil || v["function"] != nil {
			req["tool_choice"] = "auto"
		}
	}
}

func downgradeAnthropicToolChoice(req map[string]any) {
	choice, ok := req["tool_choice"].(map[string]any)
	if !ok {
		return
	}
	typ, _ := choice["type"].(string)
	switch typ {
	case "any", "tool":
		req["tool_choice"] = map[string]any{"type": "auto"}
	case "auto":
		if _, ok := choice["disable_parallel_tool_use"]; ok {
			req["tool_choice"] = map[string]any{"type": "auto"}
		}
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
			if msg, ok := item.(map[string]any); ok {
				stripBlockMarker(msg)
			}
		}
	}
	if tools, ok := req["tools"].([]any); ok {
		for _, item := range tools {
			if tool, ok := item.(map[string]any); ok {
				stripBlockMarker(tool)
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
