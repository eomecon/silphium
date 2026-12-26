package vendor

import "strings"

const (
	Auto       = "auto"
	Bailian    = "bailian"
	DeepSeek   = "deepseek"
	Volcengine = "volcengine"
	MiniMax    = "minimax"
	Moonshot   = "moonshot"
	Gemini     = "gemini"
	Zhipu      = "zhipu"
	OpenAI     = "openai"
	Anthropic  = "anthropic"
	Generic    = "generic"
)

var known = map[string]struct{}{
	Auto:       {},
	Bailian:    {},
	DeepSeek:   {},
	Volcengine: {},
	MiniMax:    {},
	Moonshot:   {},
	Gemini:     {},
	Zhipu:      {},
	OpenAI:     {},
	Anthropic:  {},
	Generic:    {},
}

func Normalize(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return Auto
	}
	return v
}

func Valid(raw string) bool {
	_, ok := known[Normalize(raw)]
	return ok
}
