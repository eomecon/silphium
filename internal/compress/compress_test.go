package compress

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDetectContentType(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		expected ContentType
	}{
		{
			name:     "JSON object",
			content:  `{"key": "value", "number": 123}`,
			expected: TypeJSON,
		},
		{
			name:     "JSON array",
			content:  `[1, 2, 3, {"key": "value"}]`,
			expected: TypeJSON,
		},
		{
			name: "Go code",
			content: `package main

import "fmt"

func main() {
	fmt.Println("Hello")
}`,
			expected: TypeCode,
		},
		{
			name: "Python code",
			content: `def hello():
    print("Hello")

if __name__ == "__main__":
    hello()`,
			expected: TypeCode,
		},
		{
			name: "Log output",
			content: `2024-01-15 10:30:45 INFO Starting server
2024-01-15 10:30:46 DEBUG Loading config
2024-01-15 10:30:47 ERROR Failed to connect`,
			expected: TypeLog,
		},
		{
			name: "Prose text",
			content: `This is a regular text document. It contains multiple sentences.
Each sentence provides information. The content is meant to be read by humans.
There are no special patterns or structures here.`,
			expected: TypeProse,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := DetectContentType(tt.content)
			if result != tt.expected {
				t.Errorf("DetectContentType() = %v, want %v", result, tt.expected)
			}
		})
	}
}

func TestCompressJSON(t *testing.T) {
	// Test small JSON (should not compress)
	smallJSON := `{"key": "value"}`
	result := CompressJSON(smallJSON, nil)
	// Small JSON might be reformatted but should be valid
	if result == "" {
		t.Error("Small JSON should not be empty")
	}

	// Test large JSON array
	largeArray := "["
	for i := 0; i < 20; i++ {
		if i > 0 {
			largeArray += ","
		}
		largeArray += fmt.Sprintf(`{"id": %d}`, i)
	}
	largeArray += "]"

	result = CompressJSON(largeArray, nil)
	// Should be compressed (shorter than original)
	if len(result) >= len(largeArray) {
		t.Error("Large JSON array should be compressed")
	}

	// Test JSON with long strings
	longString := `{"data": "` + strings.Repeat("x", 2000) + `"}`
	result = CompressJSON(longString, nil)
	if len(result) >= len(longString) {
		t.Error("JSON with long strings should be compressed")
	}
}

func TestCompressCode(t *testing.T) {
	// Test small code (should not compress)
	smallCode := `func main() {
	fmt.Println("Hello")
}`
	result := CompressCode(smallCode, nil)
	if result != smallCode {
		t.Errorf("Small code should not be compressed")
	}

	// Test large code
	var largeCode strings.Builder
	largeCode.WriteString("package main\n\n")
	for i := 0; i < 100; i++ {
		largeCode.WriteString("func function" + string(rune('0'+i%10)) + "() {\n")
		largeCode.WriteString("    // Some code here\n")
		largeCode.WriteString("}\n\n")
	}

	result = CompressCode(largeCode.String(), nil)
	if !strings.Contains(result, "...") {
		t.Error("Large code should be compressed with ellipsis")
	}
}

func TestCompressLog(t *testing.T) {
	// Test small log (should not compress)
	smallLog := `2024-01-15 10:30:45 INFO Starting
2024-01-15 10:30:46 INFO Running`
	result := CompressLog(smallLog, nil)
	if result != smallLog {
		t.Errorf("Small log should not be compressed")
	}

	// Test large log
	var largeLog strings.Builder
	for i := 0; i < 100; i++ {
		largeLog.WriteString("2024-01-15 10:30:" + string(rune('0'+i%10)) + " INFO Line " + string(rune('0'+i%10)) + "\n")
	}

	result = CompressLog(largeLog.String(), nil)
	if !strings.Contains(result, "...") {
		t.Error("Large log should be compressed with ellipsis")
	}
}

