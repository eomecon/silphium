package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func t6DefaultOpts() EngineOptions {
	return EngineOptions{
		LockTTL:           2 * time.Second,
		HeartbeatInterval: 300 * time.Millisecond,
		GatePollInterval:  20 * time.Millisecond,
	}
}

func t6Engine(t *testing.T, env *opsTestEnv, exOpts ExecutorOptions, opts EngineOptions) *Engine {
	t.Helper()
	if exOpts.WorkRoot == "" {
		exOpts.WorkRoot = t.TempDir()
	}
	if opts.LockTTL == 0 {
		opts = t6DefaultOpts()
	}
	ex := NewExecutor(env.ops, exOpts)
	eng := NewEngine(env.ops, ex, opts)
	if _, err := eng.Init(env.ctx); err != nil {
		t.Fatalf("Engine.Init: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = eng.Shutdown(ctx)
	})
	return eng
}

func t6Wait(t *testing.T, desc string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", desc)
}

func t6WaitStatus(t *testing.T, env *opsTestEnv, runID, status string, timeout time.Duration) Run {
	t.Helper()
	var out Run
	t6Wait(t, fmt.Sprintf("run %s 状态 %s", runID, status), timeout, func() bool {
		run, err := env.ops.GetRun(env.ctx, runID)
		if err != nil {
			return false
		}
		out = run
		return run.Status == status
	})
	return out
}

func t6WaitTerminal(t *testing.T, env *opsTestEnv, runID string) Run {
	t.Helper()
	var out Run
	t6Wait(t, fmt.Sprintf("run %s 终态", runID), 8*time.Second, func() bool {
		run, err := env.ops.GetRun(env.ctx, runID)
		if err != nil {
			return false
		}
		out = run
		return isTerminalRunStatus(run.Status)
	})
	return out
}

func t6RunCount(t *testing.T, env *opsTestEnv) int {
	t.Helper()
	runs, err := env.ops.ListRuns(env.ctx, RunFilter{Limit: 500})
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	return len(runs)
}

func t6CountLines(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0
		}
		t.Fatalf("read %s: %v", path, err)
	}
	return strings.Count(string(data), "\n")
}

func t6FileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func t6FakeDocker(t *testing.T, logPath string) string {
	t.Helper()
	return t5WriteScript(t, "docker", fmt.Sprintf(`
if [ "$1" = "info" ]; then
  printf 'fake-docker-27\n'
  exit 0
fi
if [ "$1" = "run" ]; then
  printf 'run\n' >> "%s"
  printf '{"ok":true,"sandbox":"docker"}\n'
  exit 0
fi
exit 2
`, logPath))
}

func t6SetupProdWrite(t *testing.T, env *opsTestEnv, actor Actor, suffix string) (Profile, PlaybookVersion) {
	t.Helper()
	cap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + suffix + ".deploy",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"target": map[string]any{"type": "string"}},
			"required":   []any{"target"},
		},
		Effect: EffectWrite, Idempotent: false, Risk: "high",
	})
	adapter := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + suffix + ".deploy.cli", Capability: cap.Key, Kind: AdapterKindCLI,
		Command: "aws", ArgsTemplate: []string{"deploy", "--target", "{{input.target}}"},
		Image: "demo/aws-cli:1", TimeoutSec: 5,
	})
	profile := t5CreateProfile(t, env, actor, suffix+"-profile", "prod",
		[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
		nil, nil, map[string]any{"allow_write": true, "sandbox": "docker"})
	doc := map[string]any{
		"api_version": "ops.silphium/v1",
		"key":         env.prefix + suffix + "-pb",
		"name":        suffix + "-pb",
		"inputs": map[string]any{
			"type":       "object",
			"properties": map[string]any{"target": map[string]any{"type": "string"}},
			"required":   []any{"target"},
		},
		"steps": []any{map[string]any{
			"id":         "deploy",
			"capability": cap.Key,
			"version":    1,
			"gate": map[string]any{
				"reason":       "确认生产发布",
				"risk_summary": "将写入生产环境目标服务，失败需人工处理",
			},
			"with": map[string]any{"target": "{{params.target}}"},
		}},
	}
	pv := t5ConfirmPlaybook(t, env, actor, profile.Key, doc)
	return profile, pv
}

func TestT6Scenario7ConfirmedReadPlaybookRunsAtFixedVersion(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := t5Actor()
	script := t5WriteScript(t, "read-ok.sh", `printf '{"status":"ok","value":"hello"}\n'`)
	cap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + "s7.read", Effect: EffectRead, Idempotent: true,
	})
	adapter := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + "s7.read.cli", Capability: cap.Key, Kind: AdapterKindCLI, Command: script,
	})
	profile := t5CreateProfile(t, env, actor, "s7-profile", "dev",
		[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
		nil, nil, nil)
	pv := t5ConfirmPlaybook(t, env, actor, profile.Key,
		t5PlaybookDoc(env, "s7-pb", cap.Key, nil, nil))
	eng := t6Engine(t, env, ExecutorOptions{}, t6DefaultOpts())

	started, err := eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key,
		Params: map[string]any{}, IdempotencyKey: "idem-s7", Actor: actor,
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	if started.PlaybookVersion != pv.Version {
		t.Fatalf("run should pin resolved version %d, got %d", pv.Version, started.PlaybookVersion)
	}
	done := t6WaitTerminal(t, env, started.ID)
	if done.Status != RunSucceeded {
		t.Fatalf("run status = %s, want succeeded: %+v", done.Status, done)
	}
	if done.PlaybookKey != pv.PlaybookKey || done.PlaybookVersion != pv.Version {
		t.Fatalf("run playbook = %s@%d, want %s@%d", done.PlaybookKey, done.PlaybookVersion, pv.PlaybookKey, pv.Version)
	}
	if done.ProfileSnapshot["key"] != profile.Key {
		t.Fatalf("run profile snapshot = %#v, want key %s", done.ProfileSnapshot, profile.Key)
	}
	if done.EndedAt == nil || done.Summary == "" {
		t.Fatalf("succeeded run should have ended_at and summary: %+v", done)
	}
	if strings.Contains(done.Summary, `"status":"ok"`) {
		t.Fatalf("run summary should not embed raw command output: %q", done.Summary)
	}

	steps, err := env.ops.ListStepRuns(env.ctx, done.ID)
	if err != nil {
		t.Fatalf("ListStepRuns: %v", err)
	}
	if len(steps) != 1 || steps[0].Status != StepSucceeded || steps[0].Attempt != 1 {
		t.Fatalf("unexpected step runs: %+v", steps)
	}
	if len(steps[0].EvidenceRefs) == 0 {
		t.Fatalf("succeeded step should keep evidence refs: %+v", steps[0])
	}
	if out, ok := steps[0].Checkpoint["output"].(map[string]any); !ok || out["value"] != "hello" {
		t.Fatalf("step checkpoint output = %#v, want parsed redacted output", steps[0].Checkpoint["output"])
	}
	stdout := t5EvidenceByKind(t, env, done.ID, EvidenceStdout)
	if len(stdout) != 1 || !strings.Contains(stdout[0].Content, "hello") {
		t.Fatalf("stdout evidence unexpected: %+v", stdout)
	}

	again, err := eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key,
		Params: map[string]any{}, IdempotencyKey: "idem-s7", Actor: actor,
	})
	if err != nil {
		t.Fatalf("idempotent StartRun: %v", err)
	}
	if again.ID != started.ID {
		t.Fatalf("idempotency key should return existing run %s, got %s", started.ID, again.ID)
	}
	if got := t6RunCount(t, env); got != 1 {
		t.Fatalf("idempotent repeat created %d runs, want 1", got)
	}
}

