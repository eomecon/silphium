// Package gemini adapts gateway requests to Google Gemini API rules.
//
// Gemini exposes an OpenAI-compatible endpoint under /v1beta/openai. It uses
// reasoning_effort with per-generation limits: Gemini 3 and 4 select a
// thinking_level (minimal/low/medium/high/xhigh, with model-specific support),
// while Gemini 2.5 maps levels onto a numeric thinking budget and can disable
// thinking. Cache markers are implicit, and explicit Google options live under
// the google.thinking_config extra body field.
package gemini

import (
	"net/url"
	"strings"
)

// IsEndpoint reports whether baseURL points at a Google Gemini endpoint.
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
	switch {
	case host == "generativelanguage.googleapis.com":
		return true
	case host == "aiplatform.googleapis.com", strings.HasSuffix(host, "-aiplatform.googleapis.com"):
		return true
	}
	return false
}

// NormalizePath rewrites gateway paths for Gemini's OpenAI-compatible base.
// A configured base may end in /v1beta/openai, /v1beta, or be the bare host;
// all of them route /v1/chat/completions and /v1/models under
// /v1beta/openai without doubling the version segment.
func NormalizePath(baseURL, path string) string {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return path
	}
	suffix, ok := openAIPath(path)
	if !ok {
		return path
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return path
	}
	host := strings.ToLower(u.Hostname())
	googleHost := host == "generativelanguage.googleapis.com" || strings.HasSuffix(host, ".generativelanguage.googleapis.com")
	basePath := strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(basePath, "/openai"):
		return suffix
	case googleHost && strings.HasSuffix(basePath, "/v1beta"):
		return "/openai" + suffix
	case googleHost && (basePath == "" || basePath == "/"):
		return "/v1beta/openai" + suffix
	default:
		return path
	}
}

func openAIPath(path string) (string, bool) {
	rest := strings.TrimPrefix(path, "/v1")
	switch rest {
	case "/chat/completions", "/responses", "/models", "/embeddings":
		return rest, true
	}
	return "", false
}

// AdaptRequest normalizes thinking, cache markers, roles, and service tier
// for Gemini according to the model generation.
func AdaptRequest(upstream, model string, req map[string]any) {
	if req == nil {
		return
	}
	stripCacheMarkers(req)
	downgradeDeveloperRoles(req)
	normalizeServiceTier(req)
	switch strings.ToLower(strings.TrimSpace(upstream)) {
	case "anthropic":
		adaptAnthropic(req, model)
	case "responses":
		adaptResponses(req, model)
	default:
		adaptOpenAI(req, model)
	}
}

type generation int

const (
	genUnknown generation = iota
	gen25
	gen3
	gen4
)

type profile struct {
	gen    generation
	levels []string
	lowest string
}

func profileOf(model string) profile {
	name := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	switch {
	case strings.Contains(name, "gemini-helium"):
		return profile{gen: gen4, levels: []string{"minimal", "low", "medium", "high", "xhigh"}, lowest: "minimal"}
	case strings.Contains(name, "gemini-4"):
		if strings.Contains(name, "neon") || strings.Contains(name, "hydrogen") {
			return profile{gen: gen4, levels: []string{"low", "medium", "high", "xhigh"}, lowest: "low"}
		}
		return profile{gen: gen4, levels: []string{"low", "medium", "high"}, lowest: "low"}
	case strings.HasPrefix(name, "gemini-3"):
		if strings.Contains(name, "gemini-3-pro") {
			return profile{gen: gen3, levels: []string{"low", "high"}, lowest: "low"}
		}
		return profile{gen: gen3, levels: []string{"minimal", "low", "medium", "high"}, lowest: "minimal"}
	case strings.Contains(name, "gemini-2.5"):
		return profile{gen: gen25}
	}
	return profile{}
}

type state struct {
	effort         string
	hasEffort      bool
	thinkingType   string
	thinkingBudget *int
	enable         *bool
	googleConfigs  []map[string]any
	googleLevel    string
	googleBudget   *int
	hasGoogle      bool
}