func TestCompressProse(t *testing.T) {
	// Test small prose (should not compress)
	smallProse := "This is a short text. It has two sentences."
	result := CompressProse(smallProse, nil)
	if result != smallProse {
		t.Errorf("Small prose should not be compressed")
	}

	// Test large prose
	var largeProse strings.Builder
	for i := 0; i < 50; i++ {
		largeProse.WriteString("This is sentence number " + string(rune('0'+i%10)) + ". ")
	}

	result = CompressProse(largeProse.String(), nil)
	if !strings.Contains(result, "...") {
		t.Error("Large prose should be compressed with ellipsis")
	}
}

func TestCompressContent(t *testing.T) {
	compressor := NewCompressor(1500, 4)

	// Test that compressContent adds marker
	content := strings.Repeat("x", 2000)
	result := compressor.CompressContent(content)
	if !strings.Contains(result, "[compressed]") {
		t.Error("Compressed content should have marker")
	}

	// Test small content (should not compress)
	smallContent := "small"
	result = compressor.CompressContent(smallContent)
	if result != smallContent {
		t.Errorf("Small content should not be compressed, got %q", result)
	}
}

func TestExtractQueryTerms(t *testing.T) {
	content := "Error occurred in the system. Warning: low memory. Failed to process."
	terms := extractQueryTerms(content)

	if len(terms) == 0 {
		t.Error("Should extract error-related terms")
	}

	// Should contain error keywords
	hasError := false
	for _, term := range terms {
		if term == "error" || term == "fail" || term == "warning" {
			hasError = true
			break
		}
	}
	if !hasError {
		t.Error("Should extract error/fail/warning terms")
	}
}

// 边界测试用例
func TestCompressJSON_EdgeCases(t *testing.T) {
	// 空 JSON
	result := CompressJSON("{}", nil)
	if result != "{}" {
		t.Errorf("Empty JSON object should not be compressed")
	}

	// 空数组
	result = CompressJSON("[]", nil)
	if result != "[]" {
		t.Errorf("Empty JSON array should not be compressed")
	}

	// 无效 JSON
	invalidJSON := `{invalid json}`
	result = CompressJSON(invalidJSON, nil)
	if result != invalidJSON {
		t.Errorf("Invalid JSON should be returned as-is")
	}

	// 嵌套 JSON
	nestedJSON := `{"data": {"nested": {"deep": "value"}}}`
	result = CompressJSON(nestedJSON, nil)
	if result == "" {
		t.Error("Nested JSON should not be empty")
	}
}

func TestCompressCode_EdgeCases(t *testing.T) {
	// 空代码
	result := CompressCode("", nil)
	if result != "" {
		t.Errorf("Empty code should return empty string")
	}

	// 单行代码
	singleLine := "func main() {}"
	result = CompressCode(singleLine, nil)
	if result != singleLine {
		t.Errorf("Single line code should not be compressed")
	}

	// 正好 50 行
	var exactly50Lines strings.Builder
	for i := 0; i < 50; i++ {
		_, _ = fmt.Fprintf(&exactly50Lines, "line %d\n", i)
	}
	result = CompressCode(exactly50Lines.String(), nil)
	if result == exactly50Lines.String() {
		t.Error("50 lines should be compressed")
	}
}

func TestCompressLog_EdgeCases(t *testing.T) {
	// 空日志
	result := CompressLog("", nil)
	if result != "" {
		t.Errorf("Empty log should return empty string")
	}

	// 单行日志
	singleLine := "2024-01-15 10:30:45 INFO Single line"
	result = CompressLog(singleLine, nil)
	if result != singleLine {
		t.Errorf("Single line log should not be compressed")
	}

	// 正好 50 行
	var exactly50Lines strings.Builder
	for i := 0; i < 50; i++ {
		_, _ = fmt.Fprintf(&exactly50Lines, "2024-01-15 10:30:%02d INFO Line %d\n", i%60, i)
	}
	result = CompressLog(exactly50Lines.String(), nil)
	if result == exactly50Lines.String() {
		t.Error("50 lines should be compressed")
	}
}

