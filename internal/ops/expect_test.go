package ops

import (
	"strings"
	"testing"
)

func TestEvaluateStepExpectations(t *testing.T) {
	step := PlaybookStep{ID: "verify", Expect: map[string]any{
		"services[0].desiredCount": "{{params.desired_count}}",
		"services[0].status":       "ACTIVE",
	}}
	output := map[string]any{
		"services": []any{
			map[string]any{"desiredCount": float64(3), "status": "ACTIVE"},
		},
	}
	params := map[string]any{"desired_count": 3}
	if err := evaluateStepExpectations(step, output, params, nil); err != nil {
		t.Fatalf("matching expectations should pass: %v", err)
	}

	params["desired_count"] = 4
	err := evaluateStepExpectations(step, output, params, nil)
	if err == nil || !strings.Contains(err.Error(), "services[0].desiredCount") ||
		!strings.Contains(err.Error(), "期望 4") || !strings.Contains(err.Error(), "实际 3") {
		t.Fatalf("mismatch should report path, expected and actual: %v", err)
	}

	params["desired_count"] = 3
	missing := PlaybookStep{ID: "verify", Expect: map[string]any{"services[1].status": "ACTIVE"}}
	if err := evaluateStepExpectations(missing, output, params, nil); err == nil ||
		!strings.Contains(err.Error(), "缺少字段") {
		t.Fatalf("missing path should fail verification: %v", err)
	}

	if err := evaluateStepExpectations(step, "not-an-object", params, nil); err == nil ||
		!strings.Contains(err.Error(), "不是 JSON 对象") {
		t.Fatalf("non-object output should fail verification: %v", err)
	}

	fromSteps := PlaybookStep{ID: "verify", Expect: map[string]any{
		"services[0].desiredCount": "{{steps.before.output.services[0].desiredCount}}",
	}}
	stepOutputs := map[string]any{"before": output}
	if err := evaluateStepExpectations(fromSteps, output, map[string]any{}, stepOutputs); err != nil {
		t.Fatalf("expectation should render from prior step output: %v", err)
	}
}
