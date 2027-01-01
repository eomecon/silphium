package repomap

import (
	"fmt"
	"strings"
	"unicode"
)

// tagger extracts definitions and references from one source file.
type tagger interface {
	// tags extracts definitions and references; src is the file content.
	tags(rel string, src []byte) (fileTags, error)
	// outline returns the nested outline flattened in document order.
	outline(rel string, src []byte) ([]OutlineSym, error)
}

// taggerFor returns the tagger singleton for a supported language.
func taggerFor(lang string) tagger {
	if lang == "go" {
		return goTagger{}
	}
	return treeTaggerFor(lang)
}

// normalizeKind maps a gotreesitter tag kind (e.g. "definition.function") or
// an outliner kind to the normalized public kind.
func normalizeKind(raw string) string {
	k := strings.TrimSpace(raw)
	k = strings.TrimPrefix(k, "definition.")
	k = strings.TrimPrefix(k, "reference.")
	switch k {
	case "function":
		return "function"
	case "method", "constructor":
		return "method"
	case "class":
		return "class"
	case "interface":
		return "interface"
	case "struct":
		return "struct"
	case "type", "alias", "record", "trait", "protocol":
		return "type"
	case "enum":
		return "enum"
	case "module", "namespace", "package":
		return "module"
	case "constant":
		return "const"
	case "variable":
		return "var"
	case "":
		return ""
	default:
		return truncateRunes(k, 20)
	}
}

// truncateRunes cuts s to at most max runes; when cut, the last rune is "…".
func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	return string(r[:max-1]) + "…"
}

// singleLine collapses runs of whitespace (including newlines) to one space
// and trims the ends.
func singleLine(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if b.Len() > 0 {
				space = true
			}
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// cleanSignature single-lines and truncates a signature.
func cleanSignature(s string) string {
	return truncateRunes(singleLine(s), MaxSignatureRunes)
}

// signatureAtLine builds a brace-language / Python signature starting at the
// first non-space character of the line with zero-based index row. It scans
// at most three lines and stops before the first depth-0 "{" (brace languages)
// or at the first depth-0 ":" (Python), so the function body is never
// included.
func signatureAtLine(src []byte, row int, python bool) string {
	start := lineStartOffset(src, row)
	if start < 0 {
		return ""
	}
	i := start
	for i < len(src) && (src[i] == ' ' || src[i] == '\t') {
		i++
	}
	const maxLines = 3
	linesSeen := 0
	depth := 0
	var inStr byte
	escaped := false
	var b strings.Builder
	for i < len(src) {
		c := src[i]
		if c == '\n' {
			linesSeen++
			if linesSeen >= maxLines {
				break
			}
			b.WriteByte(' ')
			i++
			continue
		}
		if inStr != 0 {
			b.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == inStr {
				inStr = 0
			}
			i++
			continue
		}
		if c == '"' || c == '\'' || c == '`' {
			inStr = c
			b.WriteByte(c)
			i++
			continue
		}
		switch c {
		case '(', '[', '<':
			if c != '<' || !python {
				depth++
			}
		case ')', ']', '>':
			if c != '>' || !python {
				if depth > 0 {
					depth--
				}
			}
		case '{':
			if depth == 0 && !python {
				return cleanSignature(b.String())
			}
		case ':':
			if depth == 0 && python {
				// Python: stop at the end-of-signature colon (include it).
				if i+1 < len(src) && src[i+1] == '=' {
					// ":=" walrus inside default; keep scanning.
					break
				}
				b.WriteByte(c)
				return cleanSignature(b.String())
			}
		}
		b.WriteByte(c)
		i++
	}
	return cleanSignature(b.String())
}

// lineStartOffset returns the byte offset of the first byte of zero-based
// line row, or -1 if the source has fewer lines.
func lineStartOffset(src []byte, row int) int {
	if row <= 0 {
		return 0
	}
	line := 0
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			line++
			if line == row {
				if i+1 >= len(src) {
					return -1
				}
				return i + 1
			}
		}
	}
	return -1
}

// recoverTags guards tagger.tags against panics from parser libraries.
func recoverTags(fn func() (fileTags, error)) (ft fileTags, err error) {
	defer func() {
		if r := recover(); r != nil {
			ft = fileTags{}
			err = fmt.Errorf("解析 panic: %v", r)
		}
	}()
	return fn()
}

// recoverOutline guards tagger.outline against panics from parser libraries.
func recoverOutline(fn func() ([]OutlineSym, error)) (syms []OutlineSym, err error) {
	defer func() {
		if r := recover(); r != nil {
			syms = nil
			err = fmt.Errorf("解析 panic: %v", r)
		}
	}()
	return fn()
}