func TestCompressProse_EdgeCases(t *testing.T) {
	// 空文本
	result := CompressProse("", nil)
	if result != "" {
		t.Errorf("Empty prose should return empty string")
	}

	// 没有句号分隔的文本
	noSentences := "This is a long text without proper sentence endings"
	result = CompressProse(noSentences, nil)
	if result != noSentences {
		t.Errorf("Text without sentence separators should not be compressed")
	}

	// 正好 20 个句子
	var exactly20Sentences strings.Builder
	for i := 0; i < 20; i++ {
		_, _ = fmt.Fprintf(&exactly20Sentences, "Sentence %d. ", i)
	}
	result = CompressProse(exactly20Sentences.String(), nil)
	if result == exactly20Sentences.String() {
		t.Error("20 sentences should be compressed")
	}
}

func TestCompressContent_Fallback(t *testing.T) {
	compressor := NewCompressor(1000, 4)

	// 测试无法通过类型特定压缩的大内容
	largeUncompressable := strings.Repeat("x", 2000)
	result := compressor.CompressContent(largeUncompressable)
	if !strings.Contains(result, "[compressed]") {
		t.Error("Large uncompressable content should use fallback")
	}
	if !strings.Contains(result, "characters omitted") {
		t.Error("Fallback should include character count")
	}

	// 测试小内容不压缩
	smallContent := "small"
	result = compressor.CompressContent(smallContent)
	if result != smallContent {
		t.Errorf("小内容不应该被压缩，得到 %q", result)
	}
}

func TestCompressRequest(t *testing.T) {
	compressor := NewCompressor(100, 2)

	// 测试包含多个工具消息的请求
	req := map[string]interface{}{
		"messages": []interface{}{
			map[string]interface{}{
				"role":    "user",
				"content": "Hello",
			},
			map[string]interface{}{
				"role":    "tool",
				"content": strings.Repeat("x", 200),
			},
			map[string]interface{}{
				"role":    "tool",
				"content": strings.Repeat("y", 200),
			},
			map[string]interface{}{
				"role":    "tool",
				"content": strings.Repeat("z", 200),
			},
		},
	}

	result, compressed := compressor.CompressRequest(req)
	if !compressed {
		t.Error("Should compress old tool messages")
	}

	messages := result["messages"].([]interface{})
	// 最近的 2 个工具消息不应该被压缩
	msg2 := messages[2].(map[string]interface{})
	if strings.Contains(msg2["content"].(string), "[compressed]") {
		t.Error("Recent tool message should not be compressed")
	}

	// 第一个工具消息应该被压缩
	msg1 := messages[1].(map[string]interface{})
	if !strings.Contains(msg1["content"].(string), "[compressed]") {
		t.Error("Old tool message should be compressed")
	}
}

func TestCompressAnthropicRequest(t *testing.T) {
	compressor := NewCompressor(100, 2)

	// Anthropic Messages format: tool results are content blocks inside user messages.
	bigTool := strings.Repeat("2024-01-15 10:30:45 ERROR boom\n", 20)
	req := map[string]interface{}{
		"messages": []interface{}{
			map[string]interface{}{
				"role": "user",
				"content": []interface{}{
					map[string]interface{}{
						"type":        "tool_result",
						"tool_use_id": "toolu_1",
						"content":     bigTool,
					},
				},
			},
			map[string]interface{}{
				"role": "user",
				"content": []interface{}{
					map[string]interface{}{
						"type":        "tool_result",
						"tool_use_id": "toolu_2",
						"content":     "recent small result",
					},
				},
			},
			map[string]interface{}{
				"role": "user",
				"content": []interface{}{
					map[string]interface{}{
						"type":        "tool_result",
						"tool_use_id": "toolu_3",
						"content":     "newest small result",
					},
				},
			},
		},
	}

	result, compressed := compressor.CompressAnthropicRequest(req)
	if !compressed {
		t.Fatal("Should compress old tool_result block")
	}

	messages := result["messages"].([]interface{})
	first := messages[0].(map[string]interface{})
	block := first["content"].([]interface{})[0].(map[string]interface{})
	content, _ := block["content"].(string)
	if !strings.Contains(content, "[compressed]") {
		t.Errorf("Old tool_result should be compressed, got: %.100s", content)
	}

	// The newest two tool results must stay intact.
	for i := 1; i < 3; i++ {
		msg := messages[i].(map[string]interface{})
		blk := msg["content"].([]interface{})[0].(map[string]interface{})
		c, _ := blk["content"].(string)
		if strings.Contains(c, "[compressed]") {
			t.Errorf("Recent tool_result %d should not be compressed", i)
		}
	}
}

