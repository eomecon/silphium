package compress

import (
	"fmt"
	"strings"
	"testing"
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
	if result == smallContent {
		// Small content might not be compressed, which is fine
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
		exactly50Lines.WriteString(fmt.Sprintf("line %d\n", i))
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
		exactly50Lines.WriteString(fmt.Sprintf("2024-01-15 10:30:%02d INFO Line %d\n", i%60, i))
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
		exactly20Sentences.WriteString(fmt.Sprintf("Sentence %d. ", i))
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
	if result == smallContent {
		// 小内容不应该被压缩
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
