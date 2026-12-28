package ops

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

type templatePathOp struct {
	field   string
	index   int
	isIndex bool
}

func parseTemplatePath(expr string) ([]templatePathOp, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil, fmt.Errorf("%w: 模板表达式为空", ErrValidation)
	}
	var ops []templatePathOp
	for i := 0; i < len(expr); {
		if expr[i] == '.' {
			return nil, fmt.Errorf("%w: 模板表达式 %q 含空路径段", ErrValidation, expr)
		}
		start := i
		for i < len(expr) && expr[i] != '.' && expr[i] != '[' && expr[i] != ']' {
			i++
		}
		if i == start {
			return nil, fmt.Errorf("%w: 模板表达式 %q 无效", ErrValidation, expr)
		}
		ops = append(ops, templatePathOp{field: expr[start:i]})
		for i < len(expr) && expr[i] == '[' {
			i++
			idxStart := i
			for i < len(expr) && expr[i] >= '0' && expr[i] <= '9' {
				i++
			}
			if idxStart == i || i >= len(expr) || expr[i] != ']' {
				return nil, fmt.Errorf("%w: 模板表达式 %q 的下标无效", ErrValidation, expr)
			}
			idx, err := strconv.Atoi(expr[idxStart:i])
			if err != nil {
				return nil, fmt.Errorf("%w: 模板表达式 %q 的下标无效", ErrValidation, expr)
			}
			ops = append(ops, templatePathOp{index: idx, isIndex: true})
			i++
		}
		if i < len(expr) && expr[i] == '.' {
			i++
			if i >= len(expr) {
				return nil, fmt.Errorf("%w: 模板表达式 %q 结尾缺少字段", ErrValidation, expr)
			}
			continue
		}
		if i < len(expr) {
			return nil, fmt.Errorf("%w: 模板表达式 %q 无效", ErrValidation, expr)
		}
	}
	return ops, nil
}

func lookupTemplatePath(root map[string]any, expr string) (any, error) {
	ops, err := parseTemplatePath(expr)
	if err != nil {
		return nil, err
	}
	if len(ops) == 0 || ops[0].isIndex {
		return nil, fmt.Errorf("%w: 模板表达式 %q 必须以变量名开头", ErrValidation, expr)
	}
	var current any = root
	for i, op := range ops {
		if op.isIndex {
			switch value := current.(type) {
			case []any:
				if op.index < 0 || op.index >= len(value) {
					return nil, fmt.Errorf("%w: 模板变量 %q 下标 %d 越界", ErrValidation, expr, op.index)
				}
				current = value[op.index]
			default:
				return nil, fmt.Errorf("%w: 模板变量 %q 不能对非数组取下标", ErrValidation, expr)
			}
			continue
		}
		switch value := current.(type) {
		case map[string]any:
			next, ok := value[op.field]
			if !ok {
				return nil, fmt.Errorf("%w: 模板变量 %q 缺少字段 %q", ErrValidation, expr, op.field)
			}
			current = next
		default:
			_ = i
			return nil, fmt.Errorf("%w: 模板变量 %q 的路径 %q 不存在", ErrValidation, expr, op.field)
		}
	}
	return current, nil
}

func templateStringValue(value any) (string, error) {
	if text, ok := scalarEnvString(value); ok {
		return text, nil
	}
	return "", fmt.Errorf("%w: 模板变量值必须是字符串、数字或布尔值", ErrValidation)
}

var templateExprPattern = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)

func renderTemplateString(input string, ctx map[string]any) (string, error) {
	trimmed := strings.TrimSpace(input)
	if strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}") &&
		strings.Count(trimmed, "{{") == 1 && strings.Count(trimmed, "}}") == 1 {
		expr := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "{{"), "}}"))
		value, err := lookupTemplatePath(ctx, expr)
		if err != nil {
			return "", err
		}
		return templateStringValue(value)
	}
	if !strings.Contains(input, "{{") {
		return input, nil
	}
	matches := templateExprPattern.FindAllStringSubmatchIndex(input, -1)
	if len(matches) == 0 {
		return "", fmt.Errorf("%w: 模板字符串 %q 含未闭合的表达式", ErrValidation, input)
	}
	var b strings.Builder
	last := 0
	for _, match := range matches {
		b.WriteString(input[last:match[0]])
		expr := strings.TrimSpace(input[match[2]:match[3]])
		value, err := lookupTemplatePath(ctx, expr)
		if err != nil {
			return "", err
		}
		text, err := templateStringValue(value)
		if err != nil {
			return "", err
		}
		b.WriteString(text)
		last = match[1]
	}
	b.WriteString(input[last:])
	if strings.Contains(b.String(), "{{") || strings.Contains(b.String(), "}}") {
		return "", fmt.Errorf("%w: 模板字符串 %q 含无法解析的表达式", ErrValidation, input)
	}
	return b.String(), nil
}

func renderTemplateValue(input any, ctx map[string]any) (any, error) {
	switch value := input.(type) {
	case string:
		trimmed := strings.TrimSpace(value)
		if strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}") &&
			strings.Count(trimmed, "{{") == 1 && strings.Count(trimmed, "}}") == 1 {
			expr := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "{{"), "}}"))
			return lookupTemplatePath(ctx, expr)
		}
		return renderTemplateString(value, ctx)
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, item := range value {
			rendered, err := renderTemplateValue(item, ctx)
			if err != nil {
				return nil, fmt.Errorf("字段 %s: %w", key, err)
			}
			out[key] = rendered
		}
		return out, nil
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			rendered, err := renderTemplateValue(item, ctx)
			if err != nil {
				return nil, fmt.Errorf("下标 %d: %w", i, err)
			}
			out[i] = rendered
		}
		return out, nil
	default:
		return input, nil
	}
}