func TestCompressAnthropicRequest_ArrayContent(t *testing.T) {
	compressor := NewCompressor(100, 0)

	// tool_result content can also be an array of text blocks.
	bigTool := strings.Repeat("2024-01-15 10:30:45 ERROR boom\n", 20)
	req := map[string]interface{}{
		"messages": []interface{}{
			map[string]interface{}{
				"role": "user",
				"content": []interface{}{
					map[string]interface{}{
						"type":        "tool_result",
						"tool_use_id": "toolu_1",
						"content": []interface{}{
							map[string]interface{}{"type": "text", "text": bigTool},
						},
					},
				},
			},
		},
	}

	result, compressed := compressor.CompressAnthropicRequest(req)
	if !compressed {
		t.Fatal("Should compress text blocks inside tool_result")
	}
	messages := result["messages"].([]interface{})
	block := messages[0].(map[string]interface{})["content"].([]interface{})[0].(map[string]interface{})
	parts := block["content"].([]interface{})
	text := parts[0].(map[string]interface{})["text"].(string)
	if !strings.Contains(text, "[compressed]") {
		t.Error("Expected compressed marker in text block")
	}
}

func TestCompressAnthropicRequest_NonToolUntouched(t *testing.T) {
	compressor := NewCompressor(100, 0)
	big := strings.Repeat("x", 500)

	req := map[string]interface{}{
		"messages": []interface{}{
			map[string]interface{}{
				"role": "user",
				"content": []interface{}{
					map[string]interface{}{
						"type": "text",
						"text": big,
					},
				},
			},
		},
	}

	result, compressed := compressor.CompressAnthropicRequest(req)
	if compressed {
		t.Error("Plain user text should never be compressed")
	}
	messages := result["messages"].([]interface{})
	block := messages[0].(map[string]interface{})["content"].([]interface{})[0].(map[string]interface{})
	if block["text"] != big {
		t.Error("User text was modified")
	}
}

func TestCompressResponsesRequest(t *testing.T) {
	compressor := NewCompressor(100, 1)

	bigTool := strings.Repeat("2024-01-15 10:30:45 ERROR boom\n", 20)
	req := map[string]interface{}{
		"input": []interface{}{
			map[string]interface{}{
				"type":    "function_call_output",
				"call_id": "call_1",
				"output":  bigTool,
			},
			map[string]interface{}{
				"type":    "function_call_output",
				"call_id": "call_2",
				"output":  "recent result",
			},
		},
	}

	result, compressed := compressor.CompressResponsesRequest(req)
	if !compressed {
		t.Fatal("Should compress old function_call_output")
	}
	items := result["input"].([]interface{})
	first := items[0].(map[string]interface{})
	out, _ := first["output"].(string)
	if !strings.Contains(out, "[compressed]") {
		t.Error("Old output should be compressed")
	}
	// Recent output must stay intact.
	second := items[1].(map[string]interface{})
	if second["output"] != "recent result" {
		t.Error("Recent output should not be compressed")
	}
}

func TestCompressContent_FallbackKeepsValidUTF8(t *testing.T) {
	// Chinese text is 3 bytes per rune; a byte-based cut can split a rune.
	compressor := NewCompressor(1001, 4)
	content := strings.Repeat("中文内容测试", 300) + strings.Repeat("日志行\n", 200)
	result := compressor.CompressContent(content)
	if !utf8.ValidString(result) {
		t.Fatalf("fallback produced invalid UTF-8")
	}
	if len(result) >= len(content) {
		t.Fatalf("fallback did not shrink content: %d >= %d", len(result), len(content))
	}
}

func TestCompressContent_FallbackSkipsWhenNotShorter(t *testing.T) {
	compressor := NewCompressor(1000, 4)
	// Only 1 byte over the threshold: head+tail+marker would be longer.
	content := strings.Repeat("x", 1001)
	result := compressor.CompressContent(content)
	if result != content {
		t.Errorf("content that cannot shrink should be returned unchanged, got len %d (orig %d)", len(result), len(content))
	}
}

