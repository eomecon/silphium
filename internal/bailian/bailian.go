// Package bailian adapts gateway requests to Alibaba Bailian (DashScope /
// Model Studio) rules. Bailian has provider-specific cache marker semantics
// and per-model reasoning controls that differ from the OpenAI/Anthropic
// defaults, so the gateway adjusts requests only when the target endpoint is
// Bailian.
package bailian

import (
	"encoding/json"
	"net/url"
	"strings"
)

const (
	minCacheTokens  = 1024
	maxCacheMarkers = 4
)

// IsEndpoint reports whether baseURL points at a Bailian / DashScope endpoint,
// including Token Plan and Coding Plan hosts.
func IsEndpoint(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || !strings.HasSuffix(host, ".aliyuncs.com") {
		return false
	}
	return strings.Contains(host, "dashscope") || strings.Contains(host, "maas")
}

// AdaptRequest applies Bailian cache and reasoning rules to a request that is
// already encoded in the upstream protocol. It mutates req in place.
func AdaptRequest(upstream, model string, req map[string]any) {
	if req == nil {
		return
	}
	m := normalizeModel(model)
	adaptReasoning(upstream, m, req)
	adaptCache(upstream, m, req)
}

func normalizeModel(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	return m
}

type reasoningKind int

const (
	reasoningUnknown reasoningKind = iota
	reasoningQwen4
	reasoningQwen38
	reasoningQwenNoEffort
	reasoningDeepSeekV4
	reasoningKimi
	reasoningGLM
)

type reasoningRule struct {
	known             bool
	kind              reasoningKind
	alwaysThink       bool
	effortSupported   bool
	budgetSupported   bool
	conflict          bool
	preserveSupported bool
	defaultEffort     string
	effortMap         map[string]string
}

func reasoningRuleFor(m string) reasoningRule {
	switch {
	case strings.HasPrefix(m, "qwen4-"):
		return reasoningRule{
			known: true, kind: reasoningQwen4, effortSupported: true, budgetSupported: true,
			conflict: true, preserveSupported: strings.HasPrefix(m, "qwen4-max"),
			defaultEffort: "high",
			effortMap: map[string]string{
				"minimal": "low", "low": "low", "medium": "high", "high": "high",
				"xhigh": "xhigh", "max": "xhigh", "none": "none",
			},
		}
	case strings.HasPrefix(m, "qwen3.8"):
		return reasoningRule{
			known: true, kind: reasoningQwen38, effortSupported: true, budgetSupported: true,
			conflict: true, preserveSupported: true, defaultEffort: "xhigh",
			effortMap: map[string]string{
				"minimal": "low", "low": "low", "medium": "medium", "high": "xhigh",
				"xhigh": "xhigh", "max": "xhigh", "none": "none",
			},
		}
	case strings.HasPrefix(m, "qwen3.7"), strings.HasPrefix(m, "qwen3.6"), strings.HasPrefix(m, "qwen3.5"):
		return reasoningRule{
			known: true, kind: reasoningQwenNoEffort, budgetSupported: true,
			preserveSupported: strings.HasPrefix(m, "qwen3.7") || strings.HasPrefix(m, "qwen3.6"),
		}
	case strings.HasPrefix(m, "deepseek-v4"):
		mapping := map[string]string{
			"high": "high", "max": "max", "low": "high", "medium": "high",
			"minimal": "high", "xhigh": "max", "none": "none",
		}
		if strings.Contains(m, "flash-0731") || strings.Contains(m, "pro-0813") {
			mapping = map[string]string{
				"max": "max", "high": "high", "low": "low", "medium": "high",
				"minimal": "low", "xhigh": "high", "none": "none",
			}
		}
		return reasoningRule{
			known: true, kind: reasoningDeepSeekV4, effortSupported: true,
			defaultEffort: "high", effortMap: mapping,
		}
	case strings.HasPrefix(m, "kimi-k3.1-pro"):
		return reasoningRule{
			known: true, kind: reasoningKimi, effortSupported: true, preserveSupported: true,
			defaultEffort: "max",
			effortMap: map[string]string{
				"max": "max", "high": "high", "medium": "medium", "low": "low",
				"xhigh": "max", "minimal": "low", "none": "none",
			},
		}
	case strings.HasPrefix(m, "kimi-k3"):
		return reasoningRule{
			known: true, kind: reasoningKimi, alwaysThink: true, effortSupported: true,
			defaultEffort: "max",
			effortMap: map[string]string{
				"max": "max", "high": "max", "medium": "max", "low": "max",
				"xhigh": "max", "minimal": "max", "none": "none",
			},
		}
	case strings.HasPrefix(m, "glm-5.4"), strings.HasPrefix(m, "glm-5.3"):
		return reasoningRule{
			known: true, kind: reasoningGLM, alwaysThink: true, effortSupported: true,
			budgetSupported: true, defaultEffort: "max",
			effortMap: map[string]string{
				"minimal": "low", "low": "low", "medium": "high", "high": "high",
				"xhigh": "max", "max": "max", "none": "none",
			},
		}
	case strings.HasPrefix(m, "glm-5"):
		return reasoningRule{
			known: true, kind: reasoningGLM, effortSupported: true, budgetSupported: true,
			defaultEffort: "high",
			effortMap: map[string]string{
				"minimal": "high", "low": "high", "medium": "high", "high": "high",
				"xhigh": "max", "max": "max", "none": "none",
			},
		}
	default:
		return reasoningRule{}
	}
}