func buildStepOutputsContext(outputs map[string]any) map[string]any {
	steps := make(map[string]any, len(outputs))
	for id, output := range outputs {
		steps[id] = map[string]any{"output": output}
	}
	return steps
}

func renderStepInput(step PlaybookStep, params map[string]any, stepOutputs map[string]any) (map[string]any, error) {
	if params == nil {
		params = map[string]any{}
	}
	ctx := map[string]any{
		"params": params,
		"steps":  buildStepOutputsContext(stepOutputs),
	}
	out := make(map[string]any, len(step.With))
	for key, raw := range step.With {
		rendered, err := renderTemplateValue(raw, ctx)
		if err != nil {
			return nil, fmt.Errorf("渲染步骤 %s 的输入 %s 失败: %w", step.ID, key, err)
		}
		out[key] = rendered
	}
	return out, nil
}

func templateAdapterContext(input map[string]any, params map[string]any, stepOutputs map[string]any) map[string]any {
	if input == nil {
		input = map[string]any{}
	}
	if params == nil {
		params = map[string]any{}
	}
	return map[string]any{
		"input":  input,
		"params": params,
		"steps":  buildStepOutputsContext(stepOutputs),
	}
}

func canonicalJSONDigest(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		raw = []byte(fmt.Sprint(value))
	}
	return sha256Hex(string(raw))
}

func schemaNumber(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint:
		return float64(v), true
	case uint64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func schemaStringList(value any) []string {
	switch v := value.(type) {
	case []string:
		return append([]string(nil), v...)
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

func validateJSONSchema(schema map[string]any, value any, path string) error {
	if len(schema) == 0 {
		return nil
	}
	if path == "" {
		path = "$"
	}
	if rawType, ok := schema["type"]; ok {
		if expected, ok := rawType.(string); ok && expected != "" {
			if !matchesSchemaType(expected, value) {
				return fmt.Errorf("%s 类型应为 %s", path, expected)
			}
		}
	}
	if enumRaw, ok := schema["enum"]; ok {
		matched := false
		for _, item := range anySlice(enumRaw) {
			if schemaValuesEqual(item, value) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("%s 不在允许的枚举值中", path)
		}
	}
	if obj, ok := value.(map[string]any); ok {
		required := schemaStringList(schema["required"])
		for _, key := range required {
			if _, exists := obj[key]; !exists {
				return fmt.Errorf("%s 缺少必填字段 %s", path, key)
			}
		}
		if propsRaw, ok := schema["properties"]; ok {
			props, _ := propsRaw.(map[string]any)
			for key, propRaw := range props {
				item, exists := obj[key]
				if !exists {
					continue
				}
				propSchema, _ := propRaw.(map[string]any)
				if err := validateJSONSchema(propSchema, item, path+"."+key); err != nil {
					return err
				}
			}
			if extra, ok := schema["additionalProperties"]; ok {
				if allow, ok := extra.(bool); ok && !allow {
					for key := range obj {
						if _, exists := props[key]; !exists {
							return fmt.Errorf("%s 包含未声明字段 %s", path, key)
						}
					}
				}
			}
		} else if extra, ok := schema["additionalProperties"]; ok {
			if allow, ok := extra.(bool); ok && !allow {
				for key := range obj {
					return fmt.Errorf("%s 包含未声明字段 %s", path, key)
				}
			}
		}
	}
	if itemsRaw, ok := schema["items"]; ok {
		if arr, ok := value.([]any); ok {
			itemSchema, _ := itemsRaw.(map[string]any)
			for i, item := range arr {
				if err := validateJSONSchema(itemSchema, item, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	}
	if text, ok := value.(string); ok {
		if rawPattern, ok := schema["pattern"].(string); ok && rawPattern != "" {
			re, err := regexp.Compile(rawPattern)
			if err != nil {
				return fmt.Errorf("%s 的 pattern 无效", path)
			}
			if !re.MatchString(text) {
				return fmt.Errorf("%s 不符合 pattern %s", path, rawPattern)
			}
		}
		if minRaw, ok := schema["minLength"]; ok {
			if min, ok := schemaNumber(minRaw); ok && float64(len([]rune(text))) < min {
				return fmt.Errorf("%s 长度不能小于 %d", path, int(min))
			}
		}
	}
	if number, ok := schemaNumber(value); ok {
		if minRaw, ok := schema["minimum"]; ok {
			if min, ok := schemaNumber(minRaw); ok && number < min {
				return fmt.Errorf("%s 不能小于 %v", path, min)
			}
		}
		if maxRaw, ok := schema["maximum"]; ok {
			if max, ok := schemaNumber(maxRaw); ok && number > max {
				return fmt.Errorf("%s 不能大于 %v", path, max)
			}
		}
	}
	return nil
}

func anySlice(value any) []any {
	switch v := value.(type) {
	case []any:
		return v
	case []string:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = item
		}
		return out
	default:
		return nil
	}
}

func matchesSchemaType(expected string, value any) bool {
	switch expected {
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		switch value.(type) {
		case []any, []string:
			return true
		default:
			return false
		}
	case "string":
		_, ok := value.(string)
		return ok
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "integer":
		number, ok := schemaNumber(value)
		return ok && math.Trunc(number) == number
	case "number":
		_, ok := schemaNumber(value)
		return ok
	case "null":
		return value == nil
	default:
		return true
	}
}

func schemaValuesEqual(a, b any) bool {
	if na, ok := schemaNumber(a); ok {
		if nb, ok := schemaNumber(b); ok {
			return na == nb
		}
		return false
	}
	aj, errA := json.Marshal(a)
	bj, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	return string(aj) == string(bj)
}
