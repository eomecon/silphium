package compress

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Compressor handles tool output compression.
type Compressor struct {
	minChars       int
	keepRecent     int
	stableBoundary bool
}

// NewCompressor creates a new compressor. Negative thresholds are clamped to
// zero so a bad config cannot produce negative slice bounds.
func NewCompressor(minChars, keepRecent int) *Compressor {
	if minChars < 0 {
		minChars = 0
	}
	if keepRecent < 0 {
		keepRecent = 0
	}
	return &Compressor{
		minChars:   minChars,
		keepRecent: keepRecent,
	}
}

// Stable returns a copy that advances the compression boundary in fixed
// buckets instead of sliding on every new tool call. The recent window then
// holds between keepRecent and 2*keepRecent results, and previously compressed
// history stays byte-identical across turns so provider prefix caches survive.
func (c *Compressor) Stable() *Compressor {
	cp := *c
	cp.stableBoundary = true
	return &cp
}

// compressesTool reports whether the tool result at 1-based ordinal toolIndex
// is old enough to compress. The newest keepRecent results are always kept.
func (c *Compressor) compressesTool(toolIndex, toolCount int) bool {
	if toolIndex <= 0 || toolIndex > toolCount {
		return false
	}
	stale := toolCount - c.keepRecent
	if stale <= 0 {
		return false
	}
	if !c.stableBoundary || c.keepRecent <= 0 {
		return toolIndex <= stale
	}
	bucket := c.keepRecent
	if bucket < 4 {
		bucket = 4
	}
	return toolIndex <= (stale/bucket)*bucket
}

// CompressRequest compresses tool outputs in a chat request.
func (c *Compressor) CompressRequest(req map[string]interface{}) (map[string]interface{}, bool) {
	messages, ok := req["messages"].([]interface{})
	if !ok {
		return req, false
	}

	// Count tool messages from the end to determine which to keep
	toolCount := 0
	for i := len(messages) - 1; i >= 0; i-- {
		msg, ok := messages[i].(map[string]interface{})
		if !ok {
			continue
		}
		role, _ := msg["role"].(string)
		if role == "tool" {
			toolCount++
		}
	}

	compressed := false
	toolIndex := 0
	for i := 0; i < len(messages); i++ {
		msg, ok := messages[i].(map[string]interface{})
		if !ok {
			continue
		}
		role, _ := msg["role"].(string)
		if role != "tool" {
			continue
		}

		toolIndex++
		if !c.compressesTool(toolIndex, toolCount) {
			continue
		}

		if containsCacheControl(msg) {
			continue
		}
		content, ok := msg["content"].(string)
		if !ok {
			continue
		}

		// Skip small messages
		if len(content) < c.minChars {
			continue
		}

		// Compress the content
		compressedContent := c.CompressContent(content)
		if compressedContent != content {
			msg["content"] = compressedContent
			compressed = true
		}
	}

	return req, compressed
}

// CompressAnthropicRequest compresses tool results in an Anthropic Messages
// request. Tool results live inside user messages as content blocks:
//
//	{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "...", "content": "..."}]}
//
// Block content is either a string or an array of {"type": "text", "text": "..."}.
// The newest keepRecent tool results are left untouched.
func (c *Compressor) CompressAnthropicRequest(req map[string]interface{}) (map[string]interface{}, bool) {
	messages, ok := req["messages"].([]interface{})
	if !ok {
		return req, false
	}

	// Count tool_result blocks from the end so the newest N stay intact.
	toolCount := 0
	for i := len(messages) - 1; i >= 0; i-- {
		msg, ok := messages[i].(map[string]interface{})
		if !ok {
			continue
		}
		blocks, ok := msg["content"].([]interface{})
		if !ok {
			continue
		}
		for _, b := range blocks {
			if block, ok := b.(map[string]interface{}); ok && block["type"] == "tool_result" {
				toolCount++
			}
		}
	}

	compressed := false
	toolIndex := 0
	for i := 0; i < len(messages); i++ {
		msg, ok := messages[i].(map[string]interface{})
		if !ok {
			continue
		}
		blocks, ok := msg["content"].([]interface{})
		if !ok {
			continue
		}
		for _, b := range blocks {
			block, ok := b.(map[string]interface{})
			if !ok || block["type"] != "tool_result" {
				continue
			}
			toolIndex++
			if !c.compressesTool(toolIndex, toolCount) {
				continue
			}
			if containsCacheControl(block) {
				continue
			}
			switch content := block["content"].(type) {
			case string:
				if len(content) < c.minChars {
					continue
				}
				if cc := c.CompressContent(content); cc != content {
					block["content"] = cc
					compressed = true
				}
			case []interface{}:
				// Array of text blocks: compress each text block in place.
				for _, item := range content {
					part, ok := item.(map[string]interface{})
					if !ok {
						continue
					}
					text, ok := part["text"].(string)
					if !ok || len(text) < c.minChars {
						continue
					}
					if cc := c.CompressContent(text); cc != text {
						part["text"] = cc
						compressed = true
					}
				}
			}
		}
	}

	return req, compressed
}

