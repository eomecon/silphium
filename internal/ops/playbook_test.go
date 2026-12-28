package ops

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixturePlaybookRaw(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("../../testdata/ops/playbooks", name))
	if err != nil {
		t.Fatalf("read fixture playbook %s: %v", name, err)
	}
	return raw
}

func mutatePlaybookFixture(t *testing.T, name string, mutate func(doc map[string]any)) []byte {
	t.Helper()
	raw := fixturePlaybookRaw(t, name)
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal fixture %s: %v", name, err)
	}
	mutate(doc)
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatalf("marshal fixture %s: %v", name, err)
	}
	return out
}

func findFixtureStep(doc map[string]any, id string) map[string]any {
	steps, _ := doc["steps"].([]any)
	for _, item := range steps {
		step, _ := item.(map[string]any)
		if step != nil && step["id"] == id {
			return step
		}
	}
	return nil
}

func awsFixtureBindings() []Binding {
	return []Binding{
		{Capability: "aws.identity.caller", CapabilityVersion: 1, Adapter: "aws-cli.identity.caller", AdapterVersion: 1},
		{Capability: "aws.s3.list_buckets", CapabilityVersion: 1, Adapter: "aws-cli.s3.list_buckets", AdapterVersion: 1},
		{Capability: "aws.ecs.describe_service", CapabilityVersion: 1, Adapter: "aws-cli.ecs.describe_service", AdapterVersion: 1},
		{Capability: "aws.ecs.update_service", CapabilityVersion: 1, Adapter: "aws-cli.ecs.update_service", AdapterVersion: 1},
	}
}

func setupAWSPlaybookEnv(t *testing.T, policy map[string]any) (*opsTestEnv, Actor, Profile) {
	t.Helper()
	env := openOpsTestEnv(t)
	actor := Actor{SessionID: "session-pb-dsl", TurnID: "turn-pb-dsl", BotKey: "ops-bot"}
	pkg := loadFixtureOpsPackage(t)
	if _, err := env.ops.RegisterPackage(env.ctx, pkg, actor); err != nil {
		t.Fatalf("RegisterPackage: %v", err)
	}
	profile, err := env.ops.CreateProfile(env.ctx, Profile{
		Key: env.prefix + "dev", Project: "demo", Env: "dev",
		CreatedBy: "alice", Bindings: awsFixtureBindings(), Policy: policy,
		SecretRefs: map[string]string{"aws_profile": "env://AWS_PROFILE"},
	}, actor)
	if err != nil {
		t.Fatalf("CreateProfile dev: %v", err)
	}
	return env, actor, profile
}

func hasIssueCode(validation PlaybookValidation, code string) bool {
	for _, issue := range validation.Issues {
		if issue.Code == code {
			return true
		}
	}
	return false
}

func issueWithCodeAndStep(validation PlaybookValidation, code, stepID string) bool {
	for _, issue := range validation.Issues {
		if issue.Code == code && issue.StepID == stepID {
			return true
		}
	}
	return false
}

func TestParsePlaybookDefinitionFixturesAndStrictness(t *testing.T) {
	preflight, err := ParsePlaybookDefinition(fixturePlaybookRaw(t, "aws-account-preflight.json"))
	if err != nil {
		t.Fatalf("parse preflight fixture: %v", err)
	}
	if preflight.Key != "aws-account-preflight" || len(preflight.Steps) != 2 || preflight.Steps[1].DependsOn[0] != "caller" {
		t.Fatalf("unexpected preflight definition: %+v", preflight)
	}
	if preflight.Inputs["type"] != "object" {
		t.Fatalf("preflight inputs 应保留 JSON Schema: %+v", preflight.Inputs)
	}

	guarded, err := ParsePlaybookDefinition(fixturePlaybookRaw(t, "aws-ecs-guarded-scale.json"))
	if err != nil {
		t.Fatalf("parse guarded scale fixture: %v", err)
	}
	if len(guarded.Steps) != 3 || guarded.Steps[1].Gate == nil || guarded.OnFailure == nil || len(guarded.OnFailure.Steps) != 1 {
		t.Fatalf("unexpected guarded scale definition: %+v", guarded)
	}
	if guarded.OnFailure.Steps[0].ID != "rollback" || guarded.OnFailure.TriggerSteps[0] != "verify" {
		t.Fatalf("unexpected on_failure: %+v", guarded.OnFailure)
	}

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "unknown top-level field",
			raw:  `{"api_version":"ops.silphium/v1","key":"x","name":"X","steps":[],"bogus":true}`,
			want: "unknown field",
		},
		{
			name: "unknown step field",
			raw:  `{"api_version":"ops.silphium/v1","key":"x","name":"X","steps":[{"id":"a","capability":"c","version":1,"shell":"rm -rf /"}]}`,
			want: "unknown field",
		},
		{
			name: "wrong api version",
			raw:  `{"api_version":"ops.silphium/v2","key":"x","name":"X","steps":[]}`,
			want: "api_version",
		},
		{
			name: "missing key",
			raw:  `{"api_version":"ops.silphium/v1","name":"X","steps":[]}`,
			want: "key",
		},
		{
			name: "trailing content",
			raw:  `{"api_version":"ops.silphium/v1","key":"x","name":"X","steps":[]} {"extra":1}`,
			want: "多余内容",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParsePlaybookDefinition([]byte(tc.raw))
			if err == nil {
				t.Fatal("expected parse error")
			}
			if !errors.Is(err, ErrValidation) {
				t.Fatalf("parse error 应包装 ErrValidation: %v", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("parse error = %v, want mention %q", err, tc.want)
			}
		})
	}
}

