package prompt

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// ExtractJSON finds the JSON value in model output that may be wrapped in
// prose or a fenced code block. It returns the raw JSON bytes of the selected
// value; the caller still validates it against the stage schema.
func ExtractJSON(output string) (json.RawMessage, error) {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return nil, fmt.Errorf("输出为空，没有 JSON")
	}
	if data, ok := decodeWholeJSON(trimmed); ok {
		return data, nil
	}
	for _, block := range fencedBlocks(trimmed) {
		if data, ok := decodeWholeJSON(strings.TrimSpace(block)); ok {
			return data, nil
		}
	}
	for i := len(trimmed) - 1; i >= 0; i-- {
		if trimmed[i] != '{' && trimmed[i] != '[' {
			continue
		}
		if data, ok := decodeJSONPrefix(trimmed[i:]); ok {
			return data, nil
		}
	}
	return nil, fmt.Errorf("未能从输出中提取 JSON")
}

func decodeWholeJSON(text string) (json.RawMessage, bool) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, false
	}
	switch value.(type) {
	case map[string]any, []any:
		return json.RawMessage(strings.TrimSpace(text)), true
	default:
		return nil, false
	}
}

func decodeJSONPrefix(text string) (json.RawMessage, bool) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, false
	}
	switch value.(type) {
	case map[string]any, []any:
		end := dec.InputOffset()
		if end <= 0 || end > int64(len(text)) {
			return nil, false
		}
		remaining := strings.TrimSpace(text[end:])
		if remaining != "" {
			switch remaining[0] {
			case '}', ']', ',', ':':
				return nil, false
			}
		}
		return json.RawMessage(strings.TrimSpace(text[:end])), true
	default:
		return nil, false
	}
}

func fencedBlocks(text string) []string {
	var blocks []string
	rest := text
	for {
		start := strings.Index(rest, "```")
		if start < 0 {
			break
		}
		after := rest[start+3:]
		lineEnd := strings.IndexByte(after, '\n')
		if lineEnd < 0 {
			break
		}
		lang := strings.TrimSpace(after[:lineEnd])
		if lang != "" && !strings.EqualFold(lang, "json") && !strings.EqualFold(lang, "jsonc") {
			// Unsupported fence: skip to its closing marker.
			end := strings.Index(after[lineEnd+1:], "```")
			if end < 0 {
				break
			}
			rest = after[lineEnd+1+end+3:]
			continue
		}
		body := after[lineEnd+1:]
		end := strings.Index(body, "```")
		if end < 0 {
			break
		}
		blocks = append(blocks, body[:end])
		rest = body[end+3:]
	}
	return blocks
}

// ValidateJSON decodes data and validates it against a JSON Schema subset.
func ValidateJSON(data []byte, schema json.RawMessage) error {
	if len(bytes.TrimSpace(schema)) == 0 {
		return nil
	}
	var schemaValue any
	dec := json.NewDecoder(bytes.NewReader(schema))
	dec.UseNumber()
	if err := dec.Decode(&schemaValue); err != nil {
		return fmt.Errorf("output schema 不是合法 JSON: %w", err)
	}
	schemaMap, ok := schemaValue.(map[string]any)
	if !ok {
		return fmt.Errorf("output schema 必须是对象")
	}

	valueDec := json.NewDecoder(bytes.NewReader(data))
	valueDec.UseNumber()
	var value any
	if err := valueDec.Decode(&value); err != nil {
		return fmt.Errorf("输出不是合法 JSON: %w", err)
	}
	if err := valueDec.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("输出 JSON 之后还有多余内容")
	}
	return validateValue(value, schemaMap, "$")
}

// ValidationError points at the first contract violation.
type ValidationError struct {
	Path    string
	Message string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("%s: %s", e.Path, e.Message)
}

func validateValue(value any, schema map[string]any, path string) error {
	if err := validateTypes(value, schema, path); err != nil {
		return err
	}
	if enum, ok := asSlice(schema["enum"]); ok {
		matched := false
		for _, candidate := range enum {
			if valuesEqual(value, candidate) {
				matched = true
				break
			}
		}
		if !matched {
			return &ValidationError{Path: path, Message: "值不在 enum 允许范围内"}
		}
	}
	if constValue, ok := schema["const"]; ok && !valuesEqual(value, constValue) {
		return &ValidationError{Path: path, Message: "值不等于 const"}
	}
	if alternatives, ok := asSlice(schema["anyOf"]); ok {
		if err := validateAnyOf(value, alternatives, path); err != nil {
			return err
		}
	}

	switch typed := value.(type) {
	case map[string]any:
		if err := validateObject(typed, schema, path); err != nil {
			return err
		}
	case []any:
		if err := validateArray(typed, schema, path); err != nil {
			return err
		}
	case string:
		if err := validateString(typed, schema, path); err != nil {
			return err
		}
	case json.Number:
		if err := validateNumber(typed, schema, path); err != nil {
			return err
		}
	}
	return nil
}

