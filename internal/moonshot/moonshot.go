// Package moonshot adapts gateway requests to Moonshot / Kimi API rules.
//
// Kimi K3 always reasons with preserved thinking and exposes effort through the
// protocol-native field (reasoning_effort / reasoning.effort / output_config).
// K2 models use the legacy thinking object, with K2.7 unable to disable
// thinking. Moonshot uses implicit prefix caching rather than nested
// cache_control markers, and its Anthropic endpoint authenticates with the
// same Bearer token as the OpenAI endpoints.
package moonshot

import (
	"math"
	"net/url"
	"strings"
	"unicode/utf8"
)

const (
	maxStopItems             = 5
	maxStopBytes             = 32
	k3MaxOutputTokens        = 1048576
	defaultAnthropicMaxToken = 4096
)

// IsEndpoint reports whether baseURL points at a Moonshot / Kimi endpoint.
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
	for _, suffix := range []string{"moonshot.cn", "moonshot.ai", "kimi.ai"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

type modelFamily int

const (
	familyUnknown modelFamily = iota
	familyK3
	familyK27
	familyK2
)

func familyOf(model string) modelFamily {
	name := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	switch {
	case strings.Contains(name, "kimi-k3"), name == "k3", strings.HasPrefix(name, "k3-"):
		return familyK3
	case strings.Contains(name, "kimi-k2.7"), strings.Contains(name, "k2.7"):
		return familyK27
	case strings.Contains(name, "kimi-k2"), name == "k2", strings.HasPrefix(name, "k2-"):
		return familyK2
	}
	return familyUnknown
}

type thinkingState struct {
	typeVal     string
	hasType     bool
	hasEnable   bool
	enable      bool
	keepAll     bool
	hasKeep     bool
	hasPreserve bool
	preserve    bool
	effortRaw   string
	hasEffort   bool
}

func extractThinking(req map[string]any) thinkingState {
	var st thinkingState
	if thinking, ok := req["thinking"].(map[string]any); ok {
		raw := strings.ToLower(strings.TrimSpace(strVal(thinking, "type")))
		if raw != "" {
			st.hasType = true
			switch raw {
			case "adaptive", "enabled":
				st.typeVal = "enabled"
			case "disabled", "off", "none":
				st.typeVal = "disabled"
			}
		}
		if keep := strings.ToLower(strings.TrimSpace(strVal(thinking, "keep"))); keep != "" {
			st.hasKeep = true
			if keep == "all" {
				st.keepAll = true
			}
		}
	}
	if enable, ok := boolVal(req, "enable_thinking"); ok {
		st.hasEnable = true
		st.enable = enable
	}
	if ct, ok := req["chat_template_kwargs"].(map[string]any); ok {
		if enable, ok := boolVal(ct, "enable_thinking"); ok && !st.hasEnable {
			st.hasEnable = true
			st.enable = enable
		}
	}
	if preserve, ok := boolVal(req, "preserve_thinking"); ok {
		st.hasPreserve = true
		st.preserve = preserve
	}
	if raw := strings.TrimSpace(strVal(req, "reasoning_effort")); raw != "" {
		st.effortRaw = raw
		st.hasEffort = true
	}
	if oc, ok := req["output_config"].(map[string]any); ok {
		if raw := strings.TrimSpace(strVal(oc, "effort")); raw != "" {
			st.effortRaw = raw
			st.hasEffort = true
		}
	}
	if reasoning, ok := req["reasoning"].(map[string]any); ok {
		if raw := strings.TrimSpace(strVal(reasoning, "effort")); raw != "" {
			st.effortRaw = raw
			st.hasEffort = true
		}
	}
	return st
}

func preserveAll(st thinkingState) bool {
	return st.keepAll || (st.hasPreserve && st.preserve)
}

func mapK3Effort(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "low", "minimal":
		return "low", true
	case "medium", "high":
		return "high", true
	case "xhigh", "max":
		return "max", true
	case "none", "off", "disabled", "disable":
		return "low", true
	}
	return "", false
}

