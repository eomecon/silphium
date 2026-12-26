package router

import (
	"encoding/json"
	"strings"
)

// Intent is the coarse request class used to pick a model.
type Intent string

const (
	IntentChat      Intent = "chat"
	IntentCode      Intent = "code"
	IntentReasoning Intent = "reasoning"
	IntentLong      Intent = "long"
)

// LongBodyThreshold matches the design in docs/self-router-plan.md: large
// requests are routed to long-context models regardless of wording.
const LongBodyThreshold = 200 * 1024

// Classification is the explainable outcome of rule-based intent detection.
type Classification struct {
	Intent          Intent `json:"intent"`
	Reason          string `json:"reason"`
	BodyBytes       int    `json:"body_bytes"`
	EstimatedTokens int    `json:"estimated_tokens"`
	HasTools        bool   `json:"has_tools"`
}

var codeKeywords = []string{
	"code", "coding", "program", "function", "implement", "refactor", "debug",
	"compile", "bug", "error", "exception", "stack trace", "unit test", "regex",
	"sql", "git", "docker", "kubernetes", "api", "script", "algorithm", "typescript",
	"golang", "python", "javascript", "rust", "java", "css", "html", "json", "yaml",
	"shell", "bash", "fix", "endpoint", "frontend", "backend", "deploy", "commit",
	"代码", "编程", "函数", "实现", "重构", "调试", "编译", "报错", "修复",
	"单元测试", "脚本", "算法", "接口", "数据库", "配置", "部署", "排查",
}

var reasoningKeywords = []string{
	"why", "prove", "proof", "analyze", "analysis", "reason", "rationale",
	"compare", "comparison", "tradeoff", "trade-off", "evaluate", "architecture",
	"design", "plan", "strategy", "explain", "derive", "derivation", "infer",
	"deduce", "research", "pros", "cons", "risk", "decision", "assumption",
	"推导", "证明", "分析", "推理", "为什么", "原因", "架构", "设计", "方案",
	"权衡", "规划", "解释", "比较", "评估", "策略", "研究", "假设", "决策", "利弊",
}

// Classify detects the intent of a parsed chat/responses request. Order is
// intentional: explicit tool use means coding, oversized payloads mean long
// context, then the last user message drives keyword matching.
func Classify(body []byte, req map[string]any) Classification {
	c := Classification{
		Intent:    IntentChat,
		Reason:    "default_chat",
		BodyBytes: len(body),
		HasTools:  hasTools(req),
	}
	c.EstimatedTokens = (len(body)+3)/4 + requestedMaxTokens(req)
	if c.EstimatedTokens < 1 {
		c.EstimatedTokens = 1
	}

	if c.HasTools {
		c.Intent = IntentCode
		c.Reason = "tools_present"
		return c
	}
	if len(body) >= LongBodyThreshold {
		c.Intent = IntentLong
		c.Reason = "large_request"
		return c
	}

	text := lastUserText(req)
	if strings.Contains(text, "```") {
		c.Intent = IntentCode
		c.Reason = "code_fence"
		return c
	}
	codeHits, codeFirst := keywordHits(text, codeKeywords)
	reasonHits, reasonFirst := keywordHits(text, reasoningKeywords)
	switch {
	case codeHits > reasonHits:
		c.Intent = IntentCode
		c.Reason = "code_keyword:" + codeFirst
		return c
	case reasonHits > codeHits:
		c.Intent = IntentReasoning
		c.Reason = "reasoning_keyword:" + reasonFirst
		return c
	case codeHits > 0:
		// Equal signals still prefer code: concrete engineering intent is more
		// actionable, and reasoning-heavy wording often accompanies code work.
		c.Intent = IntentCode
		c.Reason = "code_keyword:" + codeFirst
		return c
	}
	return c
}

func hasTools(req map[string]any) bool {
	for _, key := range []string{"tools", "functions"} {
		switch v := req[key].(type) {
		case []any:
			if len(v) > 0 {
				return true
			}
		case map[string]any:
			if len(v) > 0 {
				return true
			}
		}
	}
	return false
}

func requestedMaxTokens(req map[string]any) int {
	for _, key := range []string{"max_completion_tokens", "max_output_tokens", "max_tokens"} {
		switch v := req[key].(type) {
		case float64:
			if v > 0 {
				return int(v)
			}
		case int:
			if v > 0 {
				return v
			}
		case json.Number:
			if n, err := v.Int64(); err == nil && n > 0 {
				return int(n)
			}
		}
	}
	return 0
}

func lastUserText(req map[string]any) string {
	if messages, ok := req["messages"].([]any); ok {
		for i := len(messages) - 1; i >= 0; i-- {
			msg, ok := messages[i].(map[string]any)
			if !ok || !strings.EqualFold(asString(msg["role"]), "user") {
				continue
			}
			if text := contentText(msg["content"]); text != "" {
				return text
			}
		}
	}
	switch input := req["input"].(type) {
	case string:
		return input
	case []any:
		for i := len(input) - 1; i >= 0; i-- {
			item, ok := input[i].(map[string]any)
			if !ok || !strings.EqualFold(asString(item["role"]), "user") {
				continue
			}
			if text := contentText(item["content"]); text != "" {
				return text
			}
			if text := contentText(item["text"]); text != "" {
				return text
			}
		}
	case map[string]any:
		if text := contentText(input); text != "" {
			return text
		}
	}
	if prompt := asString(req["prompt"]); prompt != "" {
		return prompt
	}
	return ""
}

func contentText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		parts := make([]string, 0, len(v))
		for _, raw := range v {
			switch part := raw.(type) {
			case string:
				parts = append(parts, part)
			case map[string]any:
				if text := asString(part["text"]); text != "" {
					parts = append(parts, text)
				}
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		return asString(v["text"])
	default:
		return ""
	}
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func firstKeyword(text string, keywords []string) string {
	_, first := keywordHits(text, keywords)
	return first
}

func keywordHits(text string, keywords []string) (int, string) {
	lower := strings.ToLower(text)
	if lower == "" {
		return 0, ""
	}
	hits := 0
	first := ""
	for _, kw := range keywords {
		matched := false
		if isASCIIWord(kw) {
			matched = containsASCIIWord(lower, kw)
		} else {
			matched = strings.Contains(lower, kw)
		}
		if matched {
			hits++
			if first == "" {
				first = kw
			}
		}
	}
	return hits, first
}

func isASCIIWord(s string) bool {
	for _, r := range s {
		if r > 127 {
			return false
		}
	}
	return true
}

func containsASCIIWord(text, word string) bool {
	start := 0
	for {
		idx := strings.Index(text[start:], word)
		if idx < 0 {
			return false
		}
		idx += start
		beforeOK := idx == 0 || !isWordByte(text[idx-1])
		after := idx + len(word)
		afterOK := after == len(text) || !isWordByte(text[after])
		if beforeOK && afterOK {
			return true
		}
		start = idx + 1
	}
}

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}
