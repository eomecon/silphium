package sdlc

import (
	"encoding/json"
	"fmt"
	"sort"
)

var builtinWorkflows = []Workflow{
	{
		Key:         "bugfix",
		Name:        "缺陷修复",
		Description: "需求澄清 → 实现 → 审查 → 测试 → 发布确认",
		Type:        TypeBugfix,
		Version:     1,
		Start:       StageRequirement,
		Stages: []StageDefinition{
			{
				Stage:        StageRequirement,
				Name:         "需求澄清",
				Role:         RoleCoordinator,
				TaskTitle:    "澄清缺陷范围与验收标准",
				Instructions: "梳理缺陷现象、复现路径、影响范围和可验证的验收标准。不要修改代码。输出 JSON 契约。",
				Transitions:  map[StageOutcome]StageName{OutcomePass: StageImplementation},
			},
			{
				Stage:        StageImplementation,
				Name:         "修复实现",
				Role:         RoleDeveloper,
				TaskTitle:    "实现修复",
				Instructions: "在工作区定位并修复缺陷，遵循项目规则，尽量补充或更新测试。完成后总结改动与已执行的验证。输出 JSON 契约。",
				Transitions:  map[StageOutcome]StageName{OutcomePass: StageReview},
			},
			{
				Stage:        StageReview,
				Name:         "代码审查",
				Role:         RoleReviewer,
				TaskTitle:    "审查变更",
				Instructions: "审查当前工作区改动是否解决需求、是否引入回归或安全问题。发现问题时 status 输出 changes_requested 并列出具体 findings；通过时输出 pass。不要直接修改代码。输出 JSON 契约。",
				Transitions: map[StageOutcome]StageName{
					OutcomePass:             StageTest,
					OutcomeChangesRequested: StageImplementation,
				},
			},
			{
				Stage:        StageTest,
				Name:         "测试验证",
				Role:         RoleTester,
				TaskTitle:    "执行测试与验证",
				Instructions: "运行与改动相关的构建、测试和静态检查，验证缺陷已修复且无回归。通过输出 pass；失败输出 fail 并给出失败证据。不要修改业务代码。输出 JSON 契约。",
				Transitions: map[StageOutcome]StageName{
					OutcomePass: StageRelease,
					OutcomeFail: StageImplementation,
				},
			},
			{
				Stage:        StageRelease,
				Name:         "发布确认",
				Role:         RoleCoordinator,
				TaskTitle:    "准备发布说明",
				Instructions: "汇总本次修复的变更、验证结果与发布注意事项，等待人工确认发布。输出 JSON 契约。",
				HumanGate:    true,
				GateTitle:    "确认发布",
				GateBody:     "请核对阶段输出与变更后决定是否批准发布。",
				Transitions: map[StageOutcome]StageName{
					OutcomePass:     StageDone,
					OutcomeRejected: StageImplementation,
				},
			},
		},
	},
	{
		Key:         "feature",
		Name:        "功能开发",
		Description: "需求澄清 → 方案设计 → 实现 → 审查 → 测试 → 发布确认",
		Type:        TypeFeature,
		Version:     1,
		Start:       StageRequirement,
		Stages: []StageDefinition{
			{
				Stage:        StageRequirement,
				Name:         "需求澄清",
				Role:         RoleCoordinator,
				TaskTitle:    "澄清功能需求与验收标准",
				Instructions: "梳理功能目标、非目标、使用场景和可验证的验收标准。不要修改代码。输出 JSON 契约。",
				Transitions:  map[StageOutcome]StageName{OutcomePass: StageDesign},
			},
			{
				Stage:        StageDesign,
				Name:         "方案设计",
				Role:         RoleCoordinator,
				TaskTitle:    "设计实现方案",
				Instructions: "结合项目现状给出实现方案、涉及文件、主要步骤、风险与验证计划。不要修改代码。输出 JSON 契约。",
				Transitions:  map[StageOutcome]StageName{OutcomePass: StageImplementation},
			},
			{
				Stage:        StageImplementation,
				Name:         "功能实现",
				Role:         RoleDeveloper,
				TaskTitle:    "实现功能",
				Instructions: "按照方案和项目规则实现功能，补充必要测试，完成后总结改动与验证。输出 JSON 契约。",
				Transitions:  map[StageOutcome]StageName{OutcomePass: StageReview},
			},
			{
				Stage:        StageReview,
				Name:         "代码审查",
				Role:         RoleReviewer,
				TaskTitle:    "审查变更",
				Instructions: "审查当前工作区改动是否满足需求与设计、是否引入回归或安全问题。发现问题时 status 输出 changes_requested 并列出具体 findings；通过时输出 pass。不要直接修改代码。输出 JSON 契约。",
				Transitions: map[StageOutcome]StageName{
					OutcomePass:             StageTest,
					OutcomeChangesRequested: StageImplementation,
				},
			},
			{
				Stage:        StageTest,
				Name:         "测试验证",
				Role:         RoleTester,
				TaskTitle:    "执行测试与验证",
				Instructions: "运行与改动相关的构建、测试和静态检查，验证功能符合验收标准且无回归。通过输出 pass；失败输出 fail 并给出失败证据。不要修改业务代码。输出 JSON 契约。",
				Transitions: map[StageOutcome]StageName{
					OutcomePass: StageRelease,
					OutcomeFail: StageImplementation,
				},
			},
			{
				Stage:        StageRelease,
				Name:         "发布确认",
				Role:         RoleCoordinator,
				TaskTitle:    "准备发布说明",
				Instructions: "汇总本次功能的变更、验证结果与发布注意事项，等待人工确认发布。输出 JSON 契约。",
				HumanGate:    true,
				GateTitle:    "确认发布",
				GateBody:     "请核对阶段输出与变更后决定是否批准发布。",
				Transitions: map[StageOutcome]StageName{
					OutcomePass:     StageDone,
					OutcomeRejected: StageImplementation,
				},
			},
		},
	},
	{
		Key:         "maintenance",
		Name:        "知识库维护",
		Description: "知识库盘点 → 治理执行 → 复核",
		Type:        TypeMaintenance,
		Version:     1,
		Start:       StageRequirement,
		Stages: []StageDefinition{
			{
				Stage:     StageRequirement,
				Name:      "知识库盘点",
				Role:      RoleCoordinator,
				TaskTitle: "盘点知识库并给出治理清单",
				Instructions: "使用 silphium-kb 的只读工具做一次盘点：kb_stats、kb_stale、kb_conflicts，以及 kb_tidy（默认 apply=false）。" +
					"汇总候选、冲突、陈旧和近义聚类，按优先级给出治理清单。本阶段不要执行任何修改。输出 JSON 契约。",
				Transitions: map[StageOutcome]StageName{
					OutcomePass:     StageImplementation,
					OutcomeRejected: StageDone,
				},
			},
			{
				Stage:     StageImplementation,
				Name:      "执行治理",
				Role:      RoleDeveloper,
				TaskTitle: "执行知识库治理",
				Instructions: "依据上一阶段的治理清单调用 silphium-kb 治理工具：先读后改，所有变更必须填写清晰的 reason 并带上 rev；" +
					"优先 kb_merge/kb_edit/kb_adopt/kb_drop/kb_pin/kb_forget，最后可用 kb_tidy(apply=true) 合并近义重复。" +
					"完成后用 kb_stats/kb_events 核对结果，并在 summary 中用 [kb:<id>] 引用受影响的条目。不要修改代码。输出 JSON 契约。",
				Transitions: map[StageOutcome]StageName{
					OutcomePass:             StageReview,
					OutcomeChangesRequested: StageReview,
				},
			},
			{
				Stage:     StageReview,
				Name:      "治理复核",
				Role:      RoleReviewer,
				TaskTitle: "复核知识库治理",
				Instructions: "核对 kb_events 与 kb_stats：每条治理变更是否可归因、理由是否充分，是否遗留冲突或误删。" +
					"通过输出 pass；发现问题输出 changes_requested 并列出具体条目与原因。不要直接修改知识库。输出 JSON 契约。",
				Transitions: map[StageOutcome]StageName{
					OutcomePass:             StageDone,
					OutcomeChangesRequested: StageImplementation,
				},
			},
		},
	},
}

