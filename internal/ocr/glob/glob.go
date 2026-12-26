// Package glob implements path matching with brace expansion and doublestar
// wildcards using only the standard library.
package glob

import (
	"path"
	"strings"
)

// Match reports whether name matches pattern. Patterns support *, ?, character
// classes, ** across path segments, and {a,b} brace alternatives.
func Match(pattern, name string) (bool, error) {
	for _, expanded := range expandBraces(pattern) {
		if matchDoublestar(expanded, name) {
			return true, nil
		}
	}
	return false, nil
}

func matchDoublestar(pattern, name string) bool {
	patternParts := strings.Split(pattern, "/")
	nameParts := strings.Split(name, "/")
	return matchParts(patternParts, nameParts)
}

func matchParts(pattern, name []string) bool {
	if len(pattern) == 0 {
		return len(name) == 0
	}
	if pattern[0] == "**" {
		if len(pattern) == 1 {
			return true
		}
		for i := 0; i <= len(name); i++ {
			if matchParts(pattern[1:], name[i:]) {
				return true
			}
		}
		return false
	}
	if len(name) == 0 {
		return false
	}
	ok, err := path.Match(pattern[0], name[0])
	if err != nil || !ok {
		return false
	}
	return matchParts(pattern[1:], name[1:])
}

func expandBraces(pattern string) []string {
	open := -1
	depth := 0
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			i++
		case '{':
			if depth == 0 {
				open = i
			}
			depth++
		case '}':
			if depth > 0 {
				depth--
				if depth == 0 {
					prefix := pattern[:open]
					inner := pattern[open+1 : i]
					suffix := pattern[i+1:]
					alternatives := splitAlternatives(inner)
					var out []string
					for _, alt := range alternatives {
						out = append(out, expandBraces(prefix+alt+suffix)...)
					}
					return out
				}
			}
		}
	}
	return []string{pattern}
}

func splitAlternatives(body string) []string {
	var parts []string
	start := 0
	depth := 0
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '\\':
			i++
		case '{':
			depth++
		case '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, body[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, body[start:])
	return parts
}
