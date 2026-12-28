package action

import "regexp"
import "strings"

// DefaultActionPattern matches the fenced block upstream uses for the
// text-based protocol: a ```mswea_bash_command block holding one command.
const DefaultActionPattern = "(?s)```mswea_bash_command\\s*\\n(.*?)\\n```"

// TextProtocol parses actions out of plain assistant text instead of tool calls.
// Used by models without native function calling.
type TextProtocol struct {
	Pattern *regexp.Regexp
}

// NewTextProtocol compiles the action pattern. An empty pattern uses the default.
func NewTextProtocol(pattern string) (*TextProtocol, error) {
	if pattern == "" {
		pattern = DefaultActionPattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	return &TextProtocol{Pattern: re}, nil
}

// Parse returns exactly one action, or an error message to feed back.
// Upstream rejects zero or many: an ambiguous reply must not be guessed at.
func (p *TextProtocol) Parse(content string) ([]map[string]any, string, int) {
	matches := p.Pattern.FindAllStringSubmatch(content, -1)
	actions := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) > 1 {
			actions = append(actions, strings.TrimSpace(m[1]))
		}
	}
	if len(actions) != 1 {
		return nil, "Expected exactly 1 action, found " + itoa(len(actions)) + ".", len(actions)
	}
	return []map[string]any{{"command": actions[0]}}, "", 1
}

// itoa avoids pulling strconv in for one call site.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}
