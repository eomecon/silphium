package ops

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

type PreflightRequest struct {
	PlaybookKey     string
	PlaybookVersion int
	ProfileKey      string
	Params          map[string]any
}

type PreflightResult struct {
	Playbook        PlaybookVersion            `json:"playbook"`
	Definition      PlaybookDefinition         `json:"definition"`
	Profile         Profile                    `json:"profile"`
	ProfileSnapshot map[string]any             `json:"profile_snapshot"`
	Bindings        map[string]ResolvedBinding `json:"bindings"`
	Validation      PlaybookValidation         `json:"validation"`
	Gaps            []PlaybookIssue            `json:"gaps"`
	NeedsDocker     bool                       `json:"needs_docker"`
}

func (r PreflightResult) OK() bool {
	return len(r.Gaps) == 0
}

type PreflightError struct {
	Result PreflightResult
}

func (e *PreflightError) Error() string {
	if e == nil || len(e.Result.Gaps) == 0 {
		return "ops 启动预检失败"
	}
	parts := make([]string, 0, len(e.Result.Gaps))
	for _, issue := range e.Result.Gaps {
		label := issue.Code
		if issue.StepID != "" {
			label += "(" + issue.StepID + ")"
		}
		if issue.Message != "" {
			parts = append(parts, label+": "+issue.Message)
		} else {
			parts = append(parts, label)
		}
	}
	return "ops 启动预检失败: " + strings.Join(parts, "; ")
}

func (e *PreflightError) Unwrap() error { return ErrValidation }

func hasPlaybookIssue(issues []PlaybookIssue, code, stepID string) bool {
	for _, issue := range issues {
		if issue.Code == code && issue.StepID == stepID {
			return true
		}
	}
	return false
}

func (e *Executor) PreflightRun(ctx context.Context, req PreflightRequest) (PreflightResult, error) {
	result := PreflightResult{Bindings: map[string]ResolvedBinding{}}
	addGap := func(issue PlaybookIssue) {
		result.Gaps = append(result.Gaps, issue)
	}
	version, err := e.store.ResolvePlaybookVersion(ctx, req.PlaybookKey, req.PlaybookVersion)
	if err != nil {
		code := "invalid_playbook"
		if strings.Contains(err.Error(), "没有已确认版本") || strings.Contains(err.Error(), "尚未确认") {
			code = "playbook_not_confirmed"
		} else if errors.Is(err, ErrNotFound) {
			code = "missing_playbook"
		}
		addGap(PlaybookIssue{Code: code, Message: err.Error()})
		return result, &PreflightError{Result: result}
	}
	result.Playbook = version
	definition, err := parseStoredPlaybookDocument(version.Definition)
	if err != nil {
		addGap(PlaybookIssue{Code: "invalid_definition", Message: err.Error()})
		return result, &PreflightError{Result: result}
	}
	result.Definition = definition
	profile, err := e.store.GetProfile(ctx, strings.TrimSpace(req.ProfileKey))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			addGap(PlaybookIssue{Code: "missing_profile", Message: fmt.Sprintf("profile %q 不存在；请先创建项目环境 profile", req.ProfileKey)})
			return result, &PreflightError{Result: result}
		}
		return result, err
	}
	result.Profile = profile
	result.ProfileSnapshot = SnapshotProfile(profile)

	validation, err := e.store.ValidatePlaybookDefinition(ctx, definition, profile.Key)
	if err != nil {
		return result, err
	}
	result.Validation = validation
	result.Gaps = append(result.Gaps, validation.Issues...)

	params := req.Params
	if params == nil {
		params = map[string]any{}
	}
	if len(definition.Inputs) > 0 {
		if err := validateJSONSchema(definition.Inputs, params, "params"); err != nil {
			addGap(PlaybookIssue{Code: "invalid_params", Message: fmt.Sprintf("启动参数不完整或格式无效: %v", err)})
		}
	}

	var allSteps []PlaybookStep
	allSteps = append(allSteps, definition.Steps...)
	if definition.OnFailure != nil {
		allSteps = append(allSteps, definition.OnFailure.Steps...)
	}
	resolvedByKey := map[string]ResolvedBinding{}
	for _, step := range allSteps {
		key := capabilityIdentity(step.Capability, step.Version)
		if _, exists := resolvedByKey[key]; exists {
			continue
		}
		resolved, rerr := e.store.resolveSnapshotBinding(ctx, profile, step.Capability, step.Version)
		if rerr != nil {
			if validation.OK && !hasPlaybookIssue(result.Gaps, "missing_binding", step.ID) {
				addGap(PlaybookIssue{Code: "missing_binding", StepID: step.ID, Capability: step.Capability, Message: rerr.Error()})
			}
			continue
		}
		resolvedByKey[key] = resolved
		result.Bindings[key] = resolved
	}

	seenAdapters := map[string]bool{}
	for _, step := range allSteps {
		resolved, ok := resolvedByKey[capabilityIdentity(step.Capability, step.Version)]
		if !ok {
			continue
		}
		adapterKey := fmt.Sprintf("%s@%d", resolved.Adapter.Key, resolved.Adapter.Version)
		if !seenAdapters[adapterKey] {
			seenAdapters[adapterKey] = true
			for _, issue := range validateAdapterHeaderRefs(profile, resolved.Adapter) {
				addGap(issue)
			}
		}
	}
	for _, issue := range validateProfileSecretRefs(profile) {
		addGap(issue)
	}

	dockerSteps := make([]PlaybookStep, 0)
	for _, step := range allSteps {
		resolved, ok := resolvedByKey[capabilityIdentity(step.Capability, step.Version)]
		if !ok {
			continue
		}
		if !needsDockerSandbox(resolved.Capability, resolved.Adapter, profile) {
			continue
		}
		result.NeedsDocker = true
		dockerSteps = append(dockerSteps, step)
		if resolved.Adapter.Kind == AdapterKindCLI && resolveDockerImage(profile, resolved.Adapter) == "" &&
			!hasPlaybookIssue(result.Gaps, "missing_docker", step.ID) {
			addGap(PlaybookIssue{
				Code:       "missing_docker",
				StepID:     step.ID,
				Capability: step.Capability,
				Message:    fmt.Sprintf("步骤 %q 为写操作，必须使用 Docker 沙箱，但 adapter %s@%d 缺少 image；请为 adapter 配置 image 或在 profile policy 设置 docker_image", step.ID, resolved.Adapter.Key, resolved.Adapter.Version),
			})
		}
	}
	if result.NeedsDocker {
		if err := e.docker().Available(ctx); err != nil {
			for _, step := range dockerSteps {
				addGap(PlaybookIssue{
					Code:       "docker_unavailable",
					StepID:     step.ID,
					Capability: step.Capability,
					Message:    err.Error(),
				})
			}
		}
	}
	if len(result.Gaps) > 0 {
		return result, &PreflightError{Result: result}
	}
	return result, nil
}
