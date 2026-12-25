// Package minimax adapts gateway requests to MiniMax API rules.
//
// MiniMax exposes OpenAI-compatible (/v1) and Anthropic-compatible
// (/anthropic) endpoints. Thinking capability differs per model, automatic
// prefix caching replaces cache_control markers, and only auto tool choice is
// supported.
package minimax

import (
	"net/url"
	"strings"
)

// IsEndpoint reports whether baseURL points at a MiniMax endpoint.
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
	for _, suffix := range []string{"minimax.cn", "minimaxi.com", "minimax.chat"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

type modelFamily int

const (
	modelUnknown modelFamily = iota
	modelForcedAdaptive
	modelM3
	modelDeepSeekFlash
)

func familyOf(model string) modelFamily {
	name := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	switch {
	case strings.Contains(name, "deepseek-flash"):
		return modelDeepSeekFlash
	case strings.Contains(name, "minimax-m4"),
		strings.Contains(name, "minimax-internal-model"),
		strings.Contains(name, "minimax-m3.1-flash"):
		return modelForcedAdaptive
	case name == "minimax-m3":
		return modelM3
	}
	return modelUnknown
}

func isInternalModel(model string) bool {
	name := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	return strings.Contains(name, "minimax-internal-model")
}

type thinkingState struct {
	typeVal   string
	hasType   bool
	hasEnable bool
	enable    bool
	display   string
	effortRaw string
	hasEffort bool
	summary   string
}

type resolvedThinking struct {
	typ     string
	effort  string
	display string
	summary string
	model   modelFamily
}

// AdaptRequest rewrites a request for MiniMax. upstream is the protocol sent
// to the provider ("openai", "anthropic", or "responses").
func AdaptRequest(upstream, model string, req map[string]any) {
	if req == nil {
		return
	}
	stripCacheMarkers(req)
	downgradeDeveloperRoles(req)
	adaptToolChoice(req, upstream)
	adaptN(req)

	family := familyOf(model)
	state := extractThinking(req)
	resolved := resolveThinking(family, isInternalModel(model), state)

	switch strings.ToLower(strings.TrimSpace(upstream)) {
	case "anthropic":
		adaptAnthropic(req, resolved)
	case "responses":
		adaptResponses(req, resolved)
	default:
		adaptOpenAI(req, resolved)
	}
}

func extractThinking(req map[string]any) thinkingState {
	var st thinkingState
	if thinking, ok := req["thinking"].(map[string]any); ok {
		if raw := strings.ToLower(strings.TrimSpace(strVal(thinking, "type"))); raw != "" {
			st.hasType = true
			switch raw {
			case "adaptive", "enabled":
				st.typeVal = "adaptive"
			case "disabled", "off":
				st.typeVal = "disabled"
			}
		}
		if display := strings.ToLower(strings.TrimSpace(strVal(thinking, "display"))); display != "" {
			st.display = display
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
		if summary := strings.ToLower(strings.TrimSpace(strVal(reasoning, "summary"))); summary != "" {
			st.summary = summary
		}
	}
	return st
}

func resolveThinking(family modelFamily, internal bool, st thinkingState) resolvedThinking {
	typeIntent := st.typeVal
	if !st.hasType && st.hasEnable {
		if st.enable {
			typeIntent = "adaptive"
		} else {
			typeIntent = "disabled"
		}
	}
	if st.hasType && st.typeVal == "" && st.hasEnable {
		if st.enable {
			typeIntent = "adaptive"
		} else {
			typeIntent = "disabled"
		}
	}
	effort := normalizeEffort(st.effortRaw)
	res := resolvedThinking{model: family}

	switch family {
	case modelForcedAdaptive:
		if internal {
			if st.display == "summarized" || st.display == "omitted" {
				res.display = st.display
			}
			if st.summary == "auto" || st.summary == "concise" || st.summary == "detailed" {
				res.summary = st.summary
			}
		}
		hasControl := st.hasType || st.hasEnable || st.hasEffort
		if !hasControl {
			return res
		}
		switch typeIntent {
		case "disabled":
			// These models cannot disable thinking; keep it adaptive at the
			// lowest supported depth.
			res.typ = "adaptive"
			res.effort = "low"
		case "adaptive":
			res.typ = "adaptive"
			switch effort {
			case "low", "medium", "high", "xhigh", "max":
				res.effort = effort
			case "minimal", "none":
				res.effort = "low"
			}
		default:
			switch effort {
			case "low", "medium", "high", "xhigh", "max":
				res.typ = "adaptive"
				res.effort = effort
			case "minimal", "none":
				res.typ = "adaptive"
				res.effort = "low"
			}
		}
	case modelM3:
		if typeIntent == "disabled" || (typeIntent == "" && effort == "none") {
			res.typ = "disabled"
		} else if typeIntent == "adaptive" {
			res.typ = "adaptive"
		}
	case modelDeepSeekFlash:
		if typeIntent == "disabled" {
			res.typ = "disabled"
			break
		}
		if typeIntent == "adaptive" {
			res.typ = "adaptive"
			switch effort {
			case "low", "medium", "high", "xhigh", "max":
				res.effort = effort
			case "minimal":
				res.effort = "low"
			}
			break
		}
		switch effort {
		case "none":
			res.typ = "disabled"
		case "low", "medium", "high", "xhigh", "max":
			res.typ = "adaptive"
			res.effort = effort
		case "minimal":
			res.typ = "adaptive"
			res.effort = "low"
		}
	default:
		res.typ = typeIntent
		switch effort {
		case "none":
			res.typ = "disabled"
		case "low", "medium", "high", "xhigh", "max":
			res.effort = effort
		case "minimal":
			res.effort = "low"
		}
		if res.typ == "disabled" {
			res.effort = ""
		}
	}
	return res
}

func adaptAnthropic(req map[string]any, res resolvedThinking) {
	cleanGenericFields(req, false)
	delete(req, "reasoning_effort")
	delete(req, "reasoning")

	if res.typ == "" {
		delete(req, "thinking")
	} else {
		thinking := map[string]any{"type": res.typ}
		if res.typ == "adaptive" && res.display != "" {
			thinking["display"] = res.display
		}
		req["thinking"] = thinking
	}
	writeOutputConfigEffort(req, res.effort)
	cleanSampling(req, res)
	cleanServiceTier(req, res.model)
}

func adaptOpenAI(req map[string]any, res resolvedThinking) {
	cleanGenericFields(req, true)
	delete(req, "output_config")
	delete(req, "reasoning")

	if res.typ == "" {
		delete(req, "thinking")
	} else {
		thinking := map[string]any{"type": res.typ}
		if res.typ == "adaptive" && res.display != "" {
			thinking["display"] = res.display
		}
		req["thinking"] = thinking
	}
	if res.effort == "" || res.typ == "disabled" {
		delete(req, "reasoning_effort")
	} else {
		req["reasoning_effort"] = res.effort
	}
	cleanSampling(req, res)
	cleanServiceTier(req, res.model)
}

func adaptResponses(req map[string]any, res resolvedThinking) {
	cleanGenericFields(req, true)
	delete(req, "thinking")
	delete(req, "output_config")
	delete(req, "reasoning_effort")

	reasoning := map[string]any{}
	switch res.model {
	case modelForcedAdaptive:
		if res.effort != "" {
			reasoning["effort"] = res.effort
		}
		if res.summary != "" {
			reasoning["summary"] = res.summary
		}
	case modelM3:
		if res.typ == "adaptive" {
			// MiniMax-M3 has no effort depth control; Responses still needs a
			// reasoning request to enable thinking.
			reasoning["effort"] = "high"
		}
	case modelDeepSeekFlash:
		if res.typ == "disabled" {
			reasoning["effort"] = "none"
		} else if res.effort != "" {
			reasoning["effort"] = res.effort
		}
	default:
		if res.effort != "" {
			reasoning["effort"] = res.effort
		} else if res.typ == "disabled" {
			reasoning["effort"] = "none"
		}
	}
	if len(reasoning) == 0 {
		delete(req, "reasoning")
	} else {
		req["reasoning"] = reasoning
	}
	cleanSampling(req, res)
	cleanServiceTier(req, res.model)
}

func cleanGenericFields(req map[string]any, dropChatTemplate bool) {
	delete(req, "enable_thinking")
	delete(req, "thinking_budget")
	delete(req, "preserve_thinking")
	if ct, ok := req["chat_template_kwargs"].(map[string]any); ok {
		delete(ct, "enable_thinking")
		if len(ct) == 0 {
			delete(req, "chat_template_kwargs")
		}
	}
	if dropChatTemplate {
		delete(req, "chat_template_kwargs")
	}
}

func writeOutputConfigEffort(req map[string]any, effort string) {
	oc, _ := req["output_config"].(map[string]any)
	if effort == "" {
		if oc == nil {
			return
		}
		delete(oc, "effort")
		if len(oc) == 0 {
			delete(req, "output_config")
		}
		return
	}
	if oc == nil {
		oc = map[string]any{}
	}
	oc["effort"] = effort
	req["output_config"] = oc
}

func cleanSampling(req map[string]any, res resolvedThinking) {
	switch res.model {
	case modelForcedAdaptive, modelM3:
		delete(req, "temperature")
		delete(req, "top_p")
	case modelDeepSeekFlash:
		thinkingOn := res.typ != "disabled"
		if thinkingOn {
			delete(req, "temperature")
			if v, ok := numberVal(req["top_p"]); ok {
				req["top_p"] = clamp(v, 0.95, 1)
			} else {
				delete(req, "top_p")
			}
		} else {
			if v, ok := numberVal(req["temperature"]); ok {
				req["temperature"] = clamp(v, 0, 2)
			} else {
				delete(req, "temperature")
			}
			delete(req, "top_p")
		}
	}
}

func cleanServiceTier(req map[string]any, family modelFamily) {
	if family != modelM3 {
		delete(req, "service_tier")
		return
	}
	raw, ok := req["service_tier"]
	if !ok {
		return
	}
	tier := strings.ToLower(strings.TrimSpace(asString(raw)))
	if tier != "standard" && tier != "priority" {
		delete(req, "service_tier")
		return
	}
	req["service_tier"] = tier
}

func adaptToolChoice(req map[string]any, upstream string) {
	choice, ok := req["tool_choice"]
	if !ok {
		return
	}
	switch strings.ToLower(strings.TrimSpace(upstream)) {
	case "anthropic":
		if m, ok := choice.(map[string]any); ok {
			if strings.EqualFold(strings.TrimSpace(strVal(m, "type")), "auto") && len(m) == 1 {
				return
			}
		}
		req["tool_choice"] = map[string]any{"type": "auto"}
	default:
		if s, ok := choice.(string); ok && strings.EqualFold(strings.TrimSpace(s), "auto") {
			req["tool_choice"] = "auto"
			return
		}
		req["tool_choice"] = "auto"
	}
}

func adaptN(req map[string]any) {
	n, ok := req["n"]
	if !ok {
		return
	}
	if v, ok := numberVal(n); ok && v == 1 {
		return
	}
	req["n"] = 1
}

func downgradeDeveloperRoles(req map[string]any) {
	for _, key := range []string{"messages", "input"} {
		items, ok := req[key].([]any)
		if !ok {
			continue
		}
		for _, item := range items {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(strVal(m, "role")), "developer") {
				m["role"] = "system"
			}
		}
	}
}

func stripCacheMarkers(v any) {
	switch x := v.(type) {
	case map[string]any:
		delete(x, "cache_control")
		for _, child := range x {
			stripCacheMarkers(child)
		}
	case []any:
		for _, child := range x {
			stripCacheMarkers(child)
		}
	}
}

func normalizeEffort(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "low", "medium", "high", "xhigh", "max":
		return strings.ToLower(strings.TrimSpace(raw))
	case "minimal":
		return "minimal"
	case "none", "off", "disabled", "disable":
		return "none"
	}
	return ""
}

func clamp(v, min, max float64) float64 {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func numberVal(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

func boolVal(m map[string]any, key string) (bool, bool) {
	v, ok := m[key]
	if !ok {
		return false, false
	}
	b, ok := v.(bool)
	return b, ok
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func strVal(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}
