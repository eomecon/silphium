package compress

import (
	"encoding/json"
	"regexp"
	"strings"
)

// ContentType represents the type of content.
type ContentType int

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
	// Common code patterns
	codePatterns := []string{
		`func\s+\w+\s*\(`,           // Go function
		`def\s+\w+\s*\(`,           // Python function
		`class\s+\w+`,              // Class definition
		`import\s+`,                // Import statement
		`package\s+`,               // Package declaration
		`const\s+`,                 // Constant declaration
		`var\s+`,                   // Variable declaration
		`if\s+\(.+\)\s*\{`,        // If statement with braces
		`for\s+\(.+;.+;.+\)\s*\{`, // For loop with braces
		`return\s+`,                // Return statement
		`=>\s*`,                    // Arrow function
		`::\w+`,                    // Scope resolution
	}

	for _, pattern := range codePatterns {
		if matched, _ := regexp.MatchString(pattern, content); matched {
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
	// Common log patterns
	logPatterns := []string{
		`\d{4}-\d{2}-\d{2}`,                    // Date
		`\d{2}:\d{2}:\d{2}`,                    // Time
		`\[(INFO|WARN|ERROR|DEBUG|TRACE)\]`,     // Log level
		`level=(info|warn|error|debug)`,        // Log level alternative
		`^\d{4}/\d{2}/\d{2}`,                   // Date alternative
		`^\[?\d{2}:\d{2}:\d{2}`,                // Time alternative
	}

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
		for _, pattern := range logPatterns {
			if matched, _ := regexp.MatchString(pattern, line); matched {
				matchCount++
				break
			}
		}
	}

	// If more than 50% of lines match log patterns, it's a log
	return float64(matchCount)/float64(len(checkLines)) > 0.5
}