func TestT6Scenario8And9ProdWriteGateApproveFromAnotherSession(t *testing.T) {
	env := openOpsTestEnv(t)
	starter := t5Actor()
	dockerLog := filepath.Join(t.TempDir(), "docker-runs.log")
	fakeDocker := t6FakeDocker(t, dockerLog)
	profile, pv := t6SetupProdWrite(t, env, starter, "prod-approve")
	eng := t6Engine(t, env, ExecutorOptions{DockerSandbox: &DockerSandbox{Binary: fakeDocker}}, t6DefaultOpts())

	run, err := eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key,
		Params: map[string]any{"target": "svc-a"}, IdempotencyKey: "idem-prod-approve", Actor: starter,
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	waiting := t6WaitStatus(t, env, run.ID, RunWaitingGate, 5*time.Second)
	if waiting.CurrentStep != "deploy" {
		t.Fatalf("waiting run current_step = %q, want deploy", waiting.CurrentStep)
	}
	gates, err := env.ops.ListGatesByRun(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("ListGatesByRun: %v", err)
	}
	if len(gates) != 1 || gates[0].Status != GatePending || gates[0].StepID != "deploy" {
		t.Fatalf("expected one pending gate for deploy: %+v", gates)
	}
	if gates[0].Prompt != "确认生产发布" || !strings.Contains(gates[0].RiskSummary, "生产") {
		t.Fatalf("gate should show risk summary: %+v", gates[0])
	}
	if t6FileExists(dockerLog) {
		t.Fatalf("write step must not run before gate approval")
	}
	stepsBefore, err := env.ops.ListStepRuns(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("ListStepRuns before approval: %v", err)
	}
	if len(stepsBefore) != 0 {
		t.Fatalf("no step should execute before gate approval: %+v", stepsBefore)
	}
	lock, err := env.ops.GetLock(env.ctx, profile.Key)
	if err != nil || lock.RunID != run.ID {
		t.Fatalf("waiting write run should hold target lock: lock=%+v err=%v", lock, err)
	}

	approver := Actor{SessionID: "session-other", TurnID: "turn-approve", BotKey: "ops-bot"}
	decided, err := eng.DecideGate(env.ctx, gates[0].ID, "approve", "变更窗口已确认", "bob", approver)
	if err != nil {
		t.Fatalf("DecideGate approve: %v", err)
	}
	if decided.Status != GateApproved || decided.DecidedBy != "bob" {
		t.Fatalf("unexpected decided gate: %+v", decided)
	}

	done := t6WaitTerminal(t, env, run.ID)
	if done.Status != RunSucceeded {
		t.Fatalf("run status = %s, want succeeded: %+v", done.Status, done)
	}
	if !t6FileExists(dockerLog) {
		t.Fatalf("write step should run after approval")
	}
	steps, err := env.ops.ListStepRuns(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("ListStepRuns: %v", err)
	}
	if len(steps) != 1 || steps[0].Status != StepSucceeded {
		t.Fatalf("expected single succeeded deploy step: %+v", steps)
	}
	if stdout := t5EvidenceByKind(t, env, run.ID, EvidenceStdout); len(stdout) != 1 {
		t.Fatalf("expected docker stdout evidence, got %+v", stdout)
	}

	if _, err := eng.DecideGate(env.ctx, gates[0].ID, "approve", "重复决定", "bob", approver); !errors.Is(err, ErrGateConflict) {
		t.Fatalf("duplicate gate decision error = %v, want ErrGateConflict", err)
	}
	decidedEvents, err := env.ops.ListEvents(env.ctx, EventFilter{RunID: run.ID, Kind: EventGateDecided, Limit: 100})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(decidedEvents) != 1 || decidedEvents[0].Actor.SessionID != "session-other" {
		t.Fatalf("gate decision should record other session actor: %+v", decidedEvents)
	}
	if _, err := env.ops.GetLock(env.ctx, profile.Key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("lock should be released after completion, err=%v", err)
	}
}

func TestT6Scenario8RejectGateCancelsRunWithoutWriting(t *testing.T) {
	env := openOpsTestEnv(t)
	starter := t5Actor()
	dockerLog := filepath.Join(t.TempDir(), "docker-runs.log")
	fakeDocker := t6FakeDocker(t, dockerLog)
	profile, pv := t6SetupProdWrite(t, env, starter, "prod-reject")
	eng := t6Engine(t, env, ExecutorOptions{DockerSandbox: &DockerSandbox{Binary: fakeDocker}}, t6DefaultOpts())

	run, err := eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key,
		Params: map[string]any{"target": "svc-b"}, IdempotencyKey: "idem-prod-reject", Actor: starter,
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	t6WaitStatus(t, env, run.ID, RunWaitingGate, 5*time.Second)
	gates, err := env.ops.ListGatesByRun(env.ctx, run.ID)
	if err != nil || len(gates) != 1 {
		t.Fatalf("ListGatesByRun: gates=%+v err=%v", gates, err)
	}
	decider := Actor{SessionID: "session-reject", TurnID: "turn-reject", BotKey: "ops-bot"}
	rejected, err := eng.DecideGate(env.ctx, gates[0].ID, "reject", "变更窗口未批准", "alice", decider)
	if err != nil {
		t.Fatalf("DecideGate reject: %v", err)
	}
	if rejected.Status != GateRejected {
		t.Fatalf("gate status = %s, want rejected", rejected.Status)
	}

	done := t6WaitTerminal(t, env, run.ID)
	if done.Status != RunCancelled {
		t.Fatalf("rejected run status = %s, want cancelled", done.Status)
	}
	if !strings.Contains(done.CancelReason, "确认点被拒绝") || !strings.Contains(done.CancelReason, "变更窗口未批准") {
		t.Fatalf("cancel reason should carry rejection detail: %q", done.CancelReason)
	}
	if done.EndedAt == nil {
		t.Fatalf("cancelled run should set ended_at")
	}
	if t6FileExists(dockerLog) {
		t.Fatalf("rejected gate must not execute the write step")
	}
	steps, err := env.ops.ListStepRuns(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("ListStepRuns: %v", err)
	}
	if len(steps) != 0 {
		t.Fatalf("rejected run should not create step runs: %+v", steps)
	}
	if _, err := env.ops.GetLock(env.ctx, profile.Key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("lock should be released after rejection, err=%v", err)
	}
}

func TestT6PreflightRejectsMissingBindingParamsAndDraft(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := t5Actor()
	script := t5WriteScript(t, "preflight.sh", `printf '{"ok":true}\n'`)
	cap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + "preflight.read",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"arg": map[string]any{"type": "string"}},
			"required":   []any{"arg"},
		},
		Effect: EffectRead, Idempotent: true,
	})
	adapter := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + "preflight.read.cli", Capability: cap.Key, Kind: AdapterKindCLI,
		Command: script, ArgsTemplate: []string{"{{input.arg}}"},
	})
	boundProfile := t5CreateProfile(t, env, actor, "preflight-bound", "dev",
		[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
		nil, nil, nil)
	unboundProfile := t5CreateProfile(t, env, actor, "preflight-unbound", "dev", nil, nil, nil, nil)
	inputs := map[string]any{
		"type":       "object",
		"properties": map[string]any{"arg": map[string]any{"type": "string"}},
		"required":   []any{"arg"},
	}
	doc := t5PlaybookDoc(env, "preflight-pb", cap.Key, map[string]any{"arg": "{{params.arg}}"}, inputs)
	pv := t5ConfirmPlaybook(t, env, actor, boundProfile.Key, doc)
	eng := t6Engine(t, env, ExecutorOptions{}, t6DefaultOpts())

	_, err := eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: boundProfile.Key,
		Params: map[string]any{}, Actor: actor,
	})
	var pf *PreflightError
	if !errors.As(err, &pf) {
		t.Fatalf("missing params error = %v, want *PreflightError", err)
	}
	if !hasPlaybookIssue(pf.Result.Gaps, "invalid_params", "") {
		t.Fatalf("missing params gaps = %+v", pf.Result.Gaps)
	}

	_, err = eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: unboundProfile.Key,
		Params: map[string]any{"arg": "x"}, Actor: actor,
	})
	pf = nil
	if !errors.As(err, &pf) {
		t.Fatalf("missing binding error = %v, want *PreflightError", err)
	}
	missingBinding := false
	for _, gap := range pf.Result.Gaps {
		if gap.Code == "missing_binding" {
			missingBinding = true
		}
	}
	if !missingBinding {
		t.Fatalf("missing binding gaps = %+v", pf.Result.Gaps)
	}

	draftName := "preflight-draft-pb"
	draftDoc := t5PlaybookDoc(env, draftName, cap.Key, map[string]any{"arg": "{{params.arg}}"}, inputs)
	raw, err := json.Marshal(draftDoc)
	if err != nil {
		t.Fatalf("marshal draft: %v", err)
	}
	if _, err := env.ops.CreatePlaybookDraft(env.ctx, raw, actor); err != nil {
		t.Fatalf("CreatePlaybookDraft: %v", err)
	}
	draftKey := env.prefix + draftName
	for _, version := range []int{0, 1} {
		_, err = eng.StartRun(env.ctx, StartRunRequest{
			PlaybookKey: draftKey, PlaybookVersion: version, ProfileKey: boundProfile.Key,
			Params: map[string]any{"arg": "x"}, Actor: actor,
		})
		pf = nil
		if !errors.As(err, &pf) {
			t.Fatalf("draft start (version=%d) error = %v, want *PreflightError", version, err)
		}
		if !hasPlaybookIssue(pf.Result.Gaps, "playbook_not_confirmed", "") {
			t.Fatalf("draft start gaps = %+v", pf.Result.Gaps)
		}
	}
	if got := t6RunCount(t, env); got != 0 {
		t.Fatalf("rejected preflight must not create runs, got %d", got)
	}
}