func mapEffortState(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "none", "off", "disabled", "disable":
		return "disabled", true
	case "low", "minimal", "medium", "high", "xhigh", "max":
		return "enabled", true
	}
	return "", false
}

func resolveK3Effort(st thinkingState) string {
	if !st.hasType && !st.hasEnable && !st.hasEffort {
		return ""
	}
	disabled := st.typeVal == "disabled" || (st.hasEnable && !st.enable)
	if disabled {
		return "low"
	}
	if st.hasEffort {
		if effort, ok := mapK3Effort(st.effortRaw); ok {
			return effort
		}
	}
	return ""
}

func resolveK27Thinking(st thinkingState) map[string]any {
	if !st.hasType && !st.hasEnable && !st.hasEffort && !st.hasKeep && !st.hasPreserve {
		return nil
	}
	thinking := map[string]any{"type": "enabled"}
	if preserveAll(st) {
		thinking["keep"] = "all"
	}
	return thinking
}

func resolveK2Thinking(st thinkingState) map[string]any {
	typ := ""
	if st.hasType {
		typ = st.typeVal
	}
	if typ == "" && st.hasEnable {
		if st.enable {
			typ = "enabled"
		} else {
			typ = "disabled"
		}
	}
	if typ == "" && st.hasEffort {
		if mapped, ok := mapEffortState(st.effortRaw); ok {
			typ = mapped
		}
	}
	if typ == "" && preserveAll(st) {
		typ = "enabled"
	}
	if typ == "" {
		return nil
	}
	thinking := map[string]any{"type": typ}
	if typ == "enabled" && preserveAll(st) {
		thinking["keep"] = "all"
	}
	return thinking
}

// AdaptRequest rewrites a request for Moonshot. upstream is the protocol sent
// to the provider ("openai", "anthropic", or "responses").
func AdaptRequest(upstream, model string, req map[string]any) {
	if req == nil {
		return
	}
	cacheFound, cacheTTL := stripCacheMarkers(req)
	family := familyOf(model)
	state := extractThinking(req)

	switch strings.ToLower(strings.TrimSpace(upstream)) {
	case "anthropic":
		adaptAnthropic(req, family, state, cacheFound, cacheTTL)
	case "responses":
		adaptResponses(req, family, state, cacheFound, cacheTTL)
	default:
		adaptChat(req, family, state, cacheFound, cacheTTL)
	}
}

func adaptChat(req map[string]any, family modelFamily, st thinkingState, cacheFound bool, cacheTTL string) {
	normalizeImplicitCache(req, cacheFound, cacheTTL)
	downgradeChatRoles(req)
	preserveChatReasoning(req)
	cleanChatThinkingFields(req)
	cleanUnsupportedSampling(req)
	normalizeChatMaxTokens(req, family)
	normalizeChatStop(req)
	adaptChatToolChoice(req)

	switch family {
	case familyK3:
		if effort := resolveK3Effort(st); effort != "" {
			req["reasoning_effort"] = effort
		}
	case familyK27:
		if thinking := resolveK27Thinking(st); thinking != nil {
			req["thinking"] = thinking
		}
	case familyK2:
		if thinking := resolveK2Thinking(st); thinking != nil {
			req["thinking"] = thinking
		}
	}
}

func adaptResponses(req map[string]any, family modelFamily, st thinkingState, cacheFound bool, cacheTTL string) {
	normalizeImplicitCache(req, cacheFound, cacheTTL)
	normalizeResponsesRoles(req)
	cleanResponsesThinkingFields(req)
	cleanUnsupportedSampling(req)
	delete(req, "stop")
	delete(req, "stop_sequences")
	normalizeResponsesMaxTokens(req, family)
	adaptResponsesToolChoice(req)

	if family == familyK3 {
		if effort := resolveK3Effort(st); effort != "" {
			req["reasoning"] = map[string]any{"effort": effort}
		}
	}
}