func TestScenario4DraftValidateConfirmImmutable(t *testing.T) {
	env, actor, profile := setupAWSPlaybookEnv(t, nil)

	raw := fixturePlaybookRaw(t, "aws-ecs-guarded-scale.json")
	draft, err := env.ops.CreatePlaybookDraft(env.ctx, raw, actor)
	if err != nil {
		t.Fatalf("CreatePlaybookDraft: %v", err)
	}
	if draft.PlaybookKey != "aws-ecs-guarded-scale" || draft.Version != 1 || draft.Status != PlaybookDraft || draft.Rev != 1 {
		t.Fatalf("unexpected draft: %+v", draft)
	}
	if draft.ContentHash == "" || draft.CreatedBy != "ops-bot" {
		t.Fatalf("draft 缺少 hash 或 created_by: %+v", draft)
	}
	pb, err := env.ops.GetPlaybook(env.ctx, "aws-ecs-guarded-scale")
	if err != nil {
		t.Fatalf("GetPlaybook: %v", err)
	}
	if pb.Name != "AWS ECS 服务受保护扩缩容" || pb.Description == "" {
		t.Fatalf("playbook metadata 未写入: %+v", pb)
	}

	validation, err := env.ops.ValidatePlaybookDraft(env.ctx, "aws-ecs-guarded-scale", 1, profile.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDraft: %v", err)
	}
	if !validation.OK || len(validation.Issues) != 0 {
		t.Fatalf("guarded scale 校验应通过: %+v", validation)
	}
	wantCaps := []string{"aws.ecs.describe_service@1", "aws.ecs.update_service@1"}
	if strings.Join(validation.Capabilities, ",") != strings.Join(wantCaps, ",") {
		t.Fatalf("capabilities = %v, want %v", validation.Capabilities, wantCaps)
	}
	if strings.Join(validation.Gates, ",") != "scale" {
		t.Fatalf("gates = %v, want [scale]", validation.Gates)
	}
	if strings.Join(validation.RollbackSteps, ",") != "rollback" {
		t.Fatalf("rollback_steps = %v, want [rollback]", validation.RollbackSteps)
	}

	// Validation is read-only: draft must keep its status and revision.
	stillDraft, err := env.ops.GetPlaybookVersion(env.ctx, "aws-ecs-guarded-scale", 1)
	if err != nil {
		t.Fatalf("GetPlaybookVersion: %v", err)
	}
	if stillDraft.Status != PlaybookDraft || stillDraft.Rev != draft.Rev || stillDraft.ValidationSummary != nil {
		t.Fatalf("校验不应改变草稿状态: %+v", stillDraft)
	}

	if _, err := env.ops.ConfirmPlaybookDraft(env.ctx, "aws-ecs-guarded-scale", 1, draft.Rev, profile.Key, "", actor); !errors.Is(err, ErrValidation) {
		t.Fatalf("缺少 confirmed_by 应返回 ErrValidation，got %v", err)
	}
	if _, err := env.ops.ConfirmPlaybookDraft(env.ctx, "aws-ecs-guarded-scale", 1, draft.Rev+9, profile.Key, "alice", actor); !errors.Is(err, ErrConflict) {
		t.Fatalf("错误 rev 确认应返回 ErrConflict，got %v", err)
	}
	confirmed, err := env.ops.ConfirmPlaybookDraft(env.ctx, "aws-ecs-guarded-scale", 1, draft.Rev, profile.Key, "alice", actor)
	if err != nil {
		t.Fatalf("ConfirmPlaybookDraft: %v", err)
	}
	if confirmed.Status != PlaybookConfirmed || confirmed.ConfirmedBy != "alice" || confirmed.ConfirmedAt == nil || confirmed.Rev != draft.Rev+1 {
		t.Fatalf("unexpected confirmed version: %+v", confirmed)
	}
	if confirmed.ContentHash != draft.ContentHash {
		t.Fatalf("确认不应改变 content_hash: %s vs %s", confirmed.ContentHash, draft.ContentHash)
	}
	if confirmed.ValidationSummary["ok"] != true || confirmed.ValidationSummary["profile_key"] != profile.Key {
		t.Fatalf("确认未记录校验摘要: %+v", confirmed.ValidationSummary)
	}

	if _, err := env.ops.UpdatePlaybookDraft(env.ctx, "aws-ecs-guarded-scale", 1, confirmed.Rev, raw, actor); !errors.Is(err, ErrImmutable) {
		t.Fatalf("更新已确认版本应返回 ErrImmutable，got %v", err)
	}
	if _, err := env.ops.ConfirmPlaybookDraft(env.ctx, "aws-ecs-guarded-scale", 1, confirmed.Rev, profile.Key, "alice", actor); !errors.Is(err, ErrImmutable) {
		t.Fatalf("重复确认应返回 ErrImmutable，got %v", err)
	}
	if got := countEvents(t, env, EventFilter{Kind: EventPlaybookVersionConfirmed}); len(got) != 1 {
		t.Fatalf("confirmed 事件数量 = %d, want 1", len(got))
	}
	confirmEvents := countEvents(t, env, EventFilter{Kind: EventPlaybookVersionConfirmed})
	if len(confirmEvents) != 1 || confirmEvents[0].PlaybookKey != "aws-ecs-guarded-scale" ||
		confirmEvents[0].PlaybookVersion != 1 || confirmEvents[0].Reason != "确认剧本版本" {
		t.Fatalf("confirmed 事件审计字段错误: %+v", confirmEvents)
	}

	// Read-only preflight fixture confirms with empty gate/rollback lists.
	preflightDraft, err := env.ops.CreatePlaybookDraft(env.ctx, fixturePlaybookRaw(t, "aws-account-preflight.json"), actor)
	if err != nil {
		t.Fatalf("CreatePlaybookDraft preflight: %v", err)
	}
	preflightValidation, err := env.ops.ValidatePlaybookDraft(env.ctx, "aws-account-preflight", preflightDraft.Version, profile.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDraft preflight: %v", err)
	}
	if !preflightValidation.OK || len(preflightValidation.Gates) != 0 || len(preflightValidation.RollbackSteps) != 0 {
		t.Fatalf("preflight 校验结果错误: %+v", preflightValidation)
	}
	if strings.Join(preflightValidation.Capabilities, ",") != "aws.identity.caller@1,aws.s3.list_buckets@1" {
		t.Fatalf("preflight capabilities = %v", preflightValidation.Capabilities)
	}
	if _, err := env.ops.ConfirmPlaybookDraft(env.ctx, "aws-account-preflight", 1, preflightDraft.Rev, profile.Key, "alice", actor); err != nil {
		t.Fatalf("ConfirmPlaybookDraft preflight: %v", err)
	}
}