// BuiltinWorkflows returns copies of the built-in workflow definitions.
func BuiltinWorkflows() []Workflow {
	out := make([]Workflow, 0, len(builtinWorkflows))
	for _, wf := range builtinWorkflows {
		out = append(out, cloneWorkflow(wf))
	}
	return out
}

// WorkflowByKey returns a built-in workflow by key.
func WorkflowByKey(key string) (Workflow, bool) {
	for _, wf := range builtinWorkflows {
		if wf.Key == key {
			return cloneWorkflow(wf), true
		}
	}
	return Workflow{}, false
}

// WorkflowForType returns the default workflow for a work item type.
func WorkflowForType(workType WorkItemType) (Workflow, bool) {
	return WorkflowByKey(string(workType))
}

// Stage finds a stage definition by name.
func (w Workflow) Stage(name StageName) (StageDefinition, bool) {
	for _, stage := range w.Stages {
		if stage.Stage == name {
			return cloneStage(stage), true
		}
	}
	return StageDefinition{}, false
}

// Next returns the target stage for an outcome, when configured.
func (w Workflow) Next(def StageDefinition, outcome StageOutcome) (StageName, bool) {
	target, ok := def.Transitions[outcome]
	if !ok || target == "" {
		return "", false
	}
	return target, true
}