func TestT6Scenario11ActiveWriteRunBlocksSecondWrite(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := t5Actor()
	dockerLog := filepath.Join(t.TempDir(), "docker-runs.log")
	fakeDocker := t6FakeDocker(t, dockerLog)
	profile, pv := t6SetupProdWrite(t, env, actor, "write-conflict")
	eng := t6Engine(t, env, ExecutorOptions{DockerSandbox: &DockerSandbox{Binary: fakeDocker}}, t6DefaultOpts())

	first, err := eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key,
		Params: map[string]any{"target": "svc-c"}, IdempotencyKey: "idem-conflict-1", Actor: actor,
	})
	if err != nil {
		t.Fatalf("first StartRun: %v", err)
	}
	t6WaitStatus(t, env, first.ID, RunWaitingGate, 5*time.Second)
	runsBefore := t6RunCount(t, env)

	_, err = eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key,
		Params: map[string]any{"target": "svc-c"}, IdempotencyKey: "idem-conflict-2", Actor: actor,
	})
	var activeErr *ActiveWriteRunError
	if !errors.Is(err, ErrLockConflict) || !errors.As(err, &activeErr) {
		t.Fatalf("second write error = %v, want ActiveWriteRunError", err)
	}
	if activeErr.Run.ID != first.ID || activeErr.TargetKey != profile.Key {
		t.Fatalf("conflict should point at existing run: %+v", activeErr)
	}
	if got := t6RunCount(t, env); got != runsBefore {
		t.Fatalf("rejected second write must not create a run: before=%d after=%d", runsBefore, got)
	}

	again, err := eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key,
		Params: map[string]any{"target": "svc-c"}, IdempotencyKey: "idem-conflict-1", Actor: actor,
	})
	if err != nil || again.ID != first.ID {
		t.Fatalf("same idempotency key should return existing run: run=%+v err=%v", again, err)
	}
	if got := t6RunCount(t, env); got != runsBefore {
		t.Fatalf("idempotent retry created extra run: before=%d after=%d", runsBefore, got)
	}

	cancelled, err := eng.CancelRun(env.ctx, first.ID, "清理挂起运行", actor)
	if err != nil {
		t.Fatalf("CancelRun first: %v", err)
	}
	if cancelled.Status != RunCancelled {
		t.Fatalf("cancel status = %s, want cancelled", cancelled.Status)
	}
	if _, err := env.ops.GetLock(env.ctx, profile.Key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancel should release target lock, err=%v", err)
	}

	second, err := eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key,
		Params: map[string]any{"target": "svc-c"}, IdempotencyKey: "idem-conflict-3", Actor: actor,
	})
	if err != nil {
		t.Fatalf("StartRun after cancel: %v", err)
	}
	if second.ID == first.ID {
		t.Fatalf("new write after cancellation should create a new run")
	}
	t6WaitStatus(t, env, second.ID, RunWaitingGate, 5*time.Second)
	if _, err := eng.CancelRun(env.ctx, second.ID, "清理测试运行", actor); err != nil {
		t.Fatalf("CancelRun second: %v", err)
	}
}

func TestT6Scenario14StepFailureStopsRunAndPreservesEvidence(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := t5Actor()
	failScript := t5WriteScript(t, "fail.sh", `
printf '{"partial":"value"}\n'
printf 'boom on stderr\n' >&2
exit 7
`)
	afterMarker := filepath.Join(t.TempDir(), "after.ran")
	afterScript := t5WriteScript(t, "after.sh", fmt.Sprintf(`
printf 'ran\n' >> "%s"
printf '{"after":true}\n'
`, afterMarker))
	failCap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + "s14.fail", Effect: EffectRead, Idempotent: true,
	})
	failAdapter := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + "s14.fail.cli", Capability: failCap.Key, Kind: AdapterKindCLI, Command: failScript,
	})
	afterCap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + "s14.after", Effect: EffectRead, Idempotent: true,
	})
	afterAdapter := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + "s14.after.cli", Capability: afterCap.Key, Kind: AdapterKindCLI, Command: afterScript,
	})
	profile := t5CreateProfile(t, env, actor, "s14-profile", "dev", []Binding{
		{Capability: failCap.Key, CapabilityVersion: 1, Adapter: failAdapter.Key, AdapterVersion: 1},
		{Capability: afterCap.Key, CapabilityVersion: 1, Adapter: afterAdapter.Key, AdapterVersion: 1},
	}, nil, nil, nil)
	doc := map[string]any{
		"api_version": "ops.silphium/v1",
		"key":         env.prefix + "s14-pb",
		"name":        "s14-pb",
		"steps": []any{
			map[string]any{"id": "fail", "capability": failCap.Key, "version": 1},
			map[string]any{"id": "after", "capability": afterCap.Key, "version": 1, "depends_on": []any{"fail"}},
		},
	}
	pv := t5ConfirmPlaybook(t, env, actor, profile.Key, doc)
	eng := t6Engine(t, env, ExecutorOptions{}, t6DefaultOpts())

	run, err := eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key, Actor: actor,
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	done := t6WaitTerminal(t, env, run.ID)
	if done.Status != RunFailed {
		t.Fatalf("flaky step run status = %s, want failed: %+v", done.Status, done)
	}
	if done.FailureStep != "fail" || done.CurrentStep != "fail" {
		t.Fatalf("failure step = %q current = %q, want fail", done.FailureStep, done.CurrentStep)
	}
	if !strings.Contains(done.Summary, "exit_nonzero") || !strings.Contains(done.Summary, "步骤 fail 执行失败") {
		t.Fatalf("failure summary unexpected: %q", done.Summary)
	}
	if done.EndedAt == nil {
		t.Fatalf("failed run should set ended_at")
	}
	steps, err := env.ops.ListStepRuns(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("ListStepRuns: %v", err)
	}
	if len(steps) != 1 || steps[0].StepID != "fail" || steps[0].Status != StepFailed {
		t.Fatalf("only failed step should be recorded: %+v", steps)
	}
	if steps[0].ErrorKind != ErrorKindExitNonzero || len(steps[0].EvidenceRefs) == 0 {
		t.Fatalf("failed step should keep error kind and evidence refs: %+v", steps[0])
	}
	if got := t5EvidenceByKind(t, env, run.ID, EvidenceStdout); len(got) != 1 {
		t.Fatalf("expected stdout evidence even on failure: %+v", got)
	}
	if got := t5EvidenceByKind(t, env, run.ID, EvidenceStderr); len(got) != 1 {
		t.Fatalf("expected stderr evidence even on failure: %+v", got)
	}
	if t6FileExists(afterMarker) {
		t.Fatalf("downstream step must not run after failure")
	}
}