type reasoningState struct {
	enabled  *bool
	typ      string
	effort   string
	budget   *int
	preserve *bool
	display  string
	present  bool
}

func readReasoning(upstream string, req map[string]any) reasoningState {
	var s reasoningState
	if thinking, ok := req["thinking"].(map[string]any); ok {
		s.present = true
		applyThinking(&s, thinking)
	}
	if oc, ok := req["output_config"].(map[string]any); ok {
		if effort, ok := oc["effort"].(string); ok && strings.TrimSpace(effort) != "" {
			s.effort = strings.TrimSpace(effort)
			s.present = true
		}
	}
	if v, ok := req["reasoning_effort"].(string); ok && strings.TrimSpace(v) != "" {
		s.effort = strings.TrimSpace(v)
		s.present = true
	}
	if v, ok := req["enable_thinking"].(bool); ok {
		s.enabled = &v
		s.present = true
	} else if kwargs, ok := req["chat_template_kwargs"].(map[string]any); ok {
		if v, ok := kwargs["enable_thinking"].(bool); ok {
			s.enabled = &v
			s.present = true
		}
	}
	if v := intPtr(req["thinking_budget"]); v != nil {
		s.budget = v
		s.present = true
	}
	if v, ok := req["preserve_thinking"].(bool); ok {
		s.preserve = &v
		s.present = true
	}
	return s
}

func applyThinking(s *reasoningState, thinking map[string]any) {
	typ := strings.ToLower(strings.TrimSpace(strVal(thinking, "type")))
	switch typ {
	case "enabled":
		v := true
		s.enabled = &v
	case "disabled":
		v := false
		s.enabled = &v
	case "adaptive":
		v := true
		s.enabled = &v
		s.typ = typ
	default:
		if typ != "" {
			s.typ = typ
		}
	}
	if b := intPtr(thinking["budget_tokens"]); b != nil {
		s.budget = b
	}
	if display := strings.TrimSpace(strVal(thinking, "display")); display != "" {
		s.display = display
	}
}