func adaptAnthropic(req map[string]any, family modelFamily, st thinkingState, cacheFound bool, cacheTTL string) {
	normalizeAnthropicCache(req, cacheFound, cacheTTL)
	cleanAnthropicThinkingFields(req)
	cleanUnsupportedSampling(req)
	normalizeAnthropicMaxTokens(req)
	normalizeAnthropicStopSequences(req)
	adaptAnthropicToolChoice(req)
	cleanAnthropicOutputConfig(req, family, st)
}

func cleanUnsupportedSampling(req map[string]any) {
	for _, key := range []string{
		"temperature",
		"top_p",
		"top_k",
		"n",
		"presence_penalty",
		"frequency_penalty",
		"logit_bias",
		"seed",
		"service_tier",
		"user",
	} {
		delete(req, key)
	}
}

func cleanChatThinkingFields(req map[string]any) {
	for _, key := range []string{
		"thinking",
		"reasoning",
		"reasoning_effort",
		"output_config",
		"enable_thinking",
		"thinking_budget",
		"preserve_thinking",
		"chat_template_kwargs",
	} {
		delete(req, key)
	}
}

func cleanResponsesThinkingFields(req map[string]any) {
	for _, key := range []string{
		"thinking",
		"reasoning",
		"reasoning_effort",
		"output_config",
		"enable_thinking",
		"thinking_budget",
		"preserve_thinking",
		"chat_template_kwargs",
	} {
		delete(req, key)
	}
}

func cleanAnthropicThinkingFields(req map[string]any) {
	for _, key := range []string{
		"thinking",
		"reasoning",
		"reasoning_effort",
		"enable_thinking",
		"thinking_budget",
		"preserve_thinking",
		"chat_template_kwargs",
	} {
		delete(req, key)
	}
}

func cleanAnthropicOutputConfig(req map[string]any, family modelFamily, st thinkingState) {
	oc, ok := req["output_config"].(map[string]any)
	if !ok {
		if _, exists := req["output_config"]; exists {
			delete(req, "output_config")
		}
		return
	}
	format, hasFormat := oc["format"]
	delete(oc, "effort")
	for key := range oc {
		if key != "format" {
			delete(oc, key)
		}
	}
	if family == familyK3 {
		if effort := resolveK3Effort(st); effort != "" {
			oc["effort"] = effort
		}
	}
	if hasFormat {
		oc["format"] = format
	}
	if len(oc) == 0 {
		delete(req, "output_config")
	}
}

func downgradeChatRoles(req map[string]any) {
	items, ok := req["messages"].([]any)
	if !ok {
		return
	}
	for _, item := range items {
		msg, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(strVal(msg, "role")), "developer") {
			msg["role"] = "system"
		}
	}
}

func preserveChatReasoning(req map[string]any) {
	items, ok := req["messages"].([]any)
	if !ok {
		return
	}
	for _, item := range items {
		msg, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(strVal(msg, "role")), "assistant") {
			delete(msg, "encrypted_content")
		}
	}
}

func normalizeResponsesRoles(req map[string]any) {
	items, ok := req["input"].([]any)
	if !ok {
		return
	}
	for _, item := range items {
		msg, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(strVal(msg, "role")), "system") {
			msg["role"] = "developer"
		}
	}
}

func normalizeImplicitCache(req map[string]any, found bool, markerTTL string) {
	raw, exists := req["prompt_cache_options"]
	existing, isMap := raw.(map[string]any)
	if !found && !exists {
		return
	}
	if !isMap && !found {
		delete(req, "prompt_cache_options")
		return
	}
	ttl := markerTTL
	if ttl == "" && isMap {
		ttl = validTTL(strVal(existing, "ttl"))
	}
	if ttl == "" {
		ttl = "5m"
	}
	req["prompt_cache_options"] = map[string]any{
		"mode": "implicit",
		"ttl":  ttl,
	}
}

func normalizeAnthropicCache(req map[string]any, found bool, markerTTL string) {
	if !found {
		return
	}
	marker := map[string]any{"type": "ephemeral"}
	if ttl := validTTL(markerTTL); ttl != "" {
		marker["ttl"] = ttl
	}
	req["cache_control"] = marker
}