func validateTypes(value any, schema map[string]any, path string) error {
	rawType, hasType := schema["type"]
	if !hasType {
		return nil
	}
	types := typeList(rawType)
	if len(types) == 0 {
		return &ValidationError{Path: path, Message: "schema type 无效"}
	}
	for _, t := range types {
		if matchesType(value, t) {
			return nil
		}
	}
	return &ValidationError{Path: path, Message: fmt.Sprintf("类型不匹配，期望 %s", strings.Join(types, "|"))}
}

func typeList(raw any) []string {
	switch typed := raw.(type) {
	case string:
		return []string{typed}
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func matchesType(value any, expected string) bool {
	switch expected {
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "number":
		_, ok := value.(json.Number)
		return ok
	case "integer":
		n, ok := value.(json.Number)
		return ok && isIntegral(n)
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "null":
		return value == nil
	default:
		return true
	}
}

func validateObject(value map[string]any, schema map[string]any, path string) error {
	if required, ok := asSlice(schema["required"]); ok {
		for _, item := range required {
			key, ok := item.(string)
			if !ok {
				continue
			}
			if _, exists := value[key]; !exists {
				return &ValidationError{Path: path, Message: fmt.Sprintf("缺少必填字段 %q", key)}
			}
		}
	}
	properties, _ := schema["properties"].(map[string]any)
	additional, hasAdditional := schema["additionalProperties"]
	for key, val := range value {
		childPath := path + "." + key
		if propSchema, ok := properties[key].(map[string]any); ok {
			if err := validateValue(val, propSchema, childPath); err != nil {
				return err
			}
			continue
		}
		if hasAdditional {
			switch typed := additional.(type) {
			case bool:
				if !typed {
					return &ValidationError{Path: childPath, Message: "不允许的额外字段"}
				}
			case map[string]any:
				if err := validateValue(val, typed, childPath); err != nil {
					return err
				}
			}
		}
	}
	if min, ok := asInt(schema["minProperties"]); ok && len(value) < min {
		return &ValidationError{Path: path, Message: fmt.Sprintf("对象字段数少于 %d", min)}
	}
	if max, ok := asInt(schema["maxProperties"]); ok && len(value) > max {
		return &ValidationError{Path: path, Message: fmt.Sprintf("对象字段数多于 %d", max)}
	}
	return nil
}

func validateArray(value []any, schema map[string]any, path string) error {
	if min, ok := asInt(schema["minItems"]); ok && len(value) < min {
		return &ValidationError{Path: path, Message: fmt.Sprintf("数组元素少于 %d", min)}
	}
	if max, ok := asInt(schema["maxItems"]); ok && len(value) > max {
		return &ValidationError{Path: path, Message: fmt.Sprintf("数组元素多于 %d", max)}
	}
	if itemSchema, ok := schema["items"].(map[string]any); ok {
		for i, item := range value {
			if err := validateValue(item, itemSchema, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateString(value string, schema map[string]any, path string) error {
	length := len([]rune(value))
	if min, ok := asInt(schema["minLength"]); ok && length < min {
		return &ValidationError{Path: path, Message: fmt.Sprintf("长度小于 %d", min)}
	}
	if max, ok := asInt(schema["maxLength"]); ok && length > max {
		return &ValidationError{Path: path, Message: fmt.Sprintf("长度大于 %d", max)}
	}
	return nil
}

func validateNumber(value json.Number, schema map[string]any, path string) error {
	num, err := value.Float64()
	if err != nil {
		return &ValidationError{Path: path, Message: "数字格式无效"}
	}
	if min, ok := asFloat(schema["minimum"]); ok && num < min {
		return &ValidationError{Path: path, Message: fmt.Sprintf("数值小于 %v", min)}
	}
	if max, ok := asFloat(schema["maximum"]); ok && num > max {
		return &ValidationError{Path: path, Message: fmt.Sprintf("数值大于 %v", max)}
	}
	return nil
}

func validateAnyOf(value any, alternatives []any, path string) error {
	for _, raw := range alternatives {
		schema, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if validateValue(value, schema, path) == nil {
			return nil
		}
	}
	return &ValidationError{Path: path, Message: "不满足 anyOf 任一分支"}
}

func asSlice(value any) ([]any, bool) {
	slice, ok := value.([]any)
	return slice, ok
}

func asInt(value any) (int, bool) {
	switch typed := value.(type) {
	case json.Number:
		n, err := typed.Int64()
		return int(n), err == nil
	case float64:
		return int(typed), true
	default:
		return 0, false
	}
}

func asFloat(value any) (float64, bool) {
	switch typed := value.(type) {
	case json.Number:
		f, err := typed.Float64()
		return f, err == nil
	case float64:
		return typed, true
	default:
		return 0, false
	}
}

func isIntegral(n json.Number) bool {
	text := n.String()
	if !strings.ContainsAny(text, ".eE") {
		return true
	}
	f, err := n.Float64()
	return err == nil && f == float64(int64(f))
}

func valuesEqual(a, b any) bool {
	na, aNum := numericValue(a)
	nb, bNum := numericValue(b)
	if aNum && bNum {
		return na == nb
	}
	if aNum != bNum {
		return false
	}
	aj, errA := json.Marshal(a)
	bj, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(aj, bj)
}

func numericValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case json.Number:
		f, err := typed.Float64()
		return f, err == nil
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	default:
		return 0, false
	}
}