func normalizeReasoning(s reasoningState, r reasoningRule) reasoningState {
	if !r.known || !s.present {
		return s
	}
	if !r.budgetSupported {
		s.budget = nil
	}
	if !r.preserveSupported {
		s.preserve = nil
	}
	if r.kind != reasoningQwen4 {
		s.display = ""
	}
	if r.alwaysThink {
		s.enabled = nil
		s.typ = ""
	}
	effort := strings.ToLower(strings.TrimSpace(s.effort))
	if effort == "none" {
		if r.alwaysThink {
			s.effort = ""
			return s
		}
		v := false
		s.enabled = &v
		s.effort = ""
		s.budget = nil
		return s
	}
	if s.enabled != nil && !*s.enabled {
		s.effort = ""
		s.budget = nil
		return s
	}
	switch {
	case !r.effortSupported:
		if effort != "" {
			if s.budget == nil {
				if v := budgetForEffort(effort); v > 0 {
					s.budget = &v
				}
			}
			s.effort = ""
		}
	case r.conflict && s.budget != nil && effort != "":
		s.effort = ""
	case effort != "":
		if mapped, ok := r.effortMap[effort]; ok {
			s.effort = mapped
		} else {
			s.effort = r.defaultEffort
		}
	}
	return s
}

func budgetForEffort(effort string) int {
	switch effort {
	case "minimal", "low":
		return 4096
	case "medium":
		return 8192
	case "high":
		return 16384
	case "xhigh", "max":
		return 32768
	}
	return 0
}

func adaptReasoning(upstream, model string, req map[string]any) {
	rule := reasoningRuleFor(model)
	if !rule.known {
		return
	}
	state := readReasoning(upstream, req)
	if !state.present {
		return
	}
	state = normalizeReasoning(state, rule)
	if strings.EqualFold(upstream, "anthropic") {
		writeAnthropicReasoning(req, state, rule)
		return
	}
	writeOpenAIReasoning(req, state)
}

func writeOpenAIReasoning(req map[string]any, s reasoningState) {
	delete(req, "thinking")
	delete(req, "output_config")
	if kwargs, ok := req["chat_template_kwargs"].(map[string]any); ok {
		delete(kwargs, "enable_thinking")
		if len(kwargs) == 0 {
			delete(req, "chat_template_kwargs")
		}
	}
	if s.enabled != nil {
		req["enable_thinking"] = *s.enabled
	} else {
		delete(req, "enable_thinking")
	}
	if s.effort != "" {
		req["reasoning_effort"] = s.effort
	} else {
		delete(req, "reasoning_effort")
	}
	if s.budget != nil {
		req["thinking_budget"] = *s.budget
	} else {
		delete(req, "thinking_budget")
	}
	if s.preserve != nil {
		req["preserve_thinking"] = *s.preserve
	} else {
		delete(req, "preserve_thinking")
	}
}

func writeAnthropicReasoning(req map[string]any, s reasoningState, rule reasoningRule) {
	for _, key := range []string{"enable_thinking", "reasoning_effort", "thinking_budget", "preserve_thinking"} {
		delete(req, key)
	}
	thinking := map[string]any{}
	switch {
	case s.enabled != nil && !*s.enabled:
		thinking["type"] = "disabled"
	case s.typ == "adaptive":
		thinking["type"] = "adaptive"
	case s.enabled != nil:
		thinking["type"] = "enabled"
	case s.budget != nil:
		thinking["type"] = "enabled"
	}
	if typ, _ := thinking["type"].(string); typ == "enabled" || typ == "adaptive" {
		if s.budget != nil {
			thinking["budget_tokens"] = *s.budget
		}
		if s.display != "" && rule.kind == reasoningQwen4 {
			thinking["display"] = s.display
		}
	}
	if len(thinking) > 0 {
		req["thinking"] = thinking
	} else {
		delete(req, "thinking")
	}
	oc := map[string]any{}
	if existing, ok := req["output_config"].(map[string]any); ok {
		for k, v := range existing {
			oc[k] = v
		}
	}
	if s.effort != "" {
		oc["effort"] = s.effort
	} else {
		delete(oc, "effort")
	}
	if len(oc) > 0 {
		req["output_config"] = oc
	} else {
		delete(req, "output_config")
	}
}

type cacheMode int

const (
	cacheUnknown cacheMode = iota
	cacheImplicitOnly
	cacheExplicit
)