func TestT6RetriesOnlyReadIdempotentSteps(t *testing.T) {
	t.Run("read idempotent retries then succeeds", func(t *testing.T) {
		env := openOpsTestEnv(t)
		actor := t5Actor()
		marker := filepath.Join(t.TempDir(), "first-attempt")
		script := t5WriteScript(t, "flaky.sh", fmt.Sprintf(`
if [ ! -f "%s" ]; then
  : > "%s"
  printf 'first attempt failed\n' >&2
  exit 3
fi
printf '{"ok":true,"attempt":2}\n'
`, marker, marker))
		cap := t5RegisterCapability(t, env, actor, Capability{
			Key: env.prefix + "retry.read", Effect: EffectRead, Idempotent: true,
		})
		adapter := t5RegisterAdapter(t, env, actor, Adapter{
			Key: env.prefix + "retry.read.cli", Capability: cap.Key, Kind: AdapterKindCLI, Command: script,
		})
		profile := t5CreateProfile(t, env, actor, "retry-read-profile", "dev",
			[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
			nil, nil, nil)
		doc := map[string]any{
			"api_version": "ops.silphium/v1",
			"key":         env.prefix + "retry-read-pb",
			"name":        "retry-read-pb",
			"steps": []any{map[string]any{
				"id": "run", "capability": cap.Key, "version": 1,
				"retry": map[string]any{"max_attempts": 2, "backoff_ms": 10},
			}},
		}
		pv := t5ConfirmPlaybook(t, env, actor, profile.Key, doc)
		eng := t6Engine(t, env, ExecutorOptions{}, t6DefaultOpts())
		run, err := eng.StartRun(env.ctx, StartRunRequest{
			PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key, Actor: actor,
		})
		if err != nil {
			t.Fatalf("StartRun: %v", err)
		}
		done := t6WaitTerminal(t, env, run.ID)
		if done.Status != RunSucceeded {
			t.Fatalf("retried run status = %s, want succeeded: %+v", done.Status, done)
		}
		steps, err := env.ops.ListStepRuns(env.ctx, run.ID)
		if err != nil {
			t.Fatalf("ListStepRuns: %v", err)
		}
		if len(steps) != 2 {
			t.Fatalf("expected 2 attempts, got %+v", steps)
		}
		if steps[0].Attempt != 1 || steps[0].Status != StepFailed || steps[0].ErrorKind != ErrorKindExitNonzero || !steps[0].Retryable {
			t.Fatalf("first attempt unexpected: %+v", steps[0])
		}
		if steps[1].Attempt != 2 || steps[1].Status != StepSucceeded {
			t.Fatalf("second attempt unexpected: %+v", steps[1])
		}
	})

	t.Run("non idempotent never retries", func(t *testing.T) {
		env := openOpsTestEnv(t)
		actor := t5Actor()
		counter := filepath.Join(t.TempDir(), "count")
		script := t5WriteScript(t, "always-fail.sh", fmt.Sprintf(`
printf 'x\n' >> "%s"
printf 'always fails\n' >&2
exit 4
`, counter))
		cap := t5RegisterCapability(t, env, actor, Capability{
			Key: env.prefix + "retry.unsafe", Effect: EffectRead, Idempotent: false,
		})
		adapter := t5RegisterAdapter(t, env, actor, Adapter{
			Key: env.prefix + "retry.unsafe.cli", Capability: cap.Key, Kind: AdapterKindCLI, Command: script,
		})
		profile := t5CreateProfile(t, env, actor, "retry-unsafe-profile", "dev",
			[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
			nil, nil, nil)
		pv := t5ConfirmPlaybook(t, env, actor, profile.Key,
			t5PlaybookDoc(env, "retry-unsafe-pb", cap.Key, nil, nil))
		eng := t6Engine(t, env, ExecutorOptions{}, t6DefaultOpts())
		run, err := eng.StartRun(env.ctx, StartRunRequest{
			PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key, Actor: actor,
		})
		if err != nil {
			t.Fatalf("StartRun: %v", err)
		}
		done := t6WaitTerminal(t, env, run.ID)
		if done.Status != RunFailed {
			t.Fatalf("non-idempotent failed run status = %s, want failed", done.Status)
		}
		if got := t6CountLines(t, counter); got != 1 {
			t.Fatalf("non-idempotent step executed %d times, want 1", got)
		}
		steps, err := env.ops.ListStepRuns(env.ctx, run.ID)
		if err != nil {
			t.Fatalf("ListStepRuns: %v", err)
		}
		if len(steps) != 1 || steps[0].Status != StepFailed {
			t.Fatalf("non-idempotent step should have single failed attempt: %+v", steps)
		}
	})
}

func TestT6Scenario15RestartResumeSkipsSucceededAndReconfirmsUnsafe(t *testing.T) {
	env := openOpsTestEnv(t)
	starter := t5Actor()
	resumer := Actor{SessionID: "session-resume", TurnID: "turn-resume", BotKey: "ops-bot"}
	dir := t.TempDir()
	prepCounter := filepath.Join(dir, "prep.count")
	slowCounter := filepath.Join(dir, "slow.count")
	slowStarted := filepath.Join(dir, "slow.started")
	verifyCounter := filepath.Join(dir, "verify.count")
	dockerLog := filepath.Join(dir, "docker.log")

	prepScript := t5WriteScript(t, "prep.sh", fmt.Sprintf(`
printf 'prep\n' >> "%s"
printf '{"prep":true}\n'
`, prepCounter))
	slowScript := t5WriteScript(t, "slow.sh", fmt.Sprintf(`
printf 'slow\n' >> "%s"
if [ ! -f "%s" ]; then
  : > "%s"
  sleep 10 >/dev/null 2>&1
fi
printf '{"slow":true}\n'
`, slowCounter, slowStarted, slowStarted))
	verifyScript := t5WriteScript(t, "verify.sh", fmt.Sprintf(`
printf 'verify\n' >> "%s"
printf '{"verify":true}\n'
`, verifyCounter))
	fakeDocker := t6FakeDocker(t, dockerLog)

	prepCap := t5RegisterCapability(t, env, starter, Capability{
		Key: env.prefix + "s15.prep", Effect: EffectRead, Idempotent: true,
	})
	prepAdapter := t5RegisterAdapter(t, env, starter, Adapter{
		Key: env.prefix + "s15.prep.cli", Capability: prepCap.Key, Kind: AdapterKindCLI, Command: prepScript,
	})
	slowCap := t5RegisterCapability(t, env, starter, Capability{
		Key: env.prefix + "s15.slow", Effect: EffectRead, Idempotent: true,
	})
	slowAdapter := t5RegisterAdapter(t, env, starter, Adapter{
		Key: env.prefix + "s15.slow.cli", Capability: slowCap.Key, Kind: AdapterKindCLI, Command: slowScript,
	})
	applyCap := t5RegisterCapability(t, env, starter, Capability{
		Key: env.prefix + "s15.apply", Effect: EffectWrite, Idempotent: false, Risk: "high",
	})
	applyAdapter := t5RegisterAdapter(t, env, starter, Adapter{
		Key: env.prefix + "s15.apply.cli", Capability: applyCap.Key, Kind: AdapterKindCLI,
		Command: "apply", Image: "demo/apply:1", TimeoutSec: 5,
	})
	verifyCap := t5RegisterCapability(t, env, starter, Capability{
		Key: env.prefix + "s15.verify", Effect: EffectRead, Idempotent: true,
	})
	verifyAdapter := t5RegisterAdapter(t, env, starter, Adapter{
		Key: env.prefix + "s15.verify.cli", Capability: verifyCap.Key, Kind: AdapterKindCLI, Command: verifyScript,
	})
	profile := t5CreateProfile(t, env, starter, "s15-profile", "dev", []Binding{
		{Capability: prepCap.Key, CapabilityVersion: 1, Adapter: prepAdapter.Key, AdapterVersion: 1},
		{Capability: slowCap.Key, CapabilityVersion: 1, Adapter: slowAdapter.Key, AdapterVersion: 1},
		{Capability: applyCap.Key, CapabilityVersion: 1, Adapter: applyAdapter.Key, AdapterVersion: 1},
		{Capability: verifyCap.Key, CapabilityVersion: 1, Adapter: verifyAdapter.Key, AdapterVersion: 1},
	}, nil, nil, nil)
	doc := map[string]any{
		"api_version": "ops.silphium/v1",
		"key":         env.prefix + "s15-pb",
		"name":        "s15-pb",
		"steps": []any{
			map[string]any{"id": "prep", "capability": prepCap.Key, "version": 1},
			map[string]any{"id": "slow", "capability": slowCap.Key, "version": 1, "depends_on": []any{"prep"}},
			map[string]any{"id": "apply", "capability": applyCap.Key, "version": 1, "depends_on": []any{"slow"}},
			map[string]any{"id": "verify", "capability": verifyCap.Key, "version": 1, "depends_on": []any{"apply"}},
		},
	}
	pv := t5ConfirmPlaybook(t, env, starter, profile.Key, doc)
	opts := EngineOptions{LockTTL: 400 * time.Millisecond, HeartbeatInterval: 100 * time.Millisecond, GatePollInterval: 20 * time.Millisecond}
	eng1 := t6Engine(t, env, ExecutorOptions{DockerSandbox: &DockerSandbox{Binary: fakeDocker}}, opts)

	run, err := eng1.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key,
		IdempotencyKey: "idem-s15", Actor: starter,
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	t6Wait(t, "prep succeeded and slow step running", 8*time.Second, func() bool {
		if !t6FileExists(slowStarted) {
			return false
		}
		steps, err := env.ops.ListStepRuns(env.ctx, run.ID)
		if err != nil {
			return false
		}
		prepOK, slowRunning := false, false
		for _, sr := range steps {
			if sr.StepID == "prep" && sr.Status == StepSucceeded {
				prepOK = true
			}
			if sr.StepID == "slow" && sr.Status == StepRunning {
				slowRunning = true
			}
		}
		return prepOK && slowRunning
	})

	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := eng1.Shutdown(sctx); err != nil {
		cancel()
		t.Fatalf("eng1.Shutdown: %v", err)
	}
	cancel()
	stillRunning, err := env.ops.GetRun(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun after shutdown: %v", err)
	}
	if stillRunning.Status != RunRunning {
		t.Fatalf("shutdown should leave run for restart recovery, got %s", stillRunning.Status)
	}
	if got := t6CountLines(t, prepCounter); got != 1 {
		t.Fatalf("prep executed %d times before restart, want 1", got)
	}
	if got := t6CountLines(t, slowCounter); got != 1 {
		t.Fatalf("slow executed %d times before restart, want 1", got)
	}

	time.Sleep(550 * time.Millisecond)
	eng2 := t6Engine(t, env, ExecutorOptions{DockerSandbox: &DockerSandbox{Binary: fakeDocker}}, opts)
	interrupted, err := env.ops.GetRun(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun after restart: %v", err)
	}
	if interrupted.Status != RunInterrupted {
		t.Fatalf("run after restart = %s, want interrupted", interrupted.Status)
	}
	interruptEvents, err := env.ops.ListEvents(env.ctx, EventFilter{RunID: run.ID, Kind: EventRunInterrupted, Limit: 50})
	if err != nil || len(interruptEvents) != 1 {
		t.Fatalf("expected one run.interrupted event: events=%+v err=%v", interruptEvents, err)
	}
	stepsAfterRestart, err := env.ops.ListStepRuns(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("ListStepRuns after restart: %v", err)
	}
	for _, sr := range stepsAfterRestart {
		if sr.Status == StepRunning {
			t.Fatalf("restart recovery must not leave running step: %+v", sr)
		}
	}
	if _, err := env.ops.GetLock(env.ctx, profile.Key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired lock of interrupted run should be cleaned on init, err=%v", err)
	}

	resumed, err := eng2.ResumeRun(env.ctx, run.ID, resumer)
	if err != nil {
		t.Fatalf("ResumeRun: %v", err)
	}
	if resumed.Status != RunRunning && resumed.Status != RunWaitingGate {
		t.Fatalf("resume should continue run, got %s", resumed.Status)
	}
	t6WaitStatus(t, env, run.ID, RunWaitingGate, 8*time.Second)

	if got := t6CountLines(t, prepCounter); got != 1 {
		t.Fatalf("succeeded prep step re-executed after resume: count=%d", got)
	}
	if got := t6CountLines(t, slowCounter); got != 2 {
		t.Fatalf("read idempotent slow step should rerun once after resume: count=%d", got)
	}
	if t6FileExists(dockerLog) {
		t.Fatalf("unsafe apply step must wait for fresh confirmation after resume")
	}
	if t6FileExists(verifyCounter) {
		t.Fatalf("verify step must not run before apply confirmation")
	}
	gates, err := env.ops.ListGatesByRun(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("ListGatesByRun: %v", err)
	}
	if len(gates) != 1 || gates[0].Status != GatePending || gates[0].StepID != "apply" {
		t.Fatalf("resume should create pending confirmation for unsafe step: %+v", gates)
	}
	if !strings.Contains(gates[0].Prompt, "apply") {
		t.Fatalf("resume gate prompt should identify step: %q", gates[0].Prompt)
	}
	resumeEvents, err := env.ops.ListEvents(env.ctx, EventFilter{RunID: run.ID, Kind: EventRunResumed, Limit: 50})
	if err != nil || len(resumeEvents) != 1 {
		t.Fatalf("expected one run.resumed event: events=%+v err=%v", resumeEvents, err)
	}
	if resumeEvents[0].Actor.SessionID != "session-resume" {
		t.Fatalf("resume event should record resumer actor: %+v", resumeEvents[0])
	}
	stepsMid, err := env.ops.ListStepRuns(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("ListStepRuns mid resume: %v", err)
	}
	countByStep := map[string]int{}
	for _, sr := range stepsMid {
		countByStep[sr.StepID]++
	}
	if countByStep["prep"] != 1 || countByStep["slow"] != 2 || countByStep["apply"] != 0 || countByStep["verify"] != 0 {
		t.Fatalf("unexpected step attempts before apply gate decision: %+v", countByStep)
	}

	if _, err := eng2.DecideGate(env.ctx, gates[0].ID, "approve", "恢复后确认写入", "carol", resumer); err != nil {
		t.Fatalf("DecideGate approve after resume: %v", err)
	}
	done := t6WaitTerminal(t, env, run.ID)
	if done.Status != RunSucceeded {
		t.Fatalf("resumed run status = %s, want succeeded: %+v", done.Status, done)
	}
	if got := t6CountLines(t, prepCounter); got != 1 {
		t.Fatalf("prep count after completion = %d, want 1", got)
	}
	if got := t6CountLines(t, slowCounter); got != 2 {
		t.Fatalf("slow count after completion = %d, want 2", got)
	}
	if got := t6CountLines(t, dockerLog); got != 1 {
		t.Fatalf("apply write executed %d times, want 1", got)
	}
	if got := t6CountLines(t, verifyCounter); got != 1 {
		t.Fatalf("verify executed %d times, want 1", got)
	}
	if _, err := env.ops.GetLock(env.ctx, profile.Key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("lock should be released after resumed run succeeds, err=%v", err)
	}
	if _, err := eng2.ResumeRun(env.ctx, run.ID, resumer); !errors.Is(err, ErrConflict) {
		t.Fatalf("ResumeRun on finished run error = %v, want ErrConflict", err)
	}
}

func TestT6WaitingGateSurvivesRestartAndCleansOnlyStaleInactiveLocks(t *testing.T) {
	env := openOpsTestEnv(t)
	starter := t5Actor()
	dockerLog := filepath.Join(t.TempDir(), "docker.log")
	fakeDocker := t6FakeDocker(t, dockerLog)
	profile, pv := t6SetupProdWrite(t, env, starter, "restart-gate")
	opts := EngineOptions{LockTTL: 400 * time.Millisecond, HeartbeatInterval: 100 * time.Millisecond, GatePollInterval: 20 * time.Millisecond}
	eng1 := t6Engine(t, env, ExecutorOptions{DockerSandbox: &DockerSandbox{Binary: fakeDocker}}, opts)

	run, err := eng1.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key,
		Params: map[string]any{"target": "svc-d"}, IdempotencyKey: "idem-restart-gate", Actor: starter,
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	t6WaitStatus(t, env, run.ID, RunWaitingGate, 5*time.Second)
	gates, err := env.ops.ListGatesByRun(env.ctx, run.ID)
	if err != nil || len(gates) != 1 {
		t.Fatalf("ListGatesByRun: gates=%+v err=%v", gates, err)
	}

	staleTarget := profile.Key + "-stale-target"
	staleRun, err := env.ops.CreateRun(env.ctx, Run{
		PlaybookKey: pv.PlaybookKey, PlaybookVersion: pv.Version, ProfileKey: profile.Key,
		ProfileSnapshot: SnapshotProfile(profile), Status: RunFailed, TargetKey: staleTarget,
	}, starter)
	if err != nil {
		t.Fatalf("CreateRun stale: %v", err)
	}
	if _, err := env.ops.AcquireLock(env.ctx, staleTarget, staleRun.ID, 100*time.Millisecond, starter); err != nil {
		t.Fatalf("AcquireLock stale: %v", err)
	}

	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := eng1.Shutdown(sctx); err != nil {
		cancel()
		t.Fatalf("eng1.Shutdown: %v", err)
	}
	cancel()
	time.Sleep(600 * time.Millisecond)

	eng2 := t6Engine(t, env, ExecutorOptions{DockerSandbox: &DockerSandbox{Binary: fakeDocker}}, opts)
	reloaded, err := env.ops.GetRun(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun after restart: %v", err)
	}
	if reloaded.Status != RunWaitingGate {
		t.Fatalf("waiting_gate run should stay waiting_gate across restart, got %s", reloaded.Status)
	}
	if _, err := env.ops.GetLock(env.ctx, staleTarget); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stale lock on inactive run should be cleaned, err=%v", err)
	}
	lock, err := env.ops.GetLock(env.ctx, profile.Key)
	if err != nil {
		t.Fatalf("active waiting run lock must not be cleaned: %v", err)
	}
	if lock.RunID != run.ID || !lock.ExpiresAt.After(time.Now().UTC()) {
		t.Fatalf("waiting run lock should be renewed for same run: %+v", lock)
	}
	gates2, err := env.ops.ListGatesByRun(env.ctx, run.ID)
	if err != nil || len(gates2) != 1 || gates2[0].Status != GatePending {
		t.Fatalf("pending gate should survive restart: gates=%+v err=%v", gates2, err)
	}

	approver := Actor{SessionID: "session-after-restart", TurnID: "turn-2", BotKey: "ops-bot"}
	if _, err := eng2.DecideGate(env.ctx, gates2[0].ID, "approve", "重启后确认", "dave", approver); err != nil {
		t.Fatalf("DecideGate after restart: %v", err)
	}
	done := t6WaitTerminal(t, env, run.ID)
	if done.Status != RunSucceeded {
		t.Fatalf("run after restart approval = %s, want succeeded: %+v", done.Status, done)
	}
	if got := t6CountLines(t, dockerLog); got != 1 {
		t.Fatalf("docker write executed %d times, want 1", got)
	}
	if _, err := env.ops.GetLock(env.ctx, profile.Key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("lock should be released after completion, err=%v", err)
	}
}

func TestT6Scenario18CancelWaitingRunStopsSchedulingAndKeepsEvidence(t *testing.T) {
	env := openOpsTestEnv(t)
	starter := t5Actor()
	canceller := Actor{SessionID: "session-cancel", TurnID: "turn-cancel", BotKey: "ops-bot"}
	dir := t.TempDir()
	dockerLog := filepath.Join(dir, "docker.log")
	postMarker := filepath.Join(dir, "post.ran")
	fakeDocker := t6FakeDocker(t, dockerLog)

	readScript := t5WriteScript(t, "s18-read.sh", `printf '{"read":"done"}\n'`)
	postScript := t5WriteScript(t, "s18-post.sh", fmt.Sprintf(`
printf 'post\n' >> "%s"
printf '{"post":true}\n'
`, postMarker))
	readCap := t5RegisterCapability(t, env, starter, Capability{
		Key: env.prefix + "s18.read", Effect: EffectRead, Idempotent: true,
	})
	readAdapter := t5RegisterAdapter(t, env, starter, Adapter{
		Key: env.prefix + "s18.read.cli", Capability: readCap.Key, Kind: AdapterKindCLI, Command: readScript,
	})
	writeCap := t5RegisterCapability(t, env, starter, Capability{
		Key: env.prefix + "s18.deploy", Effect: EffectWrite, Idempotent: false, Risk: "high",
	})
	writeAdapter := t5RegisterAdapter(t, env, starter, Adapter{
		Key: env.prefix + "s18.deploy.cli", Capability: writeCap.Key, Kind: AdapterKindCLI,
		Command: "deploy", Image: "demo/deploy:1", TimeoutSec: 5,
	})
	postCap := t5RegisterCapability(t, env, starter, Capability{
		Key: env.prefix + "s18.post", Effect: EffectRead, Idempotent: true,
	})
	postAdapter := t5RegisterAdapter(t, env, starter, Adapter{
		Key: env.prefix + "s18.post.cli", Capability: postCap.Key, Kind: AdapterKindCLI, Command: postScript,
	})
	profile := t5CreateProfile(t, env, starter, "s18-profile", "dev", []Binding{
		{Capability: readCap.Key, CapabilityVersion: 1, Adapter: readAdapter.Key, AdapterVersion: 1},
		{Capability: writeCap.Key, CapabilityVersion: 1, Adapter: writeAdapter.Key, AdapterVersion: 1},
		{Capability: postCap.Key, CapabilityVersion: 1, Adapter: postAdapter.Key, AdapterVersion: 1},
	}, nil, nil, nil)
	doc := map[string]any{
		"api_version": "ops.silphium/v1",
		"key":         env.prefix + "s18-pb",
		"name":        "s18-pb",
		"steps": []any{
			map[string]any{"id": "read", "capability": readCap.Key, "version": 1},
			map[string]any{
				"id": "deploy", "capability": writeCap.Key, "version": 1, "depends_on": []any{"read"},
				"gate": map[string]any{"reason": "确认发布", "risk_summary": "将写入发布目标"},
			},
			map[string]any{"id": "post", "capability": postCap.Key, "version": 1, "depends_on": []any{"deploy"}},
		},
	}
	pv := t5ConfirmPlaybook(t, env, starter, profile.Key, doc)
	eng := t6Engine(t, env, ExecutorOptions{DockerSandbox: &DockerSandbox{Binary: fakeDocker}}, t6DefaultOpts())

	run, err := eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key,
		IdempotencyKey: "idem-s18", Actor: starter,
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	t6WaitStatus(t, env, run.ID, RunWaitingGate, 8*time.Second)
	if stdout := t5EvidenceByKind(t, env, run.ID, EvidenceStdout); len(stdout) != 1 || !strings.Contains(stdout[0].Content, `"read":"done"`) {
		t.Fatalf("read step evidence should exist before cancel: %+v", stdout)
	}
	if t6FileExists(dockerLog) || t6FileExists(postMarker) {
		t.Fatalf("gated write and downstream step must not run while waiting")
	}

	cancelled, err := eng.CancelRun(env.ctx, run.ID, "取消本次发布", canceller)
	if err != nil {
		t.Fatalf("CancelRun: %v", err)
	}
	if cancelled.Status != RunCancelled {
		t.Fatalf("cancel status = %s, want cancelled", cancelled.Status)
	}
	if cancelled.CancelReason != "取消本次发布" || cancelled.EndedAt == nil {
		t.Fatalf("cancel should record reason and ended_at: %+v", cancelled)
	}
	time.Sleep(150 * time.Millisecond)
	if t6FileExists(dockerLog) || t6FileExists(postMarker) {
		t.Fatalf("cancelled run must not schedule remaining steps")
	}
	gates, err := env.ops.ListGatesByRun(env.ctx, run.ID)
	if err != nil || len(gates) != 1 || gates[0].Status != GateCancelled {
		t.Fatalf("pending gate should be cancelled: gates=%+v err=%v", gates, err)
	}
	steps, err := env.ops.ListStepRuns(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("ListStepRuns: %v", err)
	}
	if len(steps) != 1 || steps[0].StepID != "read" || steps[0].Status != StepSucceeded {
		t.Fatalf("only completed read step should remain after cancel: %+v", steps)
	}
	stdout := t5EvidenceByKind(t, env, run.ID, EvidenceStdout)
	if len(stdout) != 1 || !strings.Contains(stdout[0].Content, `"read":"done"`) {
		t.Fatalf("evidence should stay readable after cancel: %+v", stdout)
	}
	cancelEvents, err := env.ops.ListEvents(env.ctx, EventFilter{RunID: run.ID, Kind: EventGateCancelled, Limit: 50})
	if err != nil || len(cancelEvents) != 1 {
		t.Fatalf("expected gate.cancelled event: events=%+v err=%v", cancelEvents, err)
	}
	if _, err := env.ops.GetLock(env.ctx, profile.Key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancel should release target lock, err=%v", err)
	}
	if _, err := eng.CancelRun(env.ctx, run.ID, "再次取消", canceller); !errors.Is(err, ErrConflict) {
		t.Fatalf("cancelling terminal run error = %v, want ErrConflict", err)
	}
}

func TestT6CancelRunningStepKillsProcess(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := t5Actor()
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	done := filepath.Join(dir, "done")
	script := t5WriteScript(t, "slow.sh", fmt.Sprintf(`
printf 'started\n' > "%s"
sleep 10 >/dev/null 2>&1
printf 'done\n' > "%s"
printf '{"ok":true}\n'
`, started, done))
	cap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + "cancel.running", Effect: EffectRead, Idempotent: true,
	})
	adapter := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + "cancel.running.cli", Capability: cap.Key, Kind: AdapterKindCLI,
		Command: script, TimeoutSec: 30,
	})
	profile := t5CreateProfile(t, env, actor, "cancel-running-profile", "dev",
		[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
		nil, nil, nil)
	pv := t5ConfirmPlaybook(t, env, actor, profile.Key,
		t5PlaybookDoc(env, "cancel-running-pb", cap.Key, nil, nil))
	eng := t6Engine(t, env, ExecutorOptions{}, t6DefaultOpts())

	run, err := eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key, Actor: actor,
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	t6Wait(t, "step process started", 8*time.Second, func() bool { return t6FileExists(started) })

	start := time.Now()
	cancelled, err := eng.CancelRun(env.ctx, run.ID, "终止长任务", actor)
	if err != nil {
		t.Fatalf("CancelRun: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("cancel should kill running process promptly, took %s", elapsed)
	}
	if cancelled.Status != RunCancelled {
		t.Fatalf("cancel status = %s, want cancelled", cancelled.Status)
	}
	steps, err := env.ops.ListStepRuns(env.ctx, run.ID)
	if err != nil || len(steps) != 1 {
		t.Fatalf("ListStepRuns: steps=%+v err=%v", steps, err)
	}
	if steps[0].Status != StepCancelled && steps[0].ErrorKind != ErrorKindCanceled {
		t.Fatalf("cancelled step should be marked cancelled: %+v", steps[0])
	}
	if len(steps[0].EvidenceRefs) == 0 {
		t.Fatalf("cancelled step should keep plan evidence ref: %+v", steps[0])
	}
	if plan := t5EvidenceByKind(t, env, run.ID, EvidencePlan); len(plan) != 1 {
		t.Fatalf("plan evidence should remain after cancel: %+v", plan)
	}
	time.Sleep(300 * time.Millisecond)
	if t6FileExists(done) {
		t.Fatalf("killed step process must not complete after cancel")
	}
}

func t7RollbackPlaybook(t *testing.T, env *opsTestEnv, actor Actor, suffix string, rollbackFails bool) (Profile, PlaybookVersion, string, string) {
	t.Helper()
	dockerLog := filepath.Join(t.TempDir(), "docker-runs.log")
	failMode := "ok"
	if rollbackFails {
		failMode = "fail"
	}
	fakeDocker := t5WriteScript(t, "docker", fmt.Sprintf(`
if [ "$1" = "info" ]; then
  printf 'fake-docker-27\n'
  exit 0
fi
if [ "$1" = "run" ]; then
  printf '%%s\n' "$*" >> "%s"
  case " $* " in
    *" verify "*)
      printf '{"service":{"desiredCount":99}}\n'
      exit 0
      ;;
    *" rollback "*)
      if [ "%s" = "fail" ]; then
        printf '{"rollback":"partial"}\n'
        printf 'rollback boom\n' >&2
        exit 6
      fi
      printf '{"rolledBack":true}\n'
      exit 0
      ;;
    *" write "*)
      printf '{"written":true}\n'
      exit 0
      ;;
    *" before "*)
      printf '{"service":{"desiredCount":2}}\n'
      exit 0
      ;;
  esac
  exit 2
fi
exit 2
`, dockerLog, failMode))

	serviceSchema := map[string]any{
		"type":       "object",
		"properties": map[string]any{"service": map[string]any{"type": "string"}},
		"required":   []any{"service"},
	}
	countSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"service":       map[string]any{"type": "string"},
			"desired_count": map[string]any{"type": "integer"},
		},
		"required": []any{"service", "desired_count"},
	}
	beforeCap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + suffix + ".before", InputSchema: serviceSchema,
		Effect: EffectRead, Idempotent: true,
	})
	writeCap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + suffix + ".write", InputSchema: countSchema,
		Effect: EffectWrite, Idempotent: false, Risk: "high",
	})
	verifyCap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + suffix + ".verify", InputSchema: serviceSchema,
		Effect: EffectRead, Idempotent: true,
	})
	rollbackCap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + suffix + ".rollback", InputSchema: countSchema,
		Effect: EffectWrite, Idempotent: false, Risk: "high",
	})
	beforeAdapter := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + suffix + ".before.cli", Capability: beforeCap.Key,
		Kind: AdapterKindCLI, Command: "aws", Image: "demo/aws-cli:1",
		ArgsTemplate: []string{"before", "--service", "{{input.service}}"}, TimeoutSec: 5,
	})
	writeAdapter := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + suffix + ".write.cli", Capability: writeCap.Key,
		Kind: AdapterKindCLI, Command: "aws", Image: "demo/aws-cli:1",
		ArgsTemplate: []string{"write", "--service", "{{input.service}}", "--desired-count", "{{input.desired_count}}"}, TimeoutSec: 5,
	})
	verifyAdapter := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + suffix + ".verify.cli", Capability: verifyCap.Key,
		Kind: AdapterKindCLI, Command: "aws", Image: "demo/aws-cli:1",
		ArgsTemplate: []string{"verify", "--service", "{{input.service}}"}, TimeoutSec: 5,
	})
	rollbackAdapter := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + suffix + ".rollback.cli", Capability: rollbackCap.Key,
		Kind: AdapterKindCLI, Command: "aws", Image: "demo/aws-cli:1",
		ArgsTemplate: []string{"rollback", "--service", "{{input.service}}", "--desired-count", "{{input.desired_count}}"}, TimeoutSec: 5,
	})
	profile := t5CreateProfile(t, env, actor, suffix+"-prod", "prod",
		[]Binding{
			{Capability: beforeCap.Key, CapabilityVersion: 1, Adapter: beforeAdapter.Key, AdapterVersion: 1},
			{Capability: writeCap.Key, CapabilityVersion: 1, Adapter: writeAdapter.Key, AdapterVersion: 1},
			{Capability: verifyCap.Key, CapabilityVersion: 1, Adapter: verifyAdapter.Key, AdapterVersion: 1},
			{Capability: rollbackCap.Key, CapabilityVersion: 1, Adapter: rollbackAdapter.Key, AdapterVersion: 1},
		}, nil, nil, map[string]any{"allow_write": true})
	doc := map[string]any{
		"api_version": "ops.silphium/v1",
		"key":         env.prefix + suffix + "-pb",
		"name":        suffix + "-pb",
		"inputs": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"service":       map[string]any{"type": "string"},
				"desired_count": map[string]any{"type": "integer"},
			},
			"required": []any{"service", "desired_count"},
		},
		"steps": []any{
			map[string]any{
				"id": "before", "capability": beforeCap.Key, "version": 1,
				"with": map[string]any{"service": "{{params.service}}"},
			},
			map[string]any{
				"id": "write", "capability": writeCap.Key, "version": 1,
				"depends_on": []any{"before"},
				"gate": map[string]any{
					"reason":       "确认生产写入",
					"risk_summary": "写入生产服务期望副本数；批准同时授权验证失败时按剧本回滚到原值。",
				},
				"with": map[string]any{
					"service":       "{{params.service}}",
					"desired_count": "{{params.desired_count}}",
				},
			},
			map[string]any{
				"id": "verify", "capability": verifyCap.Key, "version": 1,
				"depends_on": []any{"write"},
				"expect":     map[string]any{"service.desiredCount": "{{params.desired_count}}"},
				"with":       map[string]any{"service": "{{params.service}}"},
			},
		},
		"on_failure": map[string]any{
			"trigger_steps": []any{"verify"},
			"steps": []any{
				map[string]any{
					"id": "rollback", "capability": rollbackCap.Key, "version": 1,
					"with": map[string]any{
						"service":       "{{params.service}}",
						"desired_count": "{{steps.before.output.service.desiredCount}}",
					},
				},
			},
		},
	}
	pv := t5ConfirmPlaybook(t, env, actor, profile.Key, doc)
	return profile, pv, dockerLog, fakeDocker
}