func TestScenario5MissingCapabilityStaysDraft(t *testing.T) {
	env, actor, profile := setupAWSPlaybookEnv(t, nil)
	raw := mutatePlaybookFixture(t, "aws-ecs-guarded-scale.json", func(doc map[string]any) {
		steps, _ := doc["steps"].([]any)
		doc["steps"] = append(steps, map[string]any{
			"id": "dns", "capability": "aws.route53.change_record", "version": 1,
		})
	})
	draft, err := env.ops.CreatePlaybookDraft(env.ctx, raw, actor)
	if err != nil {
		t.Fatalf("CreatePlaybookDraft: %v", err)
	}

	validation, err := env.ops.ValidatePlaybookDraft(env.ctx, "aws-ecs-guarded-scale", draft.Version, profile.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDraft: %v", err)
	}
	if validation.OK {
		t.Fatalf("引用未安装能力不应通过校验: %+v", validation)
	}
	foundMissing := false
	for _, issue := range validation.Issues {
		if issue.Code == "missing_capability" && strings.Contains(issue.Message, "aws.route53.change_record@1") {
			foundMissing = true
		}
	}
	if !foundMissing {
		t.Fatalf("校验应列出缺失能力 aws.route53.change_record@1: %+v", validation.Issues)
	}
	if !strings.Contains(validation.Issues[0].Message, "安装") && !strings.Contains(validation.Issues[len(validation.Issues)-1].Message, "安装") {
		t.Fatalf("缺失能力提示应说明如何补齐: %+v", validation.Issues)
	}

	_, err = env.ops.ConfirmPlaybookDraft(env.ctx, "aws-ecs-guarded-scale", draft.Version, draft.Rev, profile.Key, "alice", actor)
	var validationErr *PlaybookValidationError
	if !errors.As(err, &validationErr) || !errors.Is(err, ErrValidation) {
		t.Fatalf("缺失能力确认应返回 PlaybookValidationError/ErrValidation，got %v", err)
	}
	if validationErr.Validation.OK || !hasIssueCode(validationErr.Validation, "missing_capability") {
		t.Fatalf("确认失败返回的校验结果缺少 missing_capability: %+v", validationErr.Validation)
	}

	stored, err := env.ops.GetPlaybookVersion(env.ctx, "aws-ecs-guarded-scale", draft.Version)
	if err != nil {
		t.Fatalf("GetPlaybookVersion: %v", err)
	}
	if stored.Status != PlaybookDraft || stored.Rev != draft.Rev || stored.ConfirmedAt != nil {
		t.Fatalf("校验失败后草稿状态不应变化: %+v", stored)
	}
	if got := countEvents(t, env, EventFilter{Kind: EventPlaybookVersionConfirmed}); len(got) != 0 {
		t.Fatalf("校验失败不应产生 confirmed 事件: %+v", got)
	}

	// Scenario 12: unconfirmed drafts cannot be resolved, and start is rejected
	// without creating a run or executing steps.
	if _, err := env.ops.ResolvePlaybookVersion(env.ctx, "aws-ecs-guarded-scale", draft.Version); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "尚未确认") {
		t.Fatalf("解析草稿版本应提示尚未确认，got %v", err)
	}
	if _, err := env.ops.ResolvePlaybookVersion(env.ctx, "aws-ecs-guarded-scale", 0); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "没有已确认版本") {
		t.Fatalf("解析无确认版本应提示无法启动，got %v", err)
	}
	_, err = env.ops.CreateRun(env.ctx, Run{
		PlaybookKey: "aws-ecs-guarded-scale", PlaybookVersion: draft.Version,
		ProfileKey: profile.Key, IdempotencyKey: env.prefix + "idem-draft",
	}, actor)
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "只有已确认版本可以启动") {
		t.Fatalf("草稿启动应被拒绝并说明原因，got %v", err)
	}
	if got := countEvents(t, env, EventFilter{Kind: EventRunStarted}); len(got) != 0 {
		t.Fatalf("草稿启动不应创建 run: %+v", got)
	}
	if got := countEvents(t, env, EventFilter{Kind: EventStepCreated}); len(got) != 0 {
		t.Fatalf("草稿启动不应执行步骤: %+v", got)
	}
}

