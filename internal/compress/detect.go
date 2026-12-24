package compress

import (
	"encoding/json"
	"regexp"
	"strings"
)

// ContentType represents the type of content.
type ContentType int

// Pre-compiled regular expressions for performance
var (
	// Code patterns
	codeRegexes = []*regexp.Regexp{
		regexp.MustCompile(`func\s+\w+\s*\(`),           // Go function
		regexp.MustCompile(`def\s+\w+\s*\(`),            // Python function
		regexp.MustCompile(`class\s+\w+`),               // Class definition
		regexp.MustCompile(`import\s+`),                 // Import statement
		regexp.MustCompile(`package\s+`),                // Package declaration
		regexp.MustCompile(`const\s+`),                  // Constant declaration
		regexp.MustCompile(`var\s+`),                    // Variable declaration
		regexp.MustCompile(`if\s+\(.+\)\s*\{`),         // If statement with braces
		regexp.MustCompile(`for\s+\(.+;.+;.+\)\s*\{`),  // For loop with braces
		regexp.MustCompile(`return\s+`),                 // Return statement
		regexp.MustCompile(`=>\s*`),                     // Arrow function
		regexp.MustCompile(`::\w+`),                     // Scope resolution
	}

	// Log patterns
	logRegexes = []*regexp.Regexp{
		regexp.MustCompile(`\d{4}-\d{2}-\d{2}`),                // Date
		regexp.MustCompile(`\d{2}:\d{2}:\d{2}`),                // Time
		regexp.MustCompile(`\[(INFO|WARN|ERROR|DEBUG|TRACE)\]`), // Log level
		regexp.MustCompile(`level=(info|warn|error|debug)`),     // Log level alternative
		regexp.MustCompile(`^\d{4}/\d{2}/\d{2}`),                // Date alternative
		regexp.MustCompile(`^\[?\d{2}:\d{2}:\d{2}`),             // Time alternative
	}
)

const (
	TypeUnknown ContentType = iota
	TypeJSON
	TypeCode
	TypeLog
	TypeProse
)

// DetectContentType detects the type of content.
func DetectContentType(content string) ContentType {
	content = strings.TrimSpace(content)

	// Check for JSON
	if isJSON(content) {
		return TypeJSON
	}

	// Check for code patterns
	if isCode(content) {
		return TypeCode
	}

	// Check for log patterns
	if isLog(content) {
		return TypeLog
	}

	// Default to prose
	return TypeProse
}

// isJSON checks if content is valid JSON.
func isJSON(content string) bool {
	var js interface{}
	return json.Unmarshal([]byte(content), &js) == nil
}

// isCode checks if content looks like code.
func isCode(content string) bool {
	// Check against pre-compiled code patterns
	for _, re := range codeRegexes {
		if re.MatchString(content) {
			return true
		}
	}

	// Check for high density of braces/semicolons
	braceCount := strings.Count(content, "{") + strings.Count(content, "}")
	semicolonCount := strings.Count(content, ";")
	lineCount := strings.Count(content, "\n") + 1

	if lineCount > 0 {
		braceDensity := float64(braceCount) / float64(lineCount)
		semicolonDensity := float64(semicolonCount) / float64(lineCount)

		if braceDensity > 0.5 || semicolonDensity > 0.3 {
			return true
		}
	}

	return false
}

// isLog checks if content looks like log output.
func isLog(content string) bool {
	lines := strings.Split(content, "\n")
	if len(lines) < 3 {
		return false
	}

	// Check first 10 lines for log patterns
	checkLines := lines
	if len(checkLines) > 10 {
		checkLines = checkLines[:10]
	}

	matchCount := 0
	for _, line := range checkLines {
		for _, re := range logRegexes {
			if re.MatchString(line) {
				matchCount++
				break
			}
		}
	}

	// If more than 50% of lines match log patterns, it's a log
	return float64(matchCount)/float64(len(checkLines)) > 0.5
}