func t7ApproveInitialGate(t *testing.T, env *opsTestEnv, eng *Engine, runID, approverSession string) {
	t.Helper()
	t6WaitStatus(t, env, runID, RunWaitingGate, 5*time.Second)
	gates, err := env.ops.ListGatesByRun(env.ctx, runID)
	if err != nil {
		t.Fatalf("ListGatesByRun: %v", err)
	}
	if len(gates) != 1 || gates[0].Status != GatePending {
		t.Fatalf("expected one pending gate, got %+v", gates)
	}
	approver := Actor{SessionID: approverSession, TurnID: "turn-t7-approve", BotKey: "ops-bot"}
	if _, err := eng.DecideGate(env.ctx, gates[0].ID, "approve", "批准生产变更", "bob", approver); err != nil {
		t.Fatalf("DecideGate approve: %v", err)
	}
}

func TestT7Scenario13VerificationFailureRollsBackWithEvidence(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := t5Actor()
	profile, pv, dockerLog, fakeDocker := t7RollbackPlaybook(t, env, actor, "t7-rollback", false)
	eng := t6Engine(t, env, ExecutorOptions{DockerSandbox: &DockerSandbox{Binary: fakeDocker}}, t6DefaultOpts())

	run, err := eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key,
		Params:         map[string]any{"service": "svc-a", "desired_count": 3},
		IdempotencyKey: "t7-rollback-idem", Actor: actor,
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	t7ApproveInitialGate(t, env, eng, run.ID, "session-t7-other")
	done := t6WaitTerminal(t, env, run.ID)
	if done.Status != RunRolledBack {
		t.Fatalf("run status = %s, want rolled_back: %+v", done.Status, done)
	}
	if done.FailureStep != "verify" || done.CurrentStep != "rollback" || done.EndedAt == nil {
		t.Fatalf("unexpected rolled_back run metadata: %+v", done)
	}
	if !strings.Contains(done.Summary, "verify") || !strings.Contains(done.Summary, "verification_failed") ||
		!strings.Contains(done.Summary, "回滚") {
		t.Fatalf("rolled_back summary should include failure and rollback: %q", done.Summary)
	}

	gates, err := env.ops.ListGatesByRun(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("ListGatesByRun: %v", err)
	}
	if len(gates) != 1 || gates[0].Status != GateApproved {
		t.Fatalf("production rollback must reuse the original gate without a second gate: %+v", gates)
	}

	steps, err := env.ops.ListStepRuns(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("ListStepRuns: %v", err)
	}
	byID := map[string]StepRun{}
	for _, step := range steps {
		byID[step.StepID] = step
	}
	if byID["before"].Status != StepSucceeded {
		t.Fatalf("before step status = %s, want succeeded: %+v", byID["before"].Status, byID["before"])
	}
	if byID["write"].Status != StepSucceeded {
		t.Fatalf("write step status = %s, want succeeded: %+v", byID["write"].Status, byID["write"])
	}
	if byID["verify"].Status != StepFailed || byID["verify"].ErrorKind != ErrorKindVerification {
		t.Fatalf("verify step should fail verification: %+v", byID["verify"])
	}
	if byID["rollback"].Status != StepRolledBack || byID["rollback"].ErrorKind != "" {
		t.Fatalf("rollback step should complete as rolled_back: %+v", byID["rollback"])
	}
	if len(byID["verify"].EvidenceRefs) == 0 || len(byID["rollback"].EvidenceRefs) == 0 {
		t.Fatalf("failure and rollback evidence refs must both be kept: verify=%+v rollback=%+v", byID["verify"], byID["rollback"])
	}

	evidence, err := env.ops.ListEvidence(env.ctx, run.ID, EvidenceFilter{Limit: 100})
	if err != nil {
		t.Fatalf("ListEvidence: %v", err)
	}
	var verifyStdout, rollbackPlan, rollbackStdout *Evidence
	for i := range evidence {
		item := evidence[i]
		switch {
		case item.StepID == "verify" && item.Kind == EvidenceStdout:
			verifyStdout = &item
		case item.StepID == "rollback" && item.Kind == EvidencePlan:
			rollbackPlan = &item
		case item.StepID == "rollback" && item.Kind == EvidenceStdout:
			rollbackStdout = &item
		}
	}
	if verifyStdout == nil || !strings.Contains(verifyStdout.Content, `"desiredCount":99`) {
		t.Fatalf("verify failure evidence missing or incomplete: %+v", verifyStdout)
	}
	if rollbackPlan == nil || !strings.Contains(rollbackPlan.Content, `"docker_required":true`) {
		t.Fatalf("rollback plan should prove Docker sandbox execution: %+v", rollbackPlan)
	}
	if rollbackStdout == nil || !strings.Contains(rollbackStdout.Content, `"rolledBack":true`) {
		t.Fatalf("rollback success evidence missing: %+v", rollbackStdout)
	}

	rawLog, err := os.ReadFile(dockerLog)
	if err != nil {
		t.Fatalf("read docker log: %v", err)
	}
	logText := string(rawLog)
	if !strings.Contains(logText, " write ") ||
		!strings.Contains(logText, "--desired-count 3") ||
		!strings.Contains(logText, " rollback ") ||
		!strings.Contains(logText, "--desired-count 2") {
		t.Fatalf("rollback should run in Docker with original desired count: %s", logText)
	}
	if strings.Index(logText, " write ") > strings.Index(logText, " rollback ") ||
		strings.Index(logText, " verify ") > strings.Index(logText, " rollback ") {
		t.Fatalf("rollback should execute after verification failure: %s", logText)
	}
	if _, err := env.ops.GetLock(env.ctx, profile.Key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("lock should be released after rollback, err=%v", err)
	}
}