func TestPlaybookValidationDAGRetryAndGates(t *testing.T) {
	env, actor, profile := setupAWSPlaybookEnv(t, nil)
	readStep := func(id string, deps ...string) PlaybookStep {
		return PlaybookStep{ID: id, Capability: "aws.s3.list_buckets", Version: 1, DependsOn: deps}
	}
	base := func(steps []PlaybookStep, onFailure *PlaybookFailure) PlaybookDefinition {
		return PlaybookDefinition{
			APIVersion: PlaybookAPIVersion, Key: "validation-test", Name: "校验测试",
			Steps: steps, OnFailure: onFailure,
		}
	}

	// Cycle detection.
	cycleDef := base([]PlaybookStep{readStep("a", "b"), readStep("b", "a")}, nil)
	cycleResult, err := env.ops.ValidatePlaybookDefinition(env.ctx, cycleDef, profile.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDefinition cycle: %v", err)
	}
	if cycleResult.OK || !hasIssueCode(cycleResult, "dependency_cycle") {
		t.Fatalf("有环剧本应校验失败: %+v", cycleResult)
	}

	missingDep := base([]PlaybookStep{readStep("a", "ghost")}, nil)
	missingDepResult, err := env.ops.ValidatePlaybookDefinition(env.ctx, missingDep, profile.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDefinition missing dep: %v", err)
	}
	if missingDepResult.OK || !hasIssueCode(missingDepResult, "missing_dependency") {
		t.Fatalf("缺失依赖应校验失败: %+v", missingDepResult)
	}

	duplicate := base([]PlaybookStep{readStep("same")}, &PlaybookFailure{
		TriggerSteps: []string{"same"},
		Steps:        []PlaybookStep{readStep("same")},
	})
	duplicateResult, err := env.ops.ValidatePlaybookDefinition(env.ctx, duplicate, profile.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDefinition duplicate: %v", err)
	}
	if duplicateResult.OK || !hasIssueCode(duplicateResult, "duplicate_step") {
		t.Fatalf("重复 step id 应校验失败: %+v", duplicateResult)
	}

	// Legal retry: read + idempotent, up to 3 attempts.
	okRetry := base([]PlaybookStep{{
		ID: "check", Capability: "aws.s3.list_buckets", Version: 1,
		Retry: &PlaybookRetry{MaxAttempts: 3, BackoffMS: 100},
	}}, nil)
	okRetryResult, err := env.ops.ValidatePlaybookDefinition(env.ctx, okRetry, profile.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDefinition retry ok: %v", err)
	}
	if !okRetryResult.OK {
		t.Fatalf("只读幂等重试应通过: %+v", okRetryResult)
	}

	tooMany := base([]PlaybookStep{{
		ID: "check", Capability: "aws.s3.list_buckets", Version: 1,
		Retry: &PlaybookRetry{MaxAttempts: 4},
	}}, nil)
	tooManyResult, err := env.ops.ValidatePlaybookDefinition(env.ctx, tooMany, profile.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDefinition retry too many: %v", err)
	}
	if !hasIssueCode(tooManyResult, "invalid_retry") {
		t.Fatalf("max_attempts > 3 应返回 invalid_retry: %+v", tooManyResult)
	}

	writeRetry := base([]PlaybookStep{{
		ID: "scale", Capability: "aws.ecs.update_service", Version: 1,
		Retry: &PlaybookRetry{MaxAttempts: 2},
		Gate:  &PlaybookGate{Reason: "写入", RiskSummary: "扩容"},
	}}, nil)
	writeRetryResult, err := env.ops.ValidatePlaybookDefinition(env.ctx, writeRetry, profile.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDefinition write retry: %v", err)
	}
	if !hasIssueCode(writeRetryResult, "illegal_retry") {
		t.Fatalf("写步骤自动重试应返回 illegal_retry: %+v", writeRetryResult)
	}

	nonIdempotentCap, err := env.ops.RegisterCapability(env.ctx, Capability{
		Key: env.prefix + "read.once", Version: 1, Name: "非幂等读",
		Effect: EffectRead, Risk: "low", Idempotent: false, TimeoutSec: 10,
		InputSchema: map[string]any{"type": "object"}, CreatedBy: "alice",
	}, actor)
	if err != nil {
		t.Fatalf("RegisterCapability read.once: %v", err)
	}
	nonIdempotentRetry := base([]PlaybookStep{{
		ID: "once", Capability: nonIdempotentCap.Key, Version: 1,
		Retry: &PlaybookRetry{MaxAttempts: 2},
	}}, nil)
	nonIdempotentResult, err := env.ops.ValidatePlaybookDefinition(env.ctx, nonIdempotentRetry, profile.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDefinition non-idempotent retry: %v", err)
	}
	if !hasIssueCode(nonIdempotentResult, "illegal_retry") {
		t.Fatalf("非幂等读步骤自动重试应返回 illegal_retry: %+v", nonIdempotentResult)
	}

	missingGateFields := base([]PlaybookStep{{
		ID: "check", Capability: "aws.s3.list_buckets", Version: 1,
		Gate: &PlaybookGate{Reason: "只有原因"},
	}}, nil)
	missingGateFieldsResult, err := env.ops.ValidatePlaybookDefinition(env.ctx, missingGateFields, profile.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDefinition gate: %v", err)
	}
	if !hasIssueCode(missingGateFieldsResult, "invalid_gate") {
		t.Fatalf("gate 缺少 risk_summary 应返回 invalid_gate: %+v", missingGateFieldsResult)
	}
}

