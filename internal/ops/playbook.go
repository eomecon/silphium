package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// PlaybookAPIVersion is the DSL version accepted by playbook definitions.
const PlaybookAPIVersion = "ops.silphium/v1"

// PlaybookDefinition is the strict JSON playbook DSL.
type PlaybookDefinition struct {
	APIVersion  string           `json:"api_version"`
	Key         string           `json:"key"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Inputs      map[string]any   `json:"inputs,omitempty"`
	Steps       []PlaybookStep   `json:"steps"`
	OnFailure   *PlaybookFailure `json:"on_failure,omitempty"`
}

// PlaybookStep declares one capability invocation inside a playbook version.
type PlaybookStep struct {
	ID         string         `json:"id"`
	Capability string         `json:"capability"`
	Version    int            `json:"version"`
	DependsOn  []string       `json:"depends_on,omitempty"`
	With       map[string]any `json:"with,omitempty"`
	Expect     map[string]any `json:"expect,omitempty"`
	Gate       *PlaybookGate  `json:"gate,omitempty"`
	Retry      *PlaybookRetry `json:"retry,omitempty"`
}

// PlaybookGate is a human confirmation point required before a step runs.
type PlaybookGate struct {
	Reason      string `json:"reason"`
	RiskSummary string `json:"risk_summary"`
}

// PlaybookRetry declares bounded automatic retries for a step.
type PlaybookRetry struct {
	MaxAttempts int `json:"max_attempts"`
	BackoffMS   int `json:"backoff_ms,omitempty"`
}

// PlaybookFailure is the rollback branch executed when a trigger step fails.
type PlaybookFailure struct {
	TriggerSteps []string       `json:"trigger_steps"`
	Steps        []PlaybookStep `json:"steps"`
}

// PlaybookIssue is one validation gap with a stable machine-readable code.
type PlaybookIssue struct {
	Code       string `json:"code"`
	StepID     string `json:"step_id,omitempty"`
	Capability string `json:"capability,omitempty"`
	Message    string `json:"message"`
}

// PlaybookValidation is the full preflight result for a playbook definition
// against one profile.
type PlaybookValidation struct {
	OK            bool            `json:"ok"`
	ProfileKey    string          `json:"profile_key,omitempty"`
	Issues        []PlaybookIssue `json:"issues"`
	Capabilities  []string        `json:"capabilities"`
	Gates         []string        `json:"gates"`
	RollbackSteps []string        `json:"rollback_steps"`
}

// Summary converts the validation result into the stored validation_summary.
func (v PlaybookValidation) Summary() map[string]any {
	issues := make([]map[string]any, 0, len(v.Issues))
	for _, issue := range v.Issues {
		item := map[string]any{"code": issue.Code, "message": issue.Message}
		if issue.StepID != "" {
			item["step_id"] = issue.StepID
		}
		if issue.Capability != "" {
			item["capability"] = issue.Capability
		}
		issues = append(issues, item)
	}
	summary := map[string]any{
		"ok":             v.OK,
		"issues":         issues,
		"capabilities":   nonNilStrings(v.Capabilities),
		"gates":          nonNilStrings(v.Gates),
		"rollback_steps": nonNilStrings(v.RollbackSteps),
	}
	if v.ProfileKey != "" {
		summary["profile_key"] = v.ProfileKey
	}
	return summary
}

// PlaybookValidationError reports why a draft cannot be confirmed. It wraps
// ErrValidation so callers can treat it like other validation failures.
type PlaybookValidationError struct {
	Validation PlaybookValidation
}

func (e *PlaybookValidationError) Error() string {
	if e == nil || len(e.Validation.Issues) == 0 {
		return fmt.Sprintf("%v: 剧本校验未通过", ErrValidation)
	}
	parts := make([]string, 0, len(e.Validation.Issues))
	for _, issue := range e.Validation.Issues {
		if issue.StepID != "" {
			parts = append(parts, fmt.Sprintf("[%s] %s: %s", issue.Code, issue.StepID, issue.Message))
			continue
		}
		parts = append(parts, fmt.Sprintf("[%s] %s", issue.Code, issue.Message))
	}
	return fmt.Sprintf("%v: 剧本校验未通过（%d 项）: %s", ErrValidation, len(e.Validation.Issues), strings.Join(parts, "; "))
}

func (e *PlaybookValidationError) Unwrap() error { return ErrValidation }

// AvailablePlaybook is one confirmed, startable playbook version.
type AvailablePlaybook struct {
	Key           string     `json:"key"`
	Name          string     `json:"name"`
	Description   string     `json:"description"`
	Version       int        `json:"version"`
	ContentHash   string     `json:"content_hash"`
	ConfirmedAt   *time.Time `json:"confirmed_at,omitempty"`
	ConfirmedBy   string     `json:"confirmed_by"`
	Capabilities  []string   `json:"capabilities"`
	Gates         []string   `json:"gates"`
	RollbackSteps []string   `json:"rollback_steps"`
}

// ParsePlaybookDefinition strictly decodes a JSON playbook definition.
func ParsePlaybookDefinition(raw []byte) (PlaybookDefinition, error) {
	def, _, err := parsePlaybookDocument(raw)
	return def, err
}

func parsePlaybookDocument(raw []byte) (PlaybookDefinition, map[string]any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return PlaybookDefinition{}, nil, fmt.Errorf("%w: 剧本定义不能为空", ErrValidation)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var def PlaybookDefinition
	if err := dec.Decode(&def); err != nil {
		return PlaybookDefinition{}, nil, fmt.Errorf("%w: 解析剧本定义失败: %v", ErrValidation, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return PlaybookDefinition{}, nil, fmt.Errorf("%w: 剧本定义包含多余内容", ErrValidation)
	}
	if err := validateDefinitionHeader(def); err != nil {
		return PlaybookDefinition{}, nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return PlaybookDefinition{}, nil, fmt.Errorf("%w: 解析剧本定义失败: %v", ErrValidation, err)
	}
	return def, doc, nil
}

func parseStoredPlaybookDocument(definition map[string]any) (PlaybookDefinition, error) {
	if len(definition) == 0 {
		return PlaybookDefinition{}, fmt.Errorf("%w: 已存储的剧本定义为空", ErrValidation)
	}
	raw, err := json.Marshal(definition)
	if err != nil {
		return PlaybookDefinition{}, fmt.Errorf("%w: 序列化已存储剧本定义失败: %v", ErrValidation, err)
	}
	def, err := ParsePlaybookDefinition(raw)
	return def, err
}

func validateDefinitionHeader(def PlaybookDefinition) error {
	if strings.TrimSpace(def.APIVersion) != PlaybookAPIVersion {
		return fmt.Errorf("%w: 剧本 api_version 必须为 %q", ErrValidation, PlaybookAPIVersion)
	}
	def.Key = strings.TrimSpace(def.Key)
	if def.Key == "" {
		return fmt.Errorf("%w: 剧本定义缺少 key", ErrValidation)
	}
	if !validPlaybookKey(def.Key) {
		return fmt.Errorf("%w: 剧本 key %q 只能由小写字母、数字、-、_、. 组成，且不超过 64 字符", ErrValidation, def.Key)
	}
	if strings.TrimSpace(def.Name) == "" {
		return fmt.Errorf("%w: 剧本定义缺少 name", ErrValidation)
	}
	return nil
}

func validPlaybookKey(key string) bool {
	if key == "" || len(key) > 64 {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' {
			if i == 0 && (c == '-' || c == '_' || c == '.') {
				return false
			}
			continue
		}
		return false
	}
	return true
}

type playbookStepRef struct {
	id         string
	capKey     string
	capVersion int
	deps       []string
	gate       *PlaybookGate
	retry      *PlaybookRetry
	rollback   bool
}

type playbookCapabilityInfo struct {
	capability *Capability
	adapter    *Adapter
}

// ValidatePlaybookDefinition runs all preflight checks for def against the
// chosen profile. Missing capabilities and bindings are reported as issues;
// only storage failures return an error.
func (s *Store) ValidatePlaybookDefinition(ctx context.Context, def PlaybookDefinition, profileKey string) (PlaybookValidation, error) {
	profileKey = strings.TrimSpace(profileKey)
	result := PlaybookValidation{
		ProfileKey:    profileKey,
		Issues:        make([]PlaybookIssue, 0),
		Capabilities:  make([]string, 0),
		Gates:         make([]string, 0),
		RollbackSteps: make([]string, 0),
	}
	addIssue := func(code, stepID, capability, message string) {
		result.Issues = append(result.Issues, PlaybookIssue{
			Code: code, StepID: stepID, Capability: capability, Message: message,
		})
	}

	if def.APIVersion != PlaybookAPIVersion {
		addIssue("invalid_definition", "", "", fmt.Sprintf("剧本 api_version 必须为 %q", PlaybookAPIVersion))
	}
	if !validPlaybookKey(strings.TrimSpace(def.Key)) {
		addIssue("invalid_definition", "", "", "剧本缺少合法的 key")
	}
	if strings.TrimSpace(def.Name) == "" {
		addIssue("invalid_definition", "", "", "剧本缺少 name")
	}
	if len(def.Steps) == 0 {
		addIssue("missing_steps", "", "", "剧本至少需要声明一个 step")
	}
	if len(def.Inputs) > 0 {
		if typ, ok := def.Inputs["type"].(string); ok && typ != "" && typ != "object" {
			addIssue("invalid_inputs", "", "", fmt.Sprintf("剧本 inputs 必须是 JSON Schema object，当前 type=%q", typ))
		}
	}

	var refs []playbookStepRef
	mainIDs := map[string]bool{}
	allIDs := map[string]bool{}
	addStepRefs := func(steps []PlaybookStep, rollback bool) {
		for _, step := range steps {
			id := strings.TrimSpace(step.ID)
			capKey := strings.TrimSpace(step.Capability)
			ref := playbookStepRef{
				id: id, capKey: capKey, capVersion: step.Version,
				deps: step.DependsOn, gate: step.Gate, retry: step.Retry, rollback: rollback,
			}
			if id == "" {
				addIssue("invalid_step", "", capKey, "step 缺少 id")
			} else if allIDs[id] {
				addIssue("duplicate_step", id, capKey, fmt.Sprintf("step id %q 重复；主步骤与回滚步骤的 id 必须全局唯一", id))
			} else {
				allIDs[id] = true
				if !rollback {
					mainIDs[id] = true
				}
			}
			if capKey == "" || step.Version <= 0 {
				addIssue("invalid_step", id, "", "step 必须声明 capability 与大于 0 的 version")
			}
			if rollback {
				if id != "" {
					result.RollbackSteps = append(result.RollbackSteps, id)
				}
			} else if step.Gate != nil && id != "" {
				result.Gates = append(result.Gates, id)
			}
			refs = append(refs, ref)
		}
	}
	addStepRefs(def.Steps, false)
	if def.OnFailure != nil {
		if len(def.OnFailure.Steps) == 0 {
			addIssue("invalid_rollback", "", "", "on_failure 至少需要声明一个回滚步骤")
		}
		addStepRefs(def.OnFailure.Steps, true)
	}

	// Dependencies and cycles over the combined main/rollback DAG.
	for _, ref := range refs {
		for _, dep := range ref.deps {
			dep = strings.TrimSpace(dep)
			if dep == "" || !allIDs[dep] {
				addIssue("missing_dependency", ref.id, "", fmt.Sprintf("步骤 %q 的 depends_on 引用了不存在的步骤 %q", ref.id, dep))
			}
		}
	}
	if cycle := findStepCycle(refs, allIDs); len(cycle) > 0 {
		addIssue("dependency_cycle", cycle[0], "", fmt.Sprintf("步骤依赖存在环: %s", strings.Join(cycle, " -> ")))
	}

	// Required capabilities, kept in declaration order without duplicates.
	type capRef struct {
		key      string
		version  int
		identity string
	}
	capOrder := make([]capRef, 0)
	capSeen := make(map[string]bool)
	for _, ref := range refs {
		if ref.capKey == "" || ref.capVersion <= 0 {
			continue
		}
		identity := capabilityIdentity(ref.capKey, ref.capVersion)
		if capSeen[identity] {
			continue
		}
		capSeen[identity] = true
		capOrder = append(capOrder, capRef{key: ref.capKey, version: ref.capVersion, identity: identity})
		result.Capabilities = append(result.Capabilities, identity)
	}

	profile, profileFound := Profile{}, false
	if profileKey == "" {
		addIssue("missing_profile", "", "", "校验剧本必须指定 profile key；请先创建项目环境 profile 并传入 profile 参数")
	} else {
		found, err := s.GetProfile(ctx, profileKey)
		if err != nil {
			if isNotFound(err) {
				addIssue("missing_profile", "", "", fmt.Sprintf("profile %q 不存在；请先创建项目环境 profile", profileKey))
			} else {
				return PlaybookValidation{}, err
			}
		} else {
			profile = found
			profileFound = true
		}
	}

	capInfos := make(map[string]*playbookCapabilityInfo, len(capOrder))
	for _, capRef := range capOrder {
		info := &playbookCapabilityInfo{}
		capInfos[capRef.identity] = info
		capability, err := s.GetCapability(ctx, capRef.key, capRef.version)
		if err != nil {
			if isNotFound(err) {
				addIssue("missing_capability", "", capRef.identity, fmt.Sprintf("缺少能力 %s；请安装包含该能力的技能包并注册到能力目录", capRef.identity))
				continue
			}
			return PlaybookValidation{}, err
		}
		info.capability = &capability
		if !profileFound {
			continue
		}
		resolved, issue := s.resolveStepBinding(ctx, profile, capRef.key, capRef.version, capRef.identity)
		if issue != nil {
			result.Issues = append(result.Issues, *issue)
			continue
		}
		info.adapter = &resolved.Adapter
	}

	// Retry legality.
	for _, ref := range refs {
		if ref.retry == nil {
			continue
		}
		if ref.retry.MaxAttempts < 1 || ref.retry.MaxAttempts > 3 {
			addIssue("invalid_retry", ref.id, "", fmt.Sprintf("步骤 %q 的 retry.max_attempts 必须在 1..3 之间", ref.id))
		}
		if ref.retry.BackoffMS < 0 {
			addIssue("invalid_retry", ref.id, "", fmt.Sprintf("步骤 %q 的 retry.backoff_ms 不能为负数", ref.id))
		}
		if ref.retry.MaxAttempts <= 1 || ref.capKey == "" || ref.capVersion <= 0 {
			continue
		}
		info := capInfos[capabilityIdentity(ref.capKey, ref.capVersion)]
		if info == nil || info.capability == nil {
			continue
		}
		if info.capability.Effect != EffectRead || !info.capability.Idempotent {
			addIssue("illegal_retry", ref.id, "", fmt.Sprintf(
				"步骤 %q 的能力 %s@%d 不是只读且幂等（effect=%s, idempotent=%t），禁止自动重试；请移除 retry 或改用 on_failure 回滚/人工恢复",
				ref.id, ref.capKey, ref.capVersion, info.capability.Effect, info.capability.Idempotent))
		}
	}

	// Gate declarations.
	for _, ref := range refs {
		if ref.gate == nil {
			continue
		}
		if ref.rollback {
			addIssue("invalid_gate", ref.id, "", fmt.Sprintf("回滚步骤 %q 不能声明人工 gate；它由触发它的主步骤 gate 授权", ref.id))
			continue
		}
		if strings.TrimSpace(ref.gate.Reason) == "" || strings.TrimSpace(ref.gate.RiskSummary) == "" {
			addIssue("invalid_gate", ref.id, "", fmt.Sprintf("步骤 %q 的 gate 必须填写 reason 与 risk_summary", ref.id))
		}
	}

	// Production write guards.
	if profileFound && strings.EqualFold(strings.TrimSpace(profile.Env), "prod") {
		anyProdWrite := false
		for _, ref := range refs {
			info := capInfos[capabilityIdentity(ref.capKey, ref.capVersion)]
			if ref.capKey == "" || ref.capVersion <= 0 || info == nil || info.capability == nil {
				continue
			}
			if info.capability.Effect != EffectWrite && info.capability.Effect != EffectDestructive {
				continue
			}
			anyProdWrite = true
			if !ref.rollback && ref.gate == nil {
				addIssue("missing_gate", ref.id, "", fmt.Sprintf(
					"生产环境写入步骤 %q（%s@%d）必须声明人工 gate", ref.id, ref.capKey, ref.capVersion))
			}
			if profileSandboxDocker(profile) {
				continue
			}
			if info.adapter == nil {
				// Binding/adapter gaps are already reported as missing_binding.
				continue
			}
			if strings.TrimSpace(info.adapter.Image) == "" {
				addIssue("missing_docker", ref.id, "", fmt.Sprintf(
					"生产环境写入步骤 %q（%s@%d）缺少 Docker 沙箱：请为 adapter 配置 image，或在 profile policy 设置 sandbox=docker",
					ref.id, ref.capKey, ref.capVersion))
			}
		}
		if anyProdWrite && !policyAllowWrite(profile) {
			addIssue("missing_write_policy", "", "", fmt.Sprintf(
				"生产环境 profile %q 的 policy 未允许写入；请设置 policy.allow_write=true", profile.Key))
		}
	}

	// Rollback authorization and gate risk coverage.
	if def.OnFailure != nil {
		if len(def.OnFailure.TriggerSteps) == 0 {
			addIssue("invalid_rollback", "", "", "on_failure.trigger_steps 不能为空")
		}
		depMap := map[string][]string{}
		for _, ref := range refs {
			if ref.id == "" || ref.rollback {
				continue
			}
			depMap[ref.id] = ref.deps
		}
		triggerIDs := make([]string, 0, len(def.OnFailure.TriggerSteps))
		authorizedBy := map[string]bool{}
		for _, trigger := range def.OnFailure.TriggerSteps {
			trigger = strings.TrimSpace(trigger)
			if trigger == "" || !mainIDs[trigger] {
				addIssue("invalid_rollback", "", "", fmt.Sprintf("on_failure.trigger_steps 引用了不存在的主步骤 %q", trigger))
				continue
			}
			triggerIDs = append(triggerIDs, trigger)
			for id := range ancestorStepIDs(trigger, depMap) {
				authorizedBy[id] = true
			}
		}
		var gateRefs []playbookStepRef
		for _, ref := range refs {
			if ref.rollback || ref.gate == nil || ref.id == "" {
				continue
			}
			if authorizedBy[ref.id] {
				gateRefs = append(gateRefs, ref)
			}
		}
		for _, ref := range refs {
			if !ref.rollback || ref.capKey == "" || ref.capVersion <= 0 {
				continue
			}
			info := capInfos[capabilityIdentity(ref.capKey, ref.capVersion)]
			if info == nil || info.capability == nil {
				continue
			}
			if info.capability.Effect != EffectWrite && info.capability.Effect != EffectDestructive {
				continue
			}
			if len(gateRefs) == 0 {
				addIssue("missing_gate", ref.id, "", fmt.Sprintf(
					"回滚步骤 %q 为写操作，但触发步骤 %s 的依赖链上没有人工 gate 授权",
					ref.id, strings.Join(triggerIDs, ", ")))
				continue
			}
			covered := false
			gateIDs := make([]string, 0, len(gateRefs))
			for _, gateRef := range gateRefs {
				gateIDs = append(gateIDs, gateRef.id)
				if riskSummaryCovers(gateRef.gate.RiskSummary, ref.id) {
					covered = true
				}
			}
			if !covered {
				addIssue("rollback_not_covered", ref.id, "", fmt.Sprintf(
					"回滚步骤 %q 未在触发链 gate（%s）的 risk_summary 中覆盖；请在风险说明中写明“回滚”或步骤 id %q",
					ref.id, strings.Join(gateIDs, ", "), ref.id))
			}
		}
	}

	result.OK = len(result.Issues) == 0
	return result, nil
}

func (s *Store) resolveStepBinding(ctx context.Context, profile Profile, capKey string, capVersion int, identity string) (ResolvedBinding, *PlaybookIssue) {
	var matches []Binding
	var sameVersion []Binding
	for _, binding := range profile.Bindings {
		if strings.TrimSpace(binding.Capability) != capKey {
			continue
		}
		matches = append(matches, binding)
		if binding.CapabilityVersion == capVersion {
			sameVersion = append(sameVersion, binding)
		}
	}
	if len(sameVersion) == 0 {
		msg := fmt.Sprintf("profile %q 未绑定 capability %s；请在 profile bindings 中添加对应版本的绑定", profile.Key, identity)
		if len(matches) > 0 {
			versions := make([]string, 0, len(matches))
			for _, binding := range matches {
				versions = append(versions, fmt.Sprintf("%d", binding.CapabilityVersion))
			}
			msg = fmt.Sprintf("profile %q 未绑定 capability %s（当前绑定版本: %s）；请在 profile bindings 中添加该版本绑定",
				profile.Key, identity, strings.Join(versions, ", "))
		}
		return ResolvedBinding{}, &PlaybookIssue{Code: "missing_binding", Capability: identity, Message: msg}
	}
	if len(sameVersion) > 1 {
		return ResolvedBinding{}, &PlaybookIssue{
			Code: "ambiguous_binding", Capability: identity,
			Message: fmt.Sprintf("profile %q 为 capability %s 配置了多个绑定；请只保留一个", profile.Key, identity),
		}
	}
	resolved, err := s.resolveProfileBinding(ctx, profile, sameVersion[0])
	if err != nil {
		if isNotFound(err) {
			return ResolvedBinding{}, &PlaybookIssue{
				Code: "missing_binding", Capability: identity,
				Message: fmt.Sprintf("profile %q 的 capability %s 绑定缺少已安装的 adapter；请重新安装能力包或更新 profile 绑定: %v",
					profile.Key, identity, err),
			}
		}
		return ResolvedBinding{}, &PlaybookIssue{Code: "missing_binding", Capability: identity, Message: err.Error()}
	}
	return resolved, nil
}

func findStepCycle(refs []playbookStepRef, known map[string]bool) []string {
	deps := make(map[string][]string, len(refs))
	order := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref.id == "" || !known[ref.id] {
			continue
		}
		if _, seen := deps[ref.id]; !seen {
			order = append(order, ref.id)
			deps[ref.id] = nil
		}
		for _, dep := range ref.deps {
			dep = strings.TrimSpace(dep)
			if known[dep] {
				deps[ref.id] = append(deps[ref.id], dep)
			}
		}
	}
	state := map[string]int{}
	var stack []string
	var cycle []string
	var visit func(id string) bool
	visit = func(id string) bool {
		state[id] = 1
		stack = append(stack, id)
		for _, dep := range deps[id] {
			switch state[dep] {
			case 0:
				if visit(dep) {
					return true
				}
			case 1:
				start := 0
				for i, item := range stack {
					if item == dep {
						start = i
						break
					}
				}
				cycle = append(cycle, stack[start:]...)
				cycle = append(cycle, dep)
				return true
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = 2
		return false
	}
	for _, id := range order {
		if state[id] == 0 && visit(id) {
			return cycle
		}
	}
	return nil
}

func ancestorStepIDs(start string, deps map[string][]string) map[string]bool {
	seen := map[string]bool{}
	var walk func(id string)
	walk = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		for _, dep := range deps[id] {
			dep = strings.TrimSpace(dep)
			if _, ok := deps[dep]; ok {
				walk(dep)
			}
		}
	}
	if _, ok := deps[start]; ok {
		walk(start)
	} else {
		seen[start] = true
	}
	return seen
}

func riskSummaryCovers(summary, rollbackID string) bool {
	text := strings.TrimSpace(summary)
	if text == "" {
		return false
	}
	if rollbackID != "" && strings.Contains(text, rollbackID) {
		return true
	}
	if strings.Contains(text, "回滚") {
		return true
	}
	return strings.Contains(strings.ToLower(text), "rollback")
}

func policyAllowWrite(profile Profile) bool {
	if profile.Policy == nil {
		return false
	}
	value, ok := profile.Policy["allow_write"]
	if !ok {
		return false
	}
	allow, ok := value.(bool)
	return ok && allow
}

func profileSandboxDocker(profile Profile) bool {
	if profile.Policy == nil {
		return false
	}
	value, ok := profile.Policy["sandbox"]
	if !ok {
		return false
	}
	sandbox, ok := value.(string)
	return ok && strings.EqualFold(strings.TrimSpace(sandbox), "docker")
}

// CreatePlaybookDraft creates the playbook identity when needed and stores the
// first draft version. Semantic capability checks happen at validation time.
func (s *Store) CreatePlaybookDraft(ctx context.Context, raw []byte, actor Actor) (PlaybookVersion, error) {
	def, doc, err := parsePlaybookDocument(raw)
	if err != nil {
		return PlaybookVersion{}, err
	}
	key := strings.TrimSpace(def.Key)
	if existing, err := s.GetPlaybook(ctx, key); err == nil {
		versions, listErr := s.ListPlaybookVersions(ctx, key)
		if listErr != nil {
			return PlaybookVersion{}, listErr
		}
		if len(versions) > 0 {
			return PlaybookVersion{}, fmt.Errorf("%w: playbook %s 已存在；请通过 POST /api/ops/playbooks/%s/versions 创建新草稿", ErrExists, key, key)
		}
		_ = existing
	} else if isNotFound(err) {
		if _, createErr := s.CreatePlaybook(ctx, Playbook{
			Key: key, Name: strings.TrimSpace(def.Name), Description: strings.TrimSpace(def.Description),
			CreatedBy: defaultCreatedBy(actor),
		}, actor); createErr != nil {
			return PlaybookVersion{}, createErr
		}
	} else {
		return PlaybookVersion{}, err
	}
	return s.CreatePlaybookVersion(ctx, PlaybookVersion{
		PlaybookKey: key, Version: 1, Status: PlaybookDraft,
		Definition: doc, CreatedBy: defaultCreatedBy(actor),
	}, actor)
}

// DraftNextPlaybookVersion creates a new draft version based on an existing
// playbook that already has a confirmed version; older versions stay untouched.
func (s *Store) DraftNextPlaybookVersion(ctx context.Context, key string, raw []byte, actor Actor) (PlaybookVersion, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return PlaybookVersion{}, fmt.Errorf("%w: 必须指定 playbook key", ErrValidation)
	}
	def, doc, err := parsePlaybookDocument(raw)
	if err != nil {
		return PlaybookVersion{}, err
	}
	if strings.TrimSpace(def.Key) != key {
		return PlaybookVersion{}, fmt.Errorf("%w: 剧本定义 key %q 与目标 playbook %q 不一致", ErrValidation, strings.TrimSpace(def.Key), key)
	}
	if _, err := s.GetPlaybook(ctx, key); err != nil {
		if isNotFound(err) {
			return PlaybookVersion{}, fmt.Errorf("%w: playbook %s 不存在；请先创建草稿", ErrNotFound, key)
		}
		return PlaybookVersion{}, err
	}
	if _, err := s.LatestConfirmedPlaybookVersion(ctx, key); err != nil {
		if isNotFound(err) {
			return PlaybookVersion{}, fmt.Errorf("%w: playbook %s 还没有已确认版本；请先确认当前草稿，再创建新版本", ErrValidation, key)
		}
		return PlaybookVersion{}, err
	}
	versions, err := s.ListPlaybookVersions(ctx, key)
	if err != nil {
		return PlaybookVersion{}, err
	}
	next := 1
	for _, item := range versions {
		if item.Version >= next {
			next = item.Version + 1
		}
	}
	return s.CreatePlaybookVersion(ctx, PlaybookVersion{
		PlaybookKey: key, Version: next, Status: PlaybookDraft,
		Definition: doc, CreatedBy: defaultCreatedBy(actor),
	}, actor)
}

// UpdatePlaybookDraft replaces the definition of a draft version only.
func (s *Store) UpdatePlaybookDraft(ctx context.Context, key string, version, expectedRev int, raw []byte, actor Actor) (PlaybookVersion, error) {
	key = strings.TrimSpace(key)
	def, doc, err := parsePlaybookDocument(raw)
	if err != nil {
		return PlaybookVersion{}, err
	}
	if strings.TrimSpace(def.Key) != key {
		return PlaybookVersion{}, fmt.Errorf("%w: 剧本定义 key %q 与目标 playbook %q 不一致", ErrValidation, strings.TrimSpace(def.Key), key)
	}
	return s.UpdatePlaybookVersion(ctx, PlaybookVersion{
		PlaybookKey: key, Version: version, Status: PlaybookDraft, Definition: doc,
	}, expectedRev, actor)
}

// ValidatePlaybookDraft validates a stored version against profileKey without
// changing its status or revision.
func (s *Store) ValidatePlaybookDraft(ctx context.Context, key string, version int, profileKey string) (PlaybookValidation, error) {
	existing, err := s.GetPlaybookVersion(ctx, key, version)
	if err != nil {
		return PlaybookValidation{}, err
	}
	def, err := parseStoredPlaybookDocument(existing.Definition)
	if err != nil {
		return PlaybookValidation{}, fmt.Errorf("playbook %s@%d: %w", key, version, err)
	}
	return s.ValidatePlaybookDefinition(ctx, def, profileKey)
}

// ConfirmPlaybookDraft validates the draft against profileKey and promotes it
// to an immutable confirmed version.
func (s *Store) ConfirmPlaybookDraft(ctx context.Context, key string, version, expectedRev int, profileKey, confirmedBy string, actor Actor) (PlaybookVersion, error) {
	if strings.TrimSpace(confirmedBy) == "" {
		return PlaybookVersion{}, fmt.Errorf("%w: 确认版本必须记录 confirmed_by", ErrValidation)
	}
	existing, err := s.GetPlaybookVersion(ctx, key, version)
	if err != nil {
		return PlaybookVersion{}, err
	}
	if existing.Status == PlaybookConfirmed {
		return PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d 已确认", ErrImmutable, key, version)
	}
	if existing.Status != PlaybookDraft {
		return PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d 状态为 %s，不能确认", ErrImmutable, key, version, existing.Status)
	}
	def, err := parseStoredPlaybookDocument(existing.Definition)
	if err != nil {
		return PlaybookVersion{}, &PlaybookValidationError{Validation: PlaybookValidation{
			ProfileKey: strings.TrimSpace(profileKey),
			OK:         false,
			Issues: []PlaybookIssue{{
				Code:    "invalid_definition",
				Message: err.Error(),
			}},
		}}
	}
	validation, err := s.ValidatePlaybookDefinition(ctx, def, profileKey)
	if err != nil {
		return PlaybookVersion{}, err
	}
	if !validation.OK {
		return PlaybookVersion{}, &PlaybookValidationError{Validation: validation}
	}
	return s.ConfirmPlaybookVersion(ctx, key, version, expectedRev, confirmedBy, validation.Summary(), actor)
}

// ListAvailablePlaybooks returns the latest confirmed version of each playbook.
// Drafts are never listed. When profileKey is non-empty only playbooks that
// pass preflight against that profile are included.
func (s *Store) ListAvailablePlaybooks(ctx context.Context, profileKey string) ([]AvailablePlaybook, error) {
	profileKey = strings.TrimSpace(profileKey)
	if profileKey != "" {
		if _, err := s.GetProfile(ctx, profileKey); err != nil {
			if isNotFound(err) {
				return nil, fmt.Errorf("%w: profile %q 不存在；请先创建项目环境 profile", ErrNotFound, profileKey)
			}
			return nil, err
		}
	}
	playbooks, err := s.ListPlaybooks(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]AvailablePlaybook, 0, len(playbooks))
	for _, pb := range playbooks {
		latest, err := s.LatestConfirmedPlaybookVersion(ctx, pb.Key)
		if err != nil {
			if isNotFound(err) {
				continue
			}
			return nil, err
		}
		def, err := parseStoredPlaybookDocument(latest.Definition)
		if err != nil {
			return nil, fmt.Errorf("playbook %s@%d: %w", pb.Key, latest.Version, err)
		}
		if profileKey != "" {
			validation, err := s.ValidatePlaybookDefinition(ctx, def, profileKey)
			if err != nil {
				return nil, err
			}
			if !validation.OK {
				continue
			}
		}
		caps, gates, rollbacks := playbookMetadata(def)
		out = append(out, AvailablePlaybook{
			Key: pb.Key, Name: pb.Name, Description: pb.Description,
			Version: latest.Version, ContentHash: latest.ContentHash,
			ConfirmedAt: latest.ConfirmedAt, ConfirmedBy: latest.ConfirmedBy,
			Capabilities: caps, Gates: gates, RollbackSteps: rollbacks,
		})
	}
	return out, nil
}

func playbookMetadata(def PlaybookDefinition) ([]string, []string, []string) {
	seen := map[string]bool{}
	caps := make([]string, 0)
	addCap := func(key string, version int) {
		key = strings.TrimSpace(key)
		if key == "" || version <= 0 {
			return
		}
		identity := capabilityIdentity(key, version)
		if seen[identity] {
			return
		}
		seen[identity] = true
		caps = append(caps, identity)
	}
	gates := make([]string, 0)
	rollbacks := make([]string, 0)
	for _, step := range def.Steps {
		addCap(step.Capability, step.Version)
		if step.Gate != nil && strings.TrimSpace(step.ID) != "" {
			gates = append(gates, strings.TrimSpace(step.ID))
		}
	}
	if def.OnFailure != nil {
		for _, step := range def.OnFailure.Steps {
			addCap(step.Capability, step.Version)
			if strings.TrimSpace(step.ID) != "" {
				rollbacks = append(rollbacks, strings.TrimSpace(step.ID))
			}
		}
	}
	return caps, gates, rollbacks
}

// ResolvePlaybookVersion returns the requested confirmed version, or the latest
// confirmed version when version <= 0. Drafts are rejected with remediation.
func (s *Store) ResolvePlaybookVersion(ctx context.Context, key string, version int) (PlaybookVersion, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return PlaybookVersion{}, fmt.Errorf("%w: 必须指定 playbook key", ErrValidation)
	}
	if version <= 0 {
		pv, err := s.LatestConfirmedPlaybookVersion(ctx, key)
		if err != nil {
			if isNotFound(err) {
				return PlaybookVersion{}, fmt.Errorf("%w: 剧本 %s 没有已确认版本；请先校验并确认草稿", ErrValidation, key)
			}
			return PlaybookVersion{}, err
		}
		return pv, nil
	}
	pv, err := s.GetPlaybookVersion(ctx, key, version)
	if err != nil {
		if isNotFound(err) {
			return PlaybookVersion{}, fmt.Errorf("%w: 剧本 %s@%d 不存在；请检查版本号或先确认草稿", ErrValidation, key, version)
		}
		return PlaybookVersion{}, err
	}
	if pv.Status != PlaybookConfirmed {
		return PlaybookVersion{}, fmt.Errorf("%w: 剧本 %s@%d 状态为 %s，尚未确认，不能启动；请先校验并确认草稿",
			ErrValidation, key, version, pv.Status)
	}
	return pv, nil
}

func nonNilStrings(items []string) []string {
	if items == nil {
		return []string{}
	}
	return items
}