func TestT7RollbackFailureMarksRunFailedNotSuccess(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := t5Actor()
	profile, pv, _, fakeDocker := t7RollbackPlaybook(t, env, actor, "t7-rollback-fail", true)
	eng := t6Engine(t, env, ExecutorOptions{DockerSandbox: &DockerSandbox{Binary: fakeDocker}}, t6DefaultOpts())

	run, err := eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key,
		Params:         map[string]any{"service": "svc-a", "desired_count": 3},
		IdempotencyKey: "t7-rollback-fail-idem", Actor: actor,
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	t7ApproveInitialGate(t, env, eng, run.ID, "session-t7-other")
	done := t6WaitTerminal(t, env, run.ID)
	if done.Status != RunFailed {
		t.Fatalf("rollback failure must mark run failed, got %s: %+v", done.Status, done)
	}
	if done.FailureStep != "rollback" || done.CurrentStep != "rollback" {
		t.Fatalf("failure_step should point to failed rollback step: %+v", done)
	}
	if !strings.Contains(done.Summary, "回滚失败") || !strings.Contains(done.Summary, "rollback") ||
		!strings.Contains(done.Summary, ErrorKindExitNonzero) {
		t.Fatalf("rollback failure summary should include cause: %q", done.Summary)
	}

	steps, err := env.ops.ListStepRuns(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("ListStepRuns: %v", err)
	}
	byID := map[string]StepRun{}
	for _, step := range steps {
		byID[step.StepID] = step
	}
	if byID["verify"].Status != StepFailed || byID["verify"].ErrorKind != ErrorKindVerification {
		t.Fatalf("verify should remain failed: %+v", byID["verify"])
	}
	rollbackStep := byID["rollback"]
	if rollbackStep.Status != StepRollbackFailed || rollbackStep.ErrorKind != ErrorKindExitNonzero ||
		len(rollbackStep.EvidenceRefs) == 0 {
		t.Fatalf("rollback step should record rollback_failed with evidence: %+v", rollbackStep)
	}
	var verifyEvidence, rollbackEvidence bool
	evidence, err := env.ops.ListEvidence(env.ctx, run.ID, EvidenceFilter{Limit: 100})
	if err != nil {
		t.Fatalf("ListEvidence: %v", err)
	}
	for _, item := range evidence {
		if item.StepID == "verify" && item.Kind == EvidenceStdout {
			verifyEvidence = true
		}
		if item.StepID == "rollback" && item.Kind == EvidenceStderr && strings.Contains(item.Content, "rollback boom") {
			rollbackEvidence = true
		}
	}
	if !verifyEvidence || !rollbackEvidence {
		t.Fatalf("both verification failure and rollback failure evidence must be preserved: verify=%v rollback=%v", verifyEvidence, rollbackEvidence)
	}
	if _, err := env.ops.GetLock(env.ctx, profile.Key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("lock should be released after failed rollback, err=%v", err)
	}
}