func TestPlaybookProdGuards(t *testing.T) {
	env, actor, devProfile := setupAWSPlaybookEnv(t, nil)
	def, err := ParsePlaybookDefinition(fixturePlaybookRaw(t, "aws-ecs-guarded-scale.json"))
	if err != nil {
		t.Fatalf("ParsePlaybookDefinition: %v", err)
	}

	unprotected, err := env.ops.CreateProfile(env.ctx, Profile{
		Key: env.prefix + "prod-unprotected", Project: "demo", Env: "prod",
		CreatedBy: "alice", Bindings: awsFixtureBindings(),
		Policy: map[string]any{"allow_write": false},
	}, actor)
	if err != nil {
		t.Fatalf("CreateProfile prod-unprotected: %v", err)
	}
	unprotectedResult, err := env.ops.ValidatePlaybookDefinition(env.ctx, def, unprotected.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDefinition prod-unprotected: %v", err)
	}
	if unprotectedResult.OK || !hasIssueCode(unprotectedResult, "missing_write_policy") || !hasIssueCode(unprotectedResult, "missing_docker") {
		t.Fatalf("生产写缺少 policy/docker 保护应校验失败: %+v", unprotectedResult)
	}
	if hasIssueCode(unprotectedResult, "missing_gate") {
		t.Fatalf("fixture 的 scale 已声明 gate，不应报 missing_gate: %+v", unprotectedResult.Issues)
	}

	protected, err := env.ops.CreateProfile(env.ctx, Profile{
		Key: env.prefix + "prod-protected", Project: "demo", Env: "prod",
		CreatedBy: "alice", Bindings: awsFixtureBindings(),
		Policy: map[string]any{"allow_write": true, "sandbox": "docker"},
	}, actor)
	if err != nil {
		t.Fatalf("CreateProfile prod-protected: %v", err)
	}
	protectedResult, err := env.ops.ValidatePlaybookDefinition(env.ctx, def, protected.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDefinition prod-protected: %v", err)
	}
	if !protectedResult.OK {
		t.Fatalf("生产写具备 gate/policy/docker 应通过: %+v", protectedResult)
	}

	noGateRaw := mutatePlaybookFixture(t, "aws-ecs-guarded-scale.json", func(doc map[string]any) {
		delete(findFixtureStep(doc, "scale"), "gate")
	})
	noGateDef, err := ParsePlaybookDefinition(noGateRaw)
	if err != nil {
		t.Fatalf("ParsePlaybookDefinition no gate: %v", err)
	}
	noGateResult, err := env.ops.ValidatePlaybookDefinition(env.ctx, noGateDef, protected.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDefinition no gate: %v", err)
	}
	if noGateResult.OK || !issueWithCodeAndStep(noGateResult, "missing_gate", "scale") {
		t.Fatalf("生产写缺 gate 应失败并指出 scale: %+v", noGateResult)
	}
	if !issueWithCodeAndStep(noGateResult, "missing_gate", "rollback") {
		t.Fatalf("回滚步骤缺少触发链 gate 授权也应失败: %+v", noGateResult)
	}

	uncoveredRaw := mutatePlaybookFixture(t, "aws-ecs-guarded-scale.json", func(doc map[string]any) {
		gate, _ := findFixtureStep(doc, "scale")["gate"].(map[string]any)
		gate["risk_summary"] = "仅调整期望副本数。"
	})
	uncoveredDef, err := ParsePlaybookDefinition(uncoveredRaw)
	if err != nil {
		t.Fatalf("ParsePlaybookDefinition uncovered: %v", err)
	}
	uncoveredResult, err := env.ops.ValidatePlaybookDefinition(env.ctx, uncoveredDef, protected.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDefinition uncovered: %v", err)
	}
	if uncoveredResult.OK || !issueWithCodeAndStep(uncoveredResult, "rollback_not_covered", "rollback") {
		t.Fatalf("gate 风险说明未覆盖回滚步骤应校验失败: %+v", uncoveredResult)
	}

	partialProfile, err := env.ops.CreateProfile(env.ctx, Profile{
		Key: env.prefix + "dev-partial", Project: "demo", Env: "dev",
		CreatedBy: "alice", Bindings: []Binding{
			{Capability: "aws.identity.caller", CapabilityVersion: 1, Adapter: "aws-cli.identity.caller", AdapterVersion: 1},
			{Capability: "aws.s3.list_buckets", CapabilityVersion: 1, Adapter: "aws-cli.s3.list_buckets", AdapterVersion: 1},
		},
	}, actor)
	if err != nil {
		t.Fatalf("CreateProfile dev-partial: %v", err)
	}
	partialResult, err := env.ops.ValidatePlaybookDefinition(env.ctx, def, partialProfile.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDefinition partial: %v", err)
	}
	if partialResult.OK || !hasIssueCode(partialResult, "missing_binding") || hasIssueCode(partialResult, "missing_capability") {
		t.Fatalf("profile 缺少绑定时应只报 missing_binding: %+v", partialResult)
	}

	missingProfileResult, err := env.ops.ValidatePlaybookDefinition(env.ctx, def, env.prefix+"does-not-exist")
	if err != nil {
		t.Fatalf("ValidatePlaybookDefinition missing profile: %v", err)
	}
	if missingProfileResult.OK || !hasIssueCode(missingProfileResult, "missing_profile") {
		t.Fatalf("profile 不存在应报 missing_profile: %+v", missingProfileResult)
	}

	// Confirm against an unsafe prod profile fails and keeps the draft; against
	// the protected profile it succeeds.
	draft, err := env.ops.CreatePlaybookDraft(env.ctx, fixturePlaybookRaw(t, "aws-ecs-guarded-scale.json"), actor)
	if err != nil {
		t.Fatalf("CreatePlaybookDraft: %v", err)
	}
	if _, err := env.ops.ConfirmPlaybookDraft(env.ctx, "aws-ecs-guarded-scale", draft.Version, draft.Rev, unprotected.Key, "alice", actor); !errors.Is(err, ErrValidation) {
		t.Fatalf("不安全生产 profile 确认应失败: %v", err)
	}
	stored, err := env.ops.GetPlaybookVersion(env.ctx, "aws-ecs-guarded-scale", draft.Version)
	if err != nil {
		t.Fatalf("GetPlaybookVersion: %v", err)
	}
	if stored.Status != PlaybookDraft {
		t.Fatalf("确认失败后应保持 draft: %+v", stored)
	}
	confirmed, err := env.ops.ConfirmPlaybookDraft(env.ctx, "aws-ecs-guarded-scale", draft.Version, draft.Rev, protected.Key, "alice", actor)
	if err != nil {
		t.Fatalf("安全生产 profile 确认应成功: %v", err)
	}
	if confirmed.Status != PlaybookConfirmed {
		t.Fatalf("确认后状态错误: %+v", confirmed)
	}

	// Dev profile still validates the same confirmed definition.
	devResult, err := env.ops.ValidatePlaybookDefinition(env.ctx, def, devProfile.Key)
	if err != nil {
		t.Fatalf("ValidatePlaybookDefinition dev: %v", err)
	}
	if !devResult.OK {
		t.Fatalf("dev profile 应通过: %+v", devResult)
	}
}