func cacheModeFor(m string) cacheMode {
	if strings.HasPrefix(m, "deepseek") {
		return cacheImplicitOnly
	}
	for _, prefix := range []string{
		"qwen4-max", "qwen4-35b-a3b", "qwen3.8-max", "qwen3.8-2.4t-a95b", "qwen3.8-27b",
		"qwen3.7-max", "qwen3.7-plus", "qwen3.6-plus", "qwen3.5-plus", "qwen-plus",
		"qwen3.8-flash", "qwen3.7-flash", "qwen3.6-flash", "qwen3.5-flash", "qwen-flash",
		"qwen3-coder-flash", "qwen-plus-character", "qwen-doc-turbo",
		"kimi-k3.1-pro", "kimi-k3", "kimi-k2.6", "kimi-k2.5", "kimi-k2.7-code",
		"glm-5.1",
	} {
		if strings.HasPrefix(m, prefix) {
			return cacheExplicit
		}
	}
	return cacheUnknown
}

type markerRef struct {
	container map[string]any
}

func adaptCache(upstream, model string, req map[string]any) {
	switch cacheModeFor(model) {
	case cacheImplicitOnly:
		stripCacheMarkers(req)
		return
	case cacheExplicit:
	default:
		return
	}
	refs := collectMarkers(req)
	valid := refs[:0]
	for _, ref := range refs {
		if normalizeMarker(ref.container, model) {
			valid = append(valid, ref)
		}
	}
	if len(valid) > maxCacheMarkers {
		drop := len(valid) - maxCacheMarkers
		for _, ref := range valid[:drop] {
			delete(ref.container, "cache_control")
		}
		valid = valid[drop:]
	}
	if len(valid) > 0 {
		return
	}
	if estimatePromptTokens(req) < minCacheTokens {
		return
	}
	if strings.EqualFold(upstream, "anthropic") {
		injectAnthropicMarkers(req)
		return
	}
	injectOpenAIMarkers(req)
}

func normalizeMarker(container map[string]any, model string) bool {
	m, ok := container["cache_control"].(map[string]any)
	if !ok {
		delete(container, "cache_control")
		return false
	}
	typ, _ := m["type"].(string)
	if typ == "" {
		m["type"] = "ephemeral"
		typ = "ephemeral"
	}
	if typ != "ephemeral" {
		delete(container, "cache_control")
		return false
	}
	if ttl, ok := m["ttl"].(string); ok {
		if ttl != "5m" && ttl != "1h" {
			delete(m, "ttl")
		} else if ttl == "1h" && !strings.HasPrefix(model, "kimi-k3") {
			delete(m, "ttl")
		}
	}
	return true
}

func collectMarkers(req map[string]any) []markerRef {
	var refs []markerRef
	if _, ok := req["cache_control"].(map[string]any); ok {
		refs = append(refs, markerRef{container: req})
	}
	if system, ok := req["system"].([]any); ok {
		for _, item := range system {
			if block, ok := item.(map[string]any); ok {
				refs = appendBlockMarkers(refs, block)
			}
		}
	}
	if messages, ok := req["messages"].([]any); ok {
		for _, item := range messages {
			msg, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if _, has := msg["cache_control"].(map[string]any); has {
				refs = append(refs, markerRef{container: msg})
			}
			if blocks, ok := msg["content"].([]any); ok {
				for _, b := range blocks {
					if block, ok := b.(map[string]any); ok {
						refs = appendBlockMarkers(refs, block)
					}
				}
			}
		}
	}
	return refs
}