func TestT7VerificationFailureWithoutRollbackStopsFailed(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := t5Actor()
	script := t5WriteScript(t, "verify-mismatch.sh", `printf '{"accountId":"111122223333"}\n'`)
	cap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + "t7-norollback.check", Effect: EffectRead, Idempotent: true,
	})
	adapter := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + "t7-norollback.check.cli", Capability: cap.Key,
		Kind: AdapterKindCLI, Command: script, TimeoutSec: 5,
	})
	profile := t5CreateProfile(t, env, actor, "t7-norollback-dev", "dev",
		[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
		nil, nil, nil)
	doc := map[string]any{
		"api_version": "ops.silphium/v1",
		"key":         env.prefix + "t7-norollback-pb",
		"name":        "t7-norollback-pb",
		"inputs": map[string]any{
			"type":       "object",
			"properties": map[string]any{"expected_account_id": map[string]any{"type": "string"}},
			"required":   []any{"expected_account_id"},
		},
		"steps": []any{map[string]any{
			"id": "verify", "capability": cap.Key, "version": 1,
			"expect": map[string]any{"accountId": "{{params.expected_account_id}}"},
		}},
	}
	pv := t5ConfirmPlaybook(t, env, actor, profile.Key, doc)
	eng := t6Engine(t, env, ExecutorOptions{}, t6DefaultOpts())

	run, err := eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key,
		Params:         map[string]any{"expected_account_id": "999900001111"},
		IdempotencyKey: "t7-norollback-idem", Actor: actor,
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	done := t6WaitTerminal(t, env, run.ID)
	if done.Status != RunFailed || done.FailureStep != "verify" {
		t.Fatalf("verification failure without rollback should stay failed: %+v", done)
	}
	if !strings.Contains(done.Summary, "verification_failed") || !strings.Contains(done.Summary, "验证失败") {
		t.Fatalf("failure summary should explain verification mismatch: %q", done.Summary)
	}
	steps, err := env.ops.ListStepRuns(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("ListStepRuns: %v", err)
	}
	if len(steps) != 1 || steps[0].Status != StepFailed || steps[0].ErrorKind != ErrorKindVerification ||
		len(steps[0].EvidenceRefs) == 0 {
		t.Fatalf("verify step should fail with evidence refs: %+v", steps)
	}
	if got := t5EvidenceByKind(t, env, run.ID, EvidenceStdout); len(got) != 1 {
		t.Fatalf("expected stdout evidence on verification failure: %+v", got)
	}
}