func TestScenarios6And19AvailableListingAndVersionedModification(t *testing.T) {
	env, actor, devProfile := setupAWSPlaybookEnv(t, nil)

	guardedDraft, err := env.ops.CreatePlaybookDraft(env.ctx, fixturePlaybookRaw(t, "aws-ecs-guarded-scale.json"), actor)
	if err != nil {
		t.Fatalf("CreatePlaybookDraft guarded: %v", err)
	}
	if _, err := env.ops.DraftNextPlaybookVersion(env.ctx, "aws-ecs-guarded-scale", fixturePlaybookRaw(t, "aws-ecs-guarded-scale.json"), actor); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "已确认版本") {
		t.Fatalf("没有确认版本时不应创建新版本: %v", err)
	}
	available, err := env.ops.ListAvailablePlaybooks(env.ctx, devProfile.Key)
	if err != nil {
		t.Fatalf("ListAvailablePlaybooks: %v", err)
	}
	if len(available) != 0 {
		t.Fatalf("草稿不应出现在可启动列表: %+v", available)
	}

	preflightDraft, err := env.ops.CreatePlaybookDraft(env.ctx, fixturePlaybookRaw(t, "aws-account-preflight.json"), actor)
	if err != nil {
		t.Fatalf("CreatePlaybookDraft preflight: %v", err)
	}
	preflightConfirmed, err := env.ops.ConfirmPlaybookDraft(env.ctx, "aws-account-preflight", preflightDraft.Version, preflightDraft.Rev, devProfile.Key, "alice", actor)
	if err != nil {
		t.Fatalf("ConfirmPlaybookDraft preflight: %v", err)
	}
	available, err = env.ops.ListAvailablePlaybooks(env.ctx, devProfile.Key)
	if err != nil {
		t.Fatalf("ListAvailablePlaybooks after preflight: %v", err)
	}
	if len(available) != 1 || available[0].Key != "aws-account-preflight" || available[0].Version != 1 {
		t.Fatalf("应只列出已确认的 preflight: %+v", available)
	}
	if available[0].ContentHash != preflightConfirmed.ContentHash || available[0].ConfirmedBy != "alice" || available[0].ConfirmedAt == nil {
		t.Fatalf("available 条目缺少确认信息: %+v", available[0])
	}
	if strings.Join(available[0].Capabilities, ",") != "aws.identity.caller@1,aws.s3.list_buckets@1" {
		t.Fatalf("available capabilities = %v", available[0].Capabilities)
	}

	guardedV1, err := env.ops.ConfirmPlaybookDraft(env.ctx, "aws-ecs-guarded-scale", guardedDraft.Version, guardedDraft.Rev, devProfile.Key, "alice", actor)
	if err != nil {
		t.Fatalf("ConfirmPlaybookDraft guarded v1: %v", err)
	}
	available, err = env.ops.ListAvailablePlaybooks(env.ctx, devProfile.Key)
	if err != nil {
		t.Fatalf("ListAvailablePlaybooks after guarded: %v", err)
	}
	if len(available) != 2 {
		t.Fatalf("应列出两个已确认剧本: %+v", available)
	}
	if available[0].Key != "aws-account-preflight" || available[1].Key != "aws-ecs-guarded-scale" {
		t.Fatalf("available 排序错误: %+v", available)
	}
	guardedListed := available[1]
	if guardedListed.Version != 1 || guardedListed.ContentHash != guardedV1.ContentHash ||
		strings.Join(guardedListed.Capabilities, ",") != "aws.ecs.describe_service@1,aws.ecs.update_service@1" ||
		strings.Join(guardedListed.Gates, ",") != "scale" ||
		strings.Join(guardedListed.RollbackSteps, ",") != "rollback" {
		t.Fatalf("guarded available 元数据错误: %+v", guardedListed)
	}

	// A prod profile without write protections only sees the read-only playbook.
	prodProfile, err := env.ops.CreateProfile(env.ctx, Profile{
		Key: env.prefix + "prod-list", Project: "demo", Env: "prod",
		CreatedBy: "alice", Bindings: awsFixtureBindings(),
	}, actor)
	if err != nil {
		t.Fatalf("CreateProfile prod-list: %v", err)
	}
	prodAvailable, err := env.ops.ListAvailablePlaybooks(env.ctx, prodProfile.Key)
	if err != nil {
		t.Fatalf("ListAvailablePlaybooks prod: %v", err)
	}
	if len(prodAvailable) != 1 || prodAvailable[0].Key != "aws-account-preflight" {
		t.Fatalf("prod 无写保护时不应列出 guarded scale: %+v", prodAvailable)
	}

	// Old run pins v1.
	oldRun, err := env.ops.CreateRun(env.ctx, Run{
		PlaybookKey: "aws-ecs-guarded-scale", PlaybookVersion: guardedV1.Version,
		ProfileKey: devProfile.Key, ProfileSnapshot: map[string]any{"env": "dev", "profile_rev": devProfile.Rev},
		Params:         map[string]any{"cluster": "dev", "service": "api", "desired_count": 2},
		IdempotencyKey: env.prefix + "idem-v1", TargetKey: env.prefix + "target",
	}, actor)
	if err != nil {
		t.Fatalf("CreateRun v1: %v", err)
	}
	if oldRun.PlaybookVersion != 1 {
		t.Fatalf("old run 未固定 v1: %+v", oldRun)
	}

	// Scenario 19: modifying the confirmed playbook creates v2 draft without
	// touching v1; confirming v2 makes it latest while the old run stays on v1.
	modifiedRaw := mutatePlaybookFixture(t, "aws-ecs-guarded-scale.json", func(doc map[string]any) {
		doc["description"] = "v2：验证步骤允许只读重试。"
		verify := findFixtureStep(doc, "verify")
		verify["retry"] = map[string]any{"max_attempts": 2, "backoff_ms": 50}
	})
	v2Draft, err := env.ops.DraftNextPlaybookVersion(env.ctx, "aws-ecs-guarded-scale", modifiedRaw, actor)
	if err != nil {
		t.Fatalf("DraftNextPlaybookVersion: %v", err)
	}
	if v2Draft.Version != 2 || v2Draft.Status != PlaybookDraft || v2Draft.Rev != 1 {
		t.Fatalf("新版本草稿错误: %+v", v2Draft)
	}
	if v2Draft.ContentHash == guardedV1.ContentHash {
		t.Fatalf("新版本内容 hash 不应与 v1 相同")
	}
	v1AfterDraft, err := env.ops.GetPlaybookVersion(env.ctx, "aws-ecs-guarded-scale", 1)
	if err != nil {
		t.Fatalf("GetPlaybookVersion v1: %v", err)
	}
	if v1AfterDraft.Status != PlaybookConfirmed || v1AfterDraft.ContentHash != guardedV1.ContentHash || v1AfterDraft.Rev != guardedV1.Rev {
		t.Fatalf("创建 v2 草稿不应改动 v1: %+v", v1AfterDraft)
	}
	availableBeforeConfirm, err := env.ops.ListAvailablePlaybooks(env.ctx, devProfile.Key)
	if err != nil {
		t.Fatalf("ListAvailablePlaybooks before v2 confirm: %v", err)
	}
	if availableBeforeConfirm[1].Version != 1 {
		t.Fatalf("v2 未确认前可启动列表仍应指向 v1: %+v", availableBeforeConfirm[1])
	}
	latestBeforeConfirm, err := env.ops.ResolvePlaybookVersion(env.ctx, "aws-ecs-guarded-scale", 0)
	if err != nil {
		t.Fatalf("ResolvePlaybookVersion latest v1: %v", err)
	}
	if latestBeforeConfirm.Version != 1 {
		t.Fatalf("最新确认版本应为 v1: %+v", latestBeforeConfirm)
	}

	v2Confirmed, err := env.ops.ConfirmPlaybookDraft(env.ctx, "aws-ecs-guarded-scale", v2Draft.Version, v2Draft.Rev, devProfile.Key, "bob", actor)
	if err != nil {
		t.Fatalf("ConfirmPlaybookDraft v2: %v", err)
	}
	if v2Confirmed.Version != 2 || v2Confirmed.Status != PlaybookConfirmed || v2Confirmed.ConfirmedBy != "bob" ||
		v2Confirmed.ContentHash != v2Draft.ContentHash {
		t.Fatalf("v2 确认结果错误: %+v", v2Confirmed)
	}
	availableAfterConfirm, err := env.ops.ListAvailablePlaybooks(env.ctx, devProfile.Key)
	if err != nil {
		t.Fatalf("ListAvailablePlaybooks after v2 confirm: %v", err)
	}
	if availableAfterConfirm[1].Version != 2 || availableAfterConfirm[1].ContentHash != v2Confirmed.ContentHash {
		t.Fatalf("确认 v2 后 latest confirmed 应变为 v2: %+v", availableAfterConfirm[1])
	}
	latestAfterConfirm, err := env.ops.ResolvePlaybookVersion(env.ctx, "aws-ecs-guarded-scale", 0)
	if err != nil {
		t.Fatalf("ResolvePlaybookVersion latest v2: %v", err)
	}
	if latestAfterConfirm.Version != 2 {
		t.Fatalf("最新确认版本应为 v2: %+v", latestAfterConfirm)
	}
	pinnedV1, err := env.ops.ResolvePlaybookVersion(env.ctx, "aws-ecs-guarded-scale", 1)
	if err != nil {
		t.Fatalf("ResolvePlaybookVersion pinned v1: %v", err)
	}
	if pinnedV1.ContentHash != guardedV1.ContentHash || pinnedV1.Status != PlaybookConfirmed {
		t.Fatalf("v1 不应被 v2 改动: %+v", pinnedV1)
	}
	oldRunAfter, err := env.ops.GetRun(env.ctx, oldRun.ID)
	if err != nil {
		t.Fatalf("GetRun old: %v", err)
	}
	if oldRunAfter.PlaybookVersion != 1 {
		t.Fatalf("旧运行应继续固定 v1: %+v", oldRunAfter)
	}
	if oldRunAfter.ProfileSnapshot["env"] != "dev" {
		t.Fatalf("旧运行 profile 快照不应变化: %+v", oldRunAfter.ProfileSnapshot)
	}

	newRun, err := env.ops.CreateRun(env.ctx, Run{
		PlaybookKey: latestAfterConfirm.PlaybookKey, PlaybookVersion: latestAfterConfirm.Version,
		ProfileKey: devProfile.Key, ProfileSnapshot: map[string]any{"env": "dev"},
		Params:         map[string]any{"cluster": "dev", "service": "api", "desired_count": 3},
		IdempotencyKey: env.prefix + "idem-v2", TargetKey: env.prefix + "target-v2",
	}, actor)
	if err != nil {
		t.Fatalf("CreateRun v2: %v", err)
	}
	if newRun.PlaybookVersion != 2 {
		t.Fatalf("后续启动应使用最新确认版本 v2: %+v", newRun)
	}
	oldRunAgain, err := env.ops.GetRun(env.ctx, oldRun.ID)
	if err != nil {
		t.Fatalf("GetRun old again: %v", err)
	}
	if oldRunAgain.PlaybookVersion != 1 {
		t.Fatalf("新运行不应影响旧运行版本: %+v", oldRunAgain)
	}
	if got := countEvents(t, env, EventFilter{Kind: EventPlaybookVersionConfirmed}); len(got) != 3 {
		t.Fatalf("confirmed 事件数量 = %d, want 3", len(got))
	}
}