func validTTL(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "5m":
		return "5m"
	case "1h":
		return "1h"
	}
	return ""
}

func strongerTTL(a, b string) string {
	rank := func(v string) int {
		switch v {
		case "1h":
			return 2
		case "5m":
			return 1
		}
		return 0
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}

func stripCacheMarkers(v any) (bool, string) {
	found := false
	ttl := ""
	var walk func(any)
	walk = func(node any) {
		switch x := node.(type) {
		case map[string]any:
			if marker, ok := x["cache_control"]; ok {
				found = true
				ttl = strongerTTL(ttl, markerTTL(marker))
				delete(x, "cache_control")
			}
			if marker, ok := x["prompt_cache_breakpoint"]; ok {
				found = true
				ttl = strongerTTL(ttl, markerTTL(marker))
				delete(x, "prompt_cache_breakpoint")
			}
			for _, child := range x {
				walk(child)
			}
		case []any:
			for _, child := range x {
				walk(child)
			}
		case []map[string]any:
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(v)
	return found, ttl
}

func markerTTL(v any) string {
	switch x := v.(type) {
	case string:
		return validTTL(x)
	case map[string]any:
		return validTTL(strVal(x, "ttl"))
	}
	return ""
}

func adaptChatToolChoice(req map[string]any) {
	choice, ok := req["tool_choice"]
	if !ok {
		return
	}
	if normalized, ok := normalizeChatToolChoice(choice); ok {
		req["tool_choice"] = normalized
		return
	}
	delete(req, "tool_choice")
}

func normalizeChatToolChoice(choice any) (any, bool) {
	switch x := choice.(type) {
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "auto", "none", "required":
			return strings.ToLower(strings.TrimSpace(x)), true
		case "any":
			return "required", true
		}
	case map[string]any:
		typ := strings.ToLower(strings.TrimSpace(strVal(x, "type")))
		switch typ {
		case "auto", "none", "required":
			return typ, true
		case "any":
			return "required", true
		case "function":
			name := strings.TrimSpace(strVal(x, "name"))
			if fn, ok := x["function"].(map[string]any); ok {
				if nested := strings.TrimSpace(strVal(fn, "name")); nested != "" {
					name = nested
				}
			}
			if name != "" {
				return map[string]any{
					"type":     "function",
					"function": map[string]any{"name": name},
				}, true
			}
		case "tool":
			name := strings.TrimSpace(strVal(x, "name"))
			if fn, ok := x["function"].(map[string]any); ok && name == "" {
				name = strings.TrimSpace(strVal(fn, "name"))
			}
			if name != "" {
				return map[string]any{
					"type":     "function",
					"function": map[string]any{"name": name},
				}, true
			}
		}
	}
	return nil, false
}

func adaptResponsesToolChoice(req map[string]any) {
	choice, ok := req["tool_choice"]
	if !ok {
		return
	}
	if s, ok := choice.(string); ok && strings.EqualFold(strings.TrimSpace(s), "auto") {
		req["tool_choice"] = "auto"
		return
	}
	req["tool_choice"] = "auto"
}

func adaptAnthropicToolChoice(req map[string]any) {
	choice, ok := req["tool_choice"]
	if !ok {
		return
	}
	if normalized, ok := normalizeAnthropicToolChoice(choice); ok {
		req["tool_choice"] = normalized
		return
	}
	delete(req, "tool_choice")
}

func normalizeAnthropicToolChoice(choice any) (any, bool) {
	switch x := choice.(type) {
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "auto":
			return map[string]any{"type": "auto"}, true
		case "any", "required":
			return map[string]any{"type": "any"}, true
		case "none":
			return map[string]any{"type": "none"}, true
		}
	case map[string]any:
		switch strings.ToLower(strings.TrimSpace(strVal(x, "type"))) {
		case "auto":
			return map[string]any{"type": "auto"}, true
		case "any", "required", "tool":
			return map[string]any{"type": "any"}, true
		case "none":
			return map[string]any{"type": "none"}, true
		}
	}
	return nil, false
}

func normalizeChatMaxTokens(req map[string]any, family modelFamily) {
	raw, ok := req["max_completion_tokens"]
	if !ok {
		raw, ok = req["max_tokens"]
	}
	delete(req, "max_tokens")
	delete(req, "max_completion_tokens")
	if !ok {
		return
	}
	maxAllowed := 0
	if family == familyK3 {
		maxAllowed = k3MaxOutputTokens
	}
	if value, ok := normalizePositiveInt(raw, maxAllowed); ok {
		req["max_completion_tokens"] = value
	}
}

func normalizeResponsesMaxTokens(req map[string]any, family modelFamily) {
	raw, ok := req["max_output_tokens"]
	if !ok {
		raw, ok = req["max_tokens"]
	}
	delete(req, "max_tokens")
	delete(req, "max_output_tokens")
	if !ok {
		return
	}
	maxAllowed := 0
	if family == familyK3 {
		maxAllowed = k3MaxOutputTokens
	}
	if value, ok := normalizePositiveInt(raw, maxAllowed); ok {
		req["max_output_tokens"] = value
	}
}

func normalizeAnthropicMaxTokens(req map[string]any) {
	raw, ok := req["max_tokens"]
	if !ok {
		req["max_tokens"] = defaultAnthropicMaxToken
		return
	}
	value, ok := normalizePositiveInt(raw, 0)
	if !ok {
		req["max_tokens"] = defaultAnthropicMaxToken
		return
	}
	req["max_tokens"] = value
}

func normalizePositiveInt(raw any, max int) (int, bool) {
	n, ok := intVal(raw)
	if !ok {
		return 0, false
	}
	if n < 1 {
		n = 1
	}
	if max > 0 && n > max {
		n = max
	}
	return n, true
}

func intVal(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int8:
		return int(n), true
	case int16:
		return int(n), true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case uint:
		return int(n), true
	case uint8:
		return int(n), true
	case uint16:
		return int(n), true
	case uint32:
		return int(n), true
	case uint64:
		return int(n), true
	case float32:
		if math.IsNaN(float64(n)) || math.IsInf(float64(n), 0) {
			return 0, false
		}
		return int(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return int(n), true
	}
	return 0, false
}

func normalizeChatStop(req map[string]any) {
	raw, ok := req["stop"]
	if !ok {
		return
	}
	if s, ok := raw.(string); ok {
		if s == "" {
			delete(req, "stop")
			return
		}
		req["stop"] = truncateUTF8(s, maxStopBytes)
		return
	}
	items, ok := normalizeStopItems(raw, false)
	if !ok {
		delete(req, "stop")
		return
	}
	req["stop"] = items
}

func normalizeAnthropicStopSequences(req map[string]any) {
	raw, ok := req["stop_sequences"]
	if !ok {
		return
	}
	items, ok := normalizeStopItems(raw, true)
	if !ok {
		delete(req, "stop_sequences")
		return
	}
	req["stop_sequences"] = items
}

func normalizeStopItems(raw any, wrapString bool) ([]any, bool) {
	var values []string
	switch x := raw.(type) {
	case string:
		if wrapString {
			values = []string{x}
		} else {
			return nil, false
		}
	case []any:
		for _, item := range x {
			if s, ok := item.(string); ok {
				values = append(values, s)
			}
		}
	case []string:
		values = append(values, x...)
	default:
		return nil, false
	}
	out := make([]any, 0, min(len(values), maxStopItems))
	for _, s := range values {
		if s == "" {
			continue
		}
		out = append(out, truncateUTF8(s, maxStopBytes))
		if len(out) == maxStopItems {
			break
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

func truncateUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.ValidString(s[:cut]) {
		cut--
	}
	return s[:cut]
}

func boolVal(m map[string]any, key string) (bool, bool) {
	v, ok := m[key]
	if !ok {
		return false, false
	}
	b, ok := v.(bool)
	return b, ok
}

func strVal(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}