func TestCompressJSON_TruncationKeepsValidUTF8(t *testing.T) {
	// A long multi-byte JSON string must be truncated on rune boundaries.
	long := strings.Repeat("中文", 600)
	content := `{"text":"` + long + `","pad":"` + strings.Repeat("x", 2000) + `"}`
	result := CompressJSON(content, nil)
	if len(result) >= len(content) {
		t.Fatalf("CompressJSON did not shrink content: %d >= %d", len(result), len(content))
	}
	if !utf8.ValidString(result) {
		t.Fatal("CompressJSON produced invalid UTF-8")
	}
}

func TestNewCompressorNegativeThresholdsDoNotPanic(t *testing.T) {
	compressor := NewCompressor(-10, -1)
	result := compressor.CompressContent(strings.Repeat("x", 100))
	if !strings.Contains(result, "[compressed]") {
		t.Errorf("expected compression with clamped thresholds, got %.60s", result)
	}
	if !utf8.ValidString(result) {
		t.Fatal("invalid UTF-8")
	}
}

func TestHeadTailBytes(t *testing.T) {
	// Short strings and exact fits are returned as-is.
	if got := headBytes("abc", 5); got != "abc" {
		t.Errorf("headBytes short = %q", got)
	}
	if got := tailBytes("abc", 5); got != "abc" {
		t.Errorf("tailBytes short = %q", got)
	}
	// "中" is 3 bytes; cutting after 2 bytes must back up to 0 to stay valid.
	if got := headBytes("中a", 2); got != "" {
		t.Errorf("headBytes split rune = %q, want empty", got)
	}
	if got := headBytes("中a", 3); got != "中" {
		t.Errorf("headBytes exact rune = %q, want 中", got)
	}
	// tailBytes must advance past continuation bytes to a rune start; when no
	// complete rune fits in n bytes the tail stays empty.
	if got := tailBytes("a中", 2); got != "" {
		t.Errorf("tailBytes mid-rune = %q, want empty", got)
	}
	if got := tailBytes("a中", 3); got != "中" {
		t.Errorf("tailBytes full rune = %q, want 中", got)
	}
	if got := tailBytes("a中", 3); got != "中" {
		t.Errorf("tailBytes exact = %q, want 中", got)
	}
	if got := tailBytes("a中", 4); got != "a中" {
		t.Errorf("tailBytes whole = %q, want a中", got)
	}
	if got := tailBytes("abc", 0); got != "" {
		t.Errorf("tailBytes zero = %q, want empty", got)
	}
}

func TestCompressJSONScalarValues(t *testing.T) {
	// Scalars and short strings must pass through compressJSONValue unchanged.
	content := `{"n":1,"f":1.5,"b":true,"z":null,"s":"短"}`
	result := CompressJSON(content, nil)
	if result != content {
		t.Errorf("small JSON should be returned unchanged, got %q", result)
	}
}

// Benchmark tests for regex performance optimization
func BenchmarkDetectContentType_Code(b *testing.B) {
	code := `package main

import "fmt"

func main() {
	fmt.Println("Hello")
}`
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		DetectContentType(code)
	}
}

func BenchmarkDetectContentType_Log(b *testing.B) {
	log := `2024-01-15 10:30:45 INFO Starting server
2024-01-15 10:30:46 DEBUG Loading config
2024-01-15 10:30:47 ERROR Failed to connect
2024-01-15 10:30:48 WARN Low memory
2024-01-15 10:30:49 INFO Processing request`
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		DetectContentType(log)
	}
}

func BenchmarkIsCode(b *testing.B) {
	code := `package main

import "fmt"

func main() {
	fmt.Println("Hello")
}`
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		isCode(code)
	}
}

func BenchmarkIsLog(b *testing.B) {
	log := `2024-01-15 10:30:45 INFO Starting server
2024-01-15 10:30:46 DEBUG Loading config
2024-01-15 10:30:47 ERROR Failed to connect
2024-01-15 10:30:48 WARN Low memory
2024-01-15 10:30:49 INFO Processing request`
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		isLog(log)
	}
}