func cloneWorkflow(wf Workflow) Workflow {
	wf.Stages = append([]StageDefinition(nil), wf.Stages...)
	for i := range wf.Stages {
		wf.Stages[i] = cloneStage(wf.Stages[i])
	}
	return wf
}

func cloneStage(stage StageDefinition) StageDefinition {
	if stage.Transitions != nil {
		transitions := make(map[StageOutcome]StageName, len(stage.Transitions))
		for k, v := range stage.Transitions {
			transitions[k] = v
		}
		stage.Transitions = transitions
	}
	return stage
}

// StageOutputSchema builds the JSON Schema for a stage output contract.
func StageOutputSchema(def StageDefinition) json.RawMessage {
	statuses := []string{string(OutcomePass)}
	seen := map[string]bool{string(OutcomePass): true}
	for outcome := range def.Transitions {
		key := string(outcome)
		if !seen[key] {
			seen[key] = true
			statuses = append(statuses, key)
		}
	}
	if !seen[string(OutcomeBlocked)] {
		statuses = append(statuses, string(OutcomeBlocked))
	}
	sort.Strings(statuses)

	properties := map[string]any{
		"status": map[string]any{
			"type": "string",
			"enum": statuses,
		},
		"summary": map[string]any{
			"type":      "string",
			"minLength": 1,
		},
	}
	for key, schema := range stageExtraProperties(def.Stage) {
		properties[key] = schema
	}
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"status", "summary"},
		"properties":           properties,
	}
	data, _ := json.Marshal(schema)
	return data
}

func stageExtraProperties(stage StageName) map[string]any {
	strings := func() map[string]any {
		return map[string]any{
			"type":  "array",
			"items": map[string]any{"type": "string"},
		}
	}
	switch stage {
	case StageRequirement:
		return map[string]any{
			"acceptance_criteria": strings(),
			"scope":               strings(),
		}
	case StageDesign:
		return map[string]any{
			"plan":  strings(),
			"files": strings(),
			"risks": strings(),
		}
	case StageImplementation:
		return map[string]any{
			"changes":      strings(),
			"verification": strings(),
		}
	case StageReview:
		return map[string]any{
			"findings": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"severity", "message"},
					"properties": map[string]any{
						"severity": map[string]any{"type": "string", "enum": []string{"info", "warning", "error"}},
						"file":     map[string]any{"type": "string"},
						"line":     map[string]any{"type": "integer", "minimum": 0},
						"message":  map[string]any{"type": "string", "minLength": 1},
					},
				},
			},
		}
	case StageTest:
		return map[string]any{
			"checks": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"name", "passed"},
					"properties": map[string]any{
						"name":    map[string]any{"type": "string", "minLength": 1},
						"command": map[string]any{"type": "string"},
						"passed":  map[string]any{"type": "boolean"},
						"output":  map[string]any{"type": "string"},
					},
				},
			},
		}
	case StageRelease:
		return map[string]any{
			"notes":     strings(),
			"checklist": strings(),
		}
	default:
		return nil
	}
}

// ValidateWorkflow checks the structural invariants the engine relies on.
func ValidateWorkflow(wf Workflow) error {
	if wf.Key == "" || wf.Start == "" || len(wf.Stages) == 0 {
		return fmt.Errorf("workflow %q 缺少 key/start/stages", wf.Key)
	}
	names := map[StageName]bool{}
	for _, stage := range wf.Stages {
		if stage.Stage == "" {
			return fmt.Errorf("workflow %q 含空阶段名", wf.Key)
		}
		if names[stage.Stage] {
			return fmt.Errorf("workflow %q 阶段重复: %s", wf.Key, stage.Stage)
		}
		names[stage.Stage] = true
		if stage.Role == "" {
			return fmt.Errorf("workflow %q 阶段 %s 缺少 role", wf.Key, stage.Stage)
		}
		if _, ok := stage.Transitions[OutcomePass]; !ok {
			return fmt.Errorf("workflow %q 阶段 %s 缺少 pass 流转", wf.Key, stage.Stage)
		}
	}
	if !names[wf.Start] {
		return fmt.Errorf("workflow %q 的 start %s 不在阶段列表中", wf.Key, wf.Start)
	}
	for _, stage := range wf.Stages {
		for outcome, target := range stage.Transitions {
			if target == StageDone {
				continue
			}
			if !names[target] {
				return fmt.Errorf("workflow %q 阶段 %s 的 %s 指向不存在的阶段 %s", wf.Key, stage.Stage, outcome, target)
			}
		}
	}
	return nil
}