func TestT7ProductionWriteMissingProtectionRejectedBeforeExecution(t *testing.T) {
	cases := []struct {
		name       string
		wantCode   string
		withGate   bool
		hasImage   bool
		allowWrite bool
	}{
		{name: "missing gate", wantCode: "missing_gate", withGate: false, hasImage: true, allowWrite: true},
		{name: "missing docker", wantCode: "missing_docker", withGate: true, hasImage: false, allowWrite: true},
		{name: "missing write policy", wantCode: "missing_write_policy", withGate: true, hasImage: true, allowWrite: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := openOpsTestEnv(t)
			actor := t5Actor()
			cap := t5RegisterCapability(t, env, actor, Capability{
				Key: env.prefix + "t7-protect.write",
				InputSchema: map[string]any{
					"type":       "object",
					"properties": map[string]any{"target": map[string]any{"type": "string"}},
					"required":   []any{"target"},
				},
				Effect: EffectWrite, Idempotent: false, Risk: "high",
			})
			adapterSpec := Adapter{
				Key: env.prefix + "t7-protect.write.cli", Capability: cap.Key,
				Kind: AdapterKindCLI, Command: "aws", ArgsTemplate: []string{"deploy", "--target", "{{input.target}}"},
				TimeoutSec: 5,
			}
			if tc.hasImage {
				adapterSpec.Image = "demo/aws-cli:1"
			}
			adapter := t5RegisterAdapter(t, env, actor, adapterSpec)
			bindings := []Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}}
			devProfile := t5CreateProfile(t, env, actor, "t7-protect-dev", "dev", bindings, nil, nil, nil)
			prodProfile := t5CreateProfile(t, env, actor, "t7-protect-"+strings.ReplaceAll(tc.name, " ", "-"), "prod",
				bindings, nil, nil, map[string]any{"allow_write": tc.allowWrite})

			step := map[string]any{
				"id": "deploy", "capability": cap.Key, "version": 1,
				"with": map[string]any{"target": "{{params.target}}"},
			}
			if tc.withGate {
				step["gate"] = map[string]any{
					"reason":       "确认生产发布",
					"risk_summary": "写入生产目标；失败时人工恢复。",
				}
			}
			doc := map[string]any{
				"api_version": "ops.silphium/v1",
				"key":         env.prefix + "t7-protect-" + strings.ReplaceAll(tc.name, " ", "-") + "-pb",
				"name":        "protect-pb",
				"inputs": map[string]any{
					"type":       "object",
					"properties": map[string]any{"target": map[string]any{"type": "string"}},
					"required":   []any{"target"},
				},
				"steps": []any{step},
			}
			pv := t5ConfirmPlaybook(t, env, actor, devProfile.Key, doc)
			fakeDocker := t6FakeDocker(t, filepath.Join(t.TempDir(), "docker.log"))
			eng := t6Engine(t, env, ExecutorOptions{DockerSandbox: &DockerSandbox{Binary: fakeDocker}}, t6DefaultOpts())

			_, err := eng.StartRun(env.ctx, StartRunRequest{
				PlaybookKey: pv.PlaybookKey, ProfileKey: prodProfile.Key,
				Params: map[string]any{"target": "svc-a"}, IdempotencyKey: "t7-protect-idem", Actor: actor,
			})
			if err == nil {
				t.Fatalf("StartRun should reject production write missing %s", tc.wantCode)
			}
			if !errors.Is(err, ErrValidation) {
				t.Fatalf("start rejection should wrap ErrValidation: %v", err)
			}
			var preflight *PreflightError
			if !errors.As(err, &preflight) {
				t.Fatalf("start rejection should expose preflight gaps: %v", err)
			}
			found := false
			for _, gap := range preflight.Result.Gaps {
				if gap.Code == tc.wantCode {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("gaps should include %s: %+v", tc.wantCode, preflight.Result.Gaps)
			}
			if got := t6RunCount(t, env); got != 0 {
				t.Fatalf("rejected production write must not create a run, got %d", got)
			}
			events, err := env.ops.ListEvents(env.ctx, EventFilter{Kind: EventStepCreated, Limit: 100})
			if err != nil {
				t.Fatalf("ListEvents: %v", err)
			}
			if len(events) != 0 {
				t.Fatalf("rejected production write must not execute steps: %+v", events)
			}
			if _, err := env.ops.GetLock(env.ctx, prodProfile.Key); !errors.Is(err, ErrNotFound) {
				t.Fatalf("rejected production write must not hold a target lock, err=%v", err)
			}
		})
	}
}