// CompressResponsesRequest compresses tool outputs in an OpenAI Responses API
// request (used by Codex). Tool results are items of type
// "function_call_output" carrying the output in their "output" field:
//
//	{"type": "function_call_output", "call_id": "...", "output": "..."}
//
// The newest keepRecent results are left untouched.
func (c *Compressor) CompressResponsesRequest(req map[string]interface{}) (map[string]interface{}, bool) {
	items, ok := req["input"].([]interface{})
	if !ok {
		return req, false
	}

	// Count function_call_output items from the end so the newest N stay intact.
	toolCount := 0
	for i := len(items) - 1; i >= 0; i-- {
		item, ok := items[i].(map[string]interface{})
		if !ok {
			continue
		}
		if item["type"] == "function_call_output" {
			toolCount++
		}
	}

	compressed := false
	toolIndex := 0
	for i := 0; i < len(items); i++ {
		item, ok := items[i].(map[string]interface{})
		if !ok || item["type"] != "function_call_output" {
			continue
		}
		toolIndex++
		if !c.compressesTool(toolIndex, toolCount) {
			continue
		}
		if containsCacheControl(item) {
			continue
		}
		output, ok := item["output"].(string)
		if !ok || len(output) < c.minChars {
			continue
		}
		if cc := c.CompressContent(output); cc != output {
			item["output"] = cc
			compressed = true
		}
	}

	return req, compressed
}

// CompressContent compresses a single content string.
func (c *Compressor) CompressContent(content string) string {
	// Detect content type
	contentType := DetectContentType(content)

	// Extract query terms from content (simple heuristic)
	terms := extractQueryTerms(content)

	// Compress based on type
	var compressed string
	switch contentType {
	case TypeJSON:
		compressed = CompressJSON(content, terms)
	case TypeCode:
		compressed = CompressCode(content, terms)
	case TypeLog:
		compressed = CompressLog(content, terms)
	case TypeProse:
		compressed = CompressProse(content, terms)
	default:
		compressed = CompressLog(content, terms)
	}

	// If type-specific compression didn't help but content is still large, apply fallback
	if compressed == content && len(content) > c.minChars {
		// Fallback: keep a head and tail, cut only on UTF-8 rune boundaries so
		// multi-byte text (e.g. Chinese) is not corrupted, and apply it only
		// when it actually makes the content shorter.
		keepChars := c.minChars / 2
		if keepChars < 1 {
			keepChars = 1
		}
		head := headBytes(content, keepChars)
		tail := tailBytes(content, keepChars)
		candidate := head + fmt.Sprintf("\n[... %d characters omitted ...]\n", len(content)-len(head)-len(tail)) + tail
		if len(candidate) < len(content) {
			compressed = candidate
		}
	}

	// Add compression marker
	if compressed != content {
		return "[compressed] " + compressed
	}
	return content
}