func TestCompressAnthropicSkipsCacheMarkedToolResult(t *testing.T) {
	c := NewCompressor(50, 0)
	markedBody := strings.Repeat(`{"key":"value","n":123}`, 40)
	plainBody := strings.Repeat(`{"key":"value","n":123}`, 40)
	req := map[string]interface{}{
		"messages": []interface{}{
			map[string]interface{}{
				"role": "user",
				"content": []interface{}{
					map[string]interface{}{
						"type":          "tool_result",
						"tool_use_id":   "call_1",
						"content":       markedBody,
						"cache_control": map[string]interface{}{"type": "ephemeral"},
					},
					map[string]interface{}{
						"type":        "tool_result",
						"tool_use_id": "call_2",
						"content":     plainBody,
					},
				},
			},
		},
	}
	out, changed := c.CompressAnthropicRequest(req)
	if !changed {
		t.Fatal("expected the unmarked tool result to be compressed")
	}
	blocks := out["messages"].([]interface{})[0].(map[string]interface{})["content"].([]interface{})
	if blocks[0].(map[string]interface{})["content"] != markedBody {
		t.Fatal("cache-marked tool result was modified")
	}
	if blocks[1].(map[string]interface{})["content"] == plainBody {
		t.Fatal("unmarked tool result was not compressed")
	}
	if !containsCacheControl(blocks[0]) || containsCacheControl(blocks[1]) {
		t.Fatal("containsCacheControl detection mismatch")
	}
}

func TestCompressResponsesSkipsCacheMarkedOutput(t *testing.T) {
	c := NewCompressor(50, 0)
	body := strings.Repeat(`{"key":"value","n":123}`, 40)
	req := map[string]interface{}{
		"input": []interface{}{
			map[string]interface{}{
				"type":          "function_call_output",
				"call_id":       "call_1",
				"output":        body,
				"cache_control": map[string]interface{}{"type": "ephemeral"},
			},
		},
	}
	out, changed := c.CompressResponsesRequest(req)
	if changed {
		t.Fatal("cache-marked output should not be compressed")
	}
	item := out["input"].([]interface{})[0].(map[string]interface{})
	if item["output"] != body {
		t.Fatal("cache-marked output was modified")
	}
}

func TestStableCompressionBoundary(t *testing.T) {
	body := strings.Repeat(`{"key":"value","n":123}`, 20)
	build := func(n int) map[string]interface{} {
		messages := make([]interface{}, 0, n)
		for i := 0; i < n; i++ {
			messages = append(messages, map[string]interface{}{
				"role":    "tool",
				"content": body,
			})
		}
		return map[string]interface{}{"messages": messages}
	}
	stable := NewCompressor(50, 4).Stable()
	req := build(9)
	out, changed := stable.CompressRequest(req)
	if !changed {
		t.Fatal("expected old tool results to be compressed")
	}
	messages := out["messages"].([]interface{})
	for i := 0; i < 4; i++ {
		if messages[i].(map[string]interface{})["content"] == body {
			t.Fatalf("message %d should be compressed", i)
		}
	}
	for i := 4; i < 9; i++ {
		if messages[i].(map[string]interface{})["content"] != body {
			t.Fatalf("message %d should stay inside the stable recent window", i)
		}
	}
	// Within the same boundary bucket, 8 and 9 tools compress the same prefix.
	req8 := build(8)
	_, _ = stable.CompressRequest(req8)
	first8 := req8["messages"].([]interface{})[0].(map[string]interface{})["content"]
	if first8 != messages[0].(map[string]interface{})["content"] {
		t.Fatal("compressed history changed when only a new result was appended")
	}
	// The default sliding policy is allowed to compress one more result.
	sliding := NewCompressor(50, 4)
	reqSliding := build(9)
	_, _ = sliding.CompressRequest(reqSliding)
	if reqSliding["messages"].([]interface{})[4].(map[string]interface{})["content"] == body {
		t.Fatal("sliding policy should have compressed the 5th result at 9 tools")
	}
}
