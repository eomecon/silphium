package ops

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// evaluateStepExpectations checks a step's declared output expectations after
// the adapter succeeds. Expected values may reference params or prior outputs.
func evaluateStepExpectations(step PlaybookStep, output any, params, stepOutputs map[string]any) error {
	if len(step.Expect) == 0 {
		return nil
	}
	root, ok := output.(map[string]any)
	if !ok {
		return fmt.Errorf("步骤 %s 输出不是 JSON 对象，无法校验 expect", step.ID)
	}
	if params == nil {
		params = map[string]any{}
	}
	ctx := map[string]any{
		"params": params,
		"steps":  buildStepOutputsContext(stepOutputs),
	}
	keys := make([]string, 0, len(step.Expect))
	for key := range step.Expect {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		expected, err := renderTemplateValue(step.Expect[key], ctx)
		if err != nil {
			return fmt.Errorf("校验字段 %q 的期望值模板失败: %v", key, err)
		}
		actual, err := lookupTemplatePath(root, key)
		if err != nil {
			return fmt.Errorf("输出缺少字段 %q: %v", key, err)
		}
		if !schemaValuesEqual(expected, actual) {
			return fmt.Errorf("字段 %q 期望 %s，实际 %s", key,
				formatExpectationValue(expected), formatExpectationValue(actual))
		}
	}
	return nil
}

func formatExpectationValue(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return strings.TrimSpace(string(raw))
}