func readState(req map[string]any) state {
	var st state
	if raw := strings.TrimSpace(strVal(req, "reasoning_effort")); raw != "" {
		st.effort = raw
		st.hasEffort = true
	}
	if oc := mapVal(req, "output_config"); oc != nil && !st.hasEffort {
		if raw := strings.TrimSpace(strVal(oc, "effort")); raw != "" {
			st.effort = raw
			st.hasEffort = true
		}
	}
	if r := mapVal(req, "reasoning"); r != nil && !st.hasEffort {
		if raw := strings.TrimSpace(strVal(r, "effort")); raw != "" {
			st.effort = raw
			st.hasEffort = true
		}
	}
	if think := mapVal(req, "thinking"); think != nil {
		st.thinkingType = strings.ToLower(strings.TrimSpace(strVal(think, "type")))
		if n, ok := numberVal(think["budget_tokens"]); ok {
			b := int(n)
			st.thinkingBudget = &b
		} else if n, ok := numberVal(think["budget"]); ok {
			b := int(n)
			st.thinkingBudget = &b
		}
	}
	if b, ok := boolVal(req["enable_thinking"]); ok {
		st.enable = &b
	} else if kw := mapVal(req, "chat_template_kwargs"); kw != nil {
		if b, ok := boolVal(kw["enable_thinking"]); ok {
			st.enable = &b
		}
	}
	st.googleConfigs = findThinkingConfigs(req)
	for _, cfg := range st.googleConfigs {
		if lvl := strings.TrimSpace(strVal(cfg, "thinking_level")); lvl != "" {
			st.googleLevel = lvl
			st.hasGoogle = true
		}
		if n, ok := numberVal(cfg["thinking_budget"]); ok {
			b := int(n)
			st.googleBudget = &b
			st.hasGoogle = true
		}
	}
	return st
}

func findThinkingConfigs(req map[string]any) []map[string]any {
	var configs []map[string]any
	add := func(parent map[string]any) {
		if parent == nil {
			return
		}
		google := mapVal(parent, "google")
		if google == nil {
			return
		}
		if cfg := mapVal(google, "thinking_config"); cfg != nil {
			configs = append(configs, cfg)
		}
	}
	add(req)
	add(mapVal(req, "extra_body"))
	if cfg := mapVal(req, "thinking_config"); cfg != nil {
		configs = append(configs, cfg)
	}
	return configs
}

func canonicalEffort(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "none", "off", "disabled", "disable":
		return "none"
	case "minimal":
		return "minimal"
	case "low":
		return "low"
	case "medium":
		return "medium"
	case "high":
		return "high"
	case "xhigh", "max", "ultra":
		return "xhigh"
	}
	return ""
}

func normalizeEffort(p profile, raw string) string {
	effort := canonicalEffort(raw)
	if effort == "" {
		return ""
	}
	switch p.gen {
	case gen25:
		switch effort {
		case "none", "minimal", "low", "medium":
			return effort
		default:
			return "high"
		}
	case gen3, gen4:
		if effort == "none" {
			return p.lowest
		}
		return clampLevel(p.levels, effort)
	default:
		return effort
	}
}

func clampLevel(levels []string, want string) string {
	if len(levels) == 0 {
		return want
	}
	rank := map[string]int{"minimal": 0, "low": 1, "medium": 2, "high": 3, "xhigh": 4}
	target := rank[want]
	best := levels[0]
	bestRank := -1
	for _, lv := range levels {
		r := rank[lv]
		if r == target {
			return lv
		}
		if r < target && r > bestRank {
			bestRank = r
			best = lv
		}
	}
	return best
}

func effortFromBudget(n int) string {
	switch {
	case n <= 0:
		return "none"
	case n <= 2048:
		return "low"
	case n <= 8192:
		return "medium"
	default:
		return "high"
	}
}

func budgetForLevel(level string) int {
	switch canonicalEffort(level) {
	case "none":
		return 0
	case "minimal", "low":
		return 1024
	case "medium":
		return 8192
	default:
		return 24576
	}
}

func levelFromBudget(p profile, budget int) string {
	if budget <= 0 {
		return p.lowest
	}
	switch {
	case budget <= 2048:
		return clampLevel(p.levels, "minimal")
	case budget <= 8192:
		return clampLevel(p.levels, "medium")
	default:
		return clampLevel(p.levels, "high")
	}
}

func disabledEffort(p profile) string {
	switch p.gen {
	case gen25:
		return "none"
	case gen3, gen4:
		return p.lowest
	}
	return ""
}

func resolveEffort(st state, p profile) string {
	if st.hasEffort {
		if canonicalEffort(st.effort) == "" {
			return ""
		}
		return normalizeEffort(p, st.effort)
	}
	if st.googleLevel != "" {
		if canonicalEffort(st.googleLevel) == "" {
			return ""
		}
		return normalizeEffort(p, st.googleLevel)
	}
	if st.googleBudget != nil {
		return normalizeEffort(p, effortFromBudget(*st.googleBudget))
	}
	if st.thinkingBudget != nil {
		if *st.thinkingBudget <= 0 {
			return disabledEffort(p)
		}
		return normalizeEffort(p, effortFromBudget(*st.thinkingBudget))
	}
	switch st.thinkingType {
	case "enabled", "adaptive", "on":
		return ""
	case "disabled", "off":
		return disabledEffort(p)
	}
	if st.enable != nil && !*st.enable {
		return disabledEffort(p)
	}
	return ""
}