// headBytes returns at most n leading bytes of s, backed up to the start of a
// UTF-8 rune. A cut in the middle of a multi-byte character would corrupt it.
func headBytes(s string, n int) string {
	if n >= len(s) {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// tailBytes returns at most n trailing bytes of s, advanced to the start of a
// UTF-8 rune.
func tailBytes(s string, n int) string {
	if n >= len(s) {
		return s
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:]
}

// extractQueryTerms extracts important terms from content.
func extractQueryTerms(content string) []string {
	// Simple heuristic: extract words that appear in error patterns
	terms := []string{}

	// Look for error keywords
	lower := strings.ToLower(content)
	keywords := []string{"error", "fail", "exception", "panic", "warning"}
	for _, kw := range keywords {
		if strings.Contains(lower, kw) {
			terms = append(terms, kw)
		}
	}

	return terms
}

// CompressJSON compresses JSON content.
func CompressJSON(content string, terms []string) string {
	var data interface{}
	if err := json.Unmarshal([]byte(content), &data); err != nil {
		return content
	}

	compressed := compressJSONValue(data, terms, 0)
	result, err := json.Marshal(compressed)
	if err != nil {
		return content
	}

	compressedStr := string(result)
	// Only return compressed version if it's actually shorter
	if len(compressedStr) < len(content) {
		return compressedStr
	}
	return content
}

// compressJSONValue recursively compresses JSON values.
func compressJSONValue(data interface{}, terms []string, depth int) interface{} {
	switch v := data.(type) {
	case map[string]interface{}:
		result := make(map[string]interface{})
		for key, val := range v {
			result[key] = compressJSONValue(val, terms, depth+1)
		}
		return result
	case []interface{}:
		if len(v) > 10 {
			// Keep first 5 and last 2
			result := make([]interface{}, 0, 8)
			for i := 0; i < 5; i++ {
				result = append(result, compressJSONValue(v[i], terms, depth+1))
			}
			result = append(result, fmt.Sprintf("[... %d items omitted ...]", len(v)-7))
			for i := len(v) - 2; i < len(v); i++ {
				result = append(result, compressJSONValue(v[i], terms, depth+1))
			}
			return result
		}
		result := make([]interface{}, len(v))
		for i, val := range v {
			result[i] = compressJSONValue(val, terms, depth+1)
		}
		return result
	case string:
		if len(v) > 1000 {
			return headBytes(v, 500) + "... [truncated] ..." + tailBytes(v, 500)
		}
		return v
	default:
		return data
	}
}

// CompressCode compresses code content.
func CompressCode(content string, terms []string) string {
	lines := strings.Split(content, "\n")
	if len(lines) < 50 {
		return content
	}

	// Keep first 20 and last 10 lines
	result := make([]string, 0, 35)
	result = append(result, lines[:20]...)
	result = append(result, fmt.Sprintf("[... %d lines omitted ...]", len(lines)-30))
	result = append(result, lines[len(lines)-10:]...)

	return strings.Join(result, "\n")
}

// CompressLog compresses log content.
func CompressLog(content string, terms []string) string {
	lines := strings.Split(content, "\n")
	if len(lines) < 50 {
		return content
	}

	// Keep first 15 and last 15 lines
	result := make([]string, 0, 35)
	result = append(result, lines[:15]...)
	result = append(result, fmt.Sprintf("[... %d lines omitted ...]", len(lines)-30))
	result = append(result, lines[len(lines)-15:]...)

	return strings.Join(result, "\n")
}

// CompressProse compresses prose content.
func CompressProse(content string, terms []string) string {
	// Simple sentence-based compression
	sentences := strings.Split(content, ". ")
	if len(sentences) < 20 {
		return content
	}

	// Keep first 10 and last 5 sentences
	result := make([]string, 0, 16)
	result = append(result, sentences[:10]...)
	result = append(result, fmt.Sprintf("[... %d sentences omitted ...]", len(sentences)-15))
	result = append(result, sentences[len(sentences)-5:]...)

	return strings.Join(result, ". ")
}

// containsCacheControl reports whether v carries a cache_control marker. The
// compressor must leave marked content byte-identical: rewriting it would
// invalidate the provider's prefix cache from that point onward.
func containsCacheControl(v interface{}) bool {
	switch x := v.(type) {
	case map[string]interface{}:
		if _, ok := x["cache_control"]; ok {
			return true
		}
		for _, child := range x {
			if containsCacheControl(child) {
				return true
			}
		}
	case []interface{}:
		for _, child := range x {
			if containsCacheControl(child) {
				return true
			}
		}
	}
	return false
}