func appendBlockMarkers(refs []markerRef, block map[string]any) []markerRef {
	if _, has := block["cache_control"].(map[string]any); has {
		refs = append(refs, markerRef{container: block})
	}
	if nested, ok := block["content"].([]any); ok {
		for _, item := range nested {
			if part, ok := item.(map[string]any); ok {
				refs = appendBlockMarkers(refs, part)
			}
		}
	}
	return refs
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

func injectAnthropicMarkers(req map[string]any) {
	systemTokens := 0
	if system, ok := req["system"]; ok {
		systemTokens = estimateValueTokens(system)
	}
	toolsTokens := estimateValueTokens(req["tools"])
	if systemTokens+toolsTokens >= minCacheTokens {
		markAnthropicSystem(req)
	}
	markLastMessage(req)
}

func markAnthropicSystem(req map[string]any) {
	marker := map[string]any{"type": "ephemeral"}
	switch system := req["system"].(type) {
	case string:
		if system != "" {
			req["system"] = []any{map[string]any{"type": "text", "text": system, "cache_control": marker}}
		}
	case []any:
		for i := len(system) - 1; i >= 0; i-- {
			block, ok := system[i].(map[string]any)
			if !ok {
				continue
			}
			typ, _ := block["type"].(string)
			if typ != "" && typ != "text" {
				continue
			}
			if _, has := block["cache_control"]; !has {
				block["cache_control"] = marker
			}
			return
		}
	}
}

func markLastMessage(req map[string]any) {
	messages, ok := req["messages"].([]any)
	if !ok || len(messages) == 0 {
		return
	}
	msg, ok := messages[len(messages)-1].(map[string]any)
	if !ok {
		return
	}
	markMessageContent(msg, map[string]any{"type": "ephemeral"})
}

func markMessageContent(msg map[string]any, marker map[string]any) {
	switch content := msg["content"].(type) {
	case string:
		if content != "" {
			msg["content"] = []any{map[string]any{"type": "text", "text": content, "cache_control": marker}}
		}
	case []any:
		for i := len(content) - 1; i >= 0; i-- {
			block, ok := content[i].(map[string]any)
			if !ok {
				continue
			}
			typ, _ := block["type"].(string)
			if typ == "" || typ == "text" || typ == "tool_result" || typ == "tool_use" || typ == "input_text" || typ == "output_text" {
				if _, has := block["cache_control"]; !has {
					block["cache_control"] = marker
				}
				return
			}
		}
	}
}

func injectOpenAIMarkers(req map[string]any) {
	messages, ok := req["messages"].([]any)
	if !ok || len(messages) == 0 {
		return
	}
	toolsTokens := estimateValueTokens(req["tools"])
	systemTokens := 0
	systemIdx := -1
	for i, item := range messages {
		msg, ok := item.(map[string]any)
		if !ok {
			continue
		}
		role, _ := msg["role"].(string)
		if role == "system" || role == "developer" {
			systemTokens += estimateValueTokens(msg["content"])
			systemIdx = i
		}
	}
	marker := map[string]any{"type": "ephemeral"}
	if systemIdx >= 0 && toolsTokens+systemTokens >= minCacheTokens {
		markMessageContent(messages[systemIdx].(map[string]any), map[string]any{"type": "ephemeral"})
	}
	lastIdx := len(messages) - 1
	if lastIdx == systemIdx {
		return
	}
	last, ok := messages[lastIdx].(map[string]any)
	if !ok {
		return
	}
	markMessageContent(last, marker)
}

func estimatePromptTokens(req map[string]any) int {
	total := estimateValueTokens(req["tools"])
	total += estimateValueTokens(req["system"])
	total += estimateValueTokens(req["messages"])
	return total
}

func estimateValueTokens(v any) int {
	switch x := v.(type) {
	case string:
		return estimateTextTokens(x)
	case []any:
		total := 0
		for _, item := range x {
			total += estimateValueTokens(item)
		}
		return total
	case map[string]any:
		// Conversation maps: count textual content and tool arguments, not JSON keys.
		if _, ok := x["role"]; ok {
			total := estimateValueTokens(x["content"])
			total += estimateValueTokens(x["tool_calls"])
			total += estimateValueTokens(x["reasoning_content"])
			return total
		}
		total := 0
		for k, item := range x {
			if k == "cache_control" {
				continue
			}
			total += estimateValueTokens(item)
		}
		return total
	default:
		if v == nil {
			return 0
		}
		b, err := json.Marshal(v)
		if err != nil {
			return 0
		}
		return estimateTextTokens(string(b))
	}
}

func estimateTextTokens(s string) int {
	ascii, nonASCII := 0, 0
	for _, r := range s {
		if r < 128 {
			ascii++
		} else {
			nonASCII++
		}
	}
	return (ascii+3)/4 + nonASCII
}

func strVal(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func intPtr(v any) *int {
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
	}
	return nil
}