func applyGoogleConfig(st state, p profile) {
	for _, cfg := range st.googleConfigs {
		switch p.gen {
		case gen3, gen4:
			if lvl := strings.TrimSpace(strVal(cfg, "thinking_level")); lvl != "" {
				if eff := normalizeEffort(p, lvl); eff != "" {
					cfg["thinking_level"] = eff
				}
				delete(cfg, "thinking_budget")
				continue
			}
			if n, ok := numberVal(cfg["thinking_budget"]); ok {
				cfg["thinking_level"] = levelFromBudget(p, int(n))
				delete(cfg, "thinking_budget")
			}
		case gen25:
			if lvl := strings.TrimSpace(strVal(cfg, "thinking_level")); lvl != "" {
				if eff := normalizeEffort(p, lvl); eff != "" {
					cfg["thinking_budget"] = float64(budgetForLevel(eff))
				}
				delete(cfg, "thinking_level")
				continue
			}
			if n, ok := numberVal(cfg["thinking_budget"]); ok && n < 0 {
				cfg["thinking_budget"] = float64(0)
			}
		}
	}
}

func cleanGenericFields(req map[string]any, keepThinking, keepOutputConfig, keepReasoning bool) {
	if !keepThinking {
		delete(req, "thinking")
	}
	if !keepOutputConfig {
		delete(req, "output_config")
	}
	if !keepReasoning {
		delete(req, "reasoning")
	}
	delete(req, "reasoning_effort")
	delete(req, "enable_thinking")
	delete(req, "thinking_budget")
	delete(req, "preserve_thinking")
	if kw := mapVal(req, "chat_template_kwargs"); kw != nil {
		delete(kw, "enable_thinking")
		if len(kw) == 0 {
			delete(req, "chat_template_kwargs")
		}
	}
}

func adaptOpenAI(req map[string]any, model string) {
	p := profileOf(model)
	st := readState(req)
	cleanGenericFields(req, false, false, false)
	if st.hasGoogle {
		applyGoogleConfig(st, p)
		return
	}
	if eff := resolveEffort(st, p); eff != "" {
		req["reasoning_effort"] = eff
	}
}

func adaptResponses(req map[string]any, model string) {
	p := profileOf(model)
	st := readState(req)
	cleanGenericFields(req, false, false, true)
	if st.hasGoogle {
		applyGoogleConfig(st, p)
		if r := mapVal(req, "reasoning"); r != nil {
			delete(r, "effort")
			if len(r) == 0 {
				delete(req, "reasoning")
			}
		}
		return
	}
	eff := resolveEffort(st, p)
	r := mapVal(req, "reasoning")
	if eff != "" {
		if r == nil {
			r = map[string]any{}
			req["reasoning"] = r
		}
		r["effort"] = eff
		return
	}
	if r != nil {
		delete(r, "effort")
		if len(r) == 0 {
			delete(req, "reasoning")
		}
	}
}

func adaptAnthropic(req map[string]any, model string) {
	p := profileOf(model)
	st := readState(req)
	cleanGenericFields(req, true, true, false)
	eff := resolveEffort(st, p)
	if eff == "" {
		return
	}
	switch p.gen {
	case gen25:
		if eff == "none" {
			req["thinking"] = map[string]any{"type": "disabled"}
			removeOutputConfigEffort(req)
			return
		}
		req["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budgetForLevel(eff)}
		setOutputConfigEffort(req, eff)
	case gen3, gen4:
		req["thinking"] = map[string]any{"type": "enabled"}
		setOutputConfigEffort(req, eff)
	default:
		setOutputConfigEffort(req, eff)
	}
}

func setOutputConfigEffort(req map[string]any, effort string) {
	oc := mapVal(req, "output_config")
	if oc == nil {
		oc = map[string]any{}
		req["output_config"] = oc
	}
	oc["effort"] = effort
}

func removeOutputConfigEffort(req map[string]any) {
	oc := mapVal(req, "output_config")
	if oc == nil {
		return
	}
	delete(oc, "effort")
	if len(oc) == 0 {
		delete(req, "output_config")
	}
}

func normalizeServiceTier(req map[string]any) {
	raw, ok := req["service_tier"]
	if !ok {
		return
	}
	s, _ := raw.(string)
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "priority", "flex", "standard":
		req["service_tier"] = strings.ToLower(strings.TrimSpace(s))
	default:
		delete(req, "service_tier")
	}
}

func downgradeDeveloperRoles(req map[string]any) {
	for _, key := range []string{"messages", "input"} {
		list, ok := req[key].([]any)
		if !ok {
			continue
		}
		for _, item := range list {
			msg, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if role, _ := msg["role"].(string); strings.EqualFold(strings.TrimSpace(role), "developer") {
				msg["role"] = "system"
			}
		}
	}
}

func stripCacheMarkers(v any) {
	switch x := v.(type) {
	case map[string]any:
		delete(x, "cache_control")
		delete(x, "prompt_cache_breakpoint")
		for _, child := range x {
			stripCacheMarkers(child)
		}
	case []any:
		for _, child := range x {
			stripCacheMarkers(child)
		}
	}
}

func strVal(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func mapVal(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	v, _ := m[key].(map[string]any)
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

func boolVal(v any) (bool, bool) {
	b, ok := v.(bool)
	return b, ok
}
