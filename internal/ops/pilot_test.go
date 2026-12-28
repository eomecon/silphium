package ops

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func t9WriteExecutable(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("write fake executable %s: %v", name, err)
	}
	return path
}

func t9FixtureProfile(t *testing.T, env *opsTestEnv, actor Actor, keySuffix, envName string, policy map[string]any) Profile {
	t.Helper()
	profile, err := env.ops.CreateProfile(env.ctx, Profile{
		Key:       env.prefix + keySuffix,
		Project:   "t9-pilot",
		Env:       envName,
		Bindings:  awsFixtureBindings(),
		Vars:      map[string]any{"AWS_PROFILE": "t9-pilot"},
		Policy:    policy,
		CreatedBy: "alice",
	}, actor)
	if err != nil {
		t.Fatalf("CreateProfile %s: %v", keySuffix, err)
	}
	return profile
}

func t9ConfirmFixturePlaybook(t *testing.T, env *opsTestEnv, actor Actor, profileKey, fixture string) PlaybookVersion {
	t.Helper()
	draft, err := env.ops.CreatePlaybookDraft(env.ctx, fixturePlaybookRaw(t, fixture), actor)
	if err != nil {
		t.Fatalf("CreatePlaybookDraft %s: %v", fixture, err)
	}
	validation, err := env.ops.ValidatePlaybookDefinition(env.ctx, mustPlaybookDefinition(t, draft), profileKey)
	if err != nil {
		t.Fatalf("ValidatePlaybookDefinition %s: %v", fixture, err)
	}
	if !validation.OK || len(validation.Issues) != 0 {
		t.Fatalf("剧本 %s 校验未通过: %+v", fixture, validation)
	}
	confirmed, err := env.ops.ConfirmPlaybookDraft(env.ctx, draft.PlaybookKey, draft.Version, draft.Rev, profileKey, "alice", actor)
	if err != nil {
		t.Fatalf("ConfirmPlaybookDraft %s: %v", fixture, err)
	}
	return confirmed
}

func mustPlaybookDefinition(t *testing.T, pv PlaybookVersion) PlaybookDefinition {
	t.Helper()
	def, err := parseStoredPlaybookDocument(pv.Definition)
	if err != nil {
		t.Fatalf("parse stored playbook definition: %v", err)
	}
	return def
}

func t9InstallFakeAWS(t *testing.T, statePath string) {
	t.Helper()
	dir := t.TempDir()
	script := strings.NewReplacer("__STATE__", statePath).Replace(`
case " $* " in
  *" sts get-caller-identity "*)
    printf '{"Account":"123456789012","Arn":"arn:aws:iam::123456789012:user/t9","UserId":"AIDAT9"}\n'
    exit 0
    ;;
  *" s3api list-buckets "*)
    printf '{"Buckets":[{"Name":"t9-pilot-bucket"}]}\n'
    exit 0
    ;;
  *" ecs describe-services "*)
    count=2
    if [ -f "__STATE__" ]; then IFS= read -r count < "__STATE__"; fi
    printf '{"services":[{"desiredCount":%s,"serviceName":"svc-a"}]}\n' "$count"
    exit 0
    ;;
esac
printf '{}\n'
`)
	t9WriteExecutable(t, dir, "aws", script)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func t9InstallFakeDocker(t *testing.T, statePath, logPath string) string {
	t.Helper()
	dir := t.TempDir()
	callsPath := filepath.Join(dir, "calls.log")
	script := strings.NewReplacer(
		"__STATE__", statePath,
		"__LOG__", logPath,
		"__CALLS__", callsPath,
	).Replace(`
if [ "$1" = "info" ]; then
  printf 'fake-docker-27\n'
  exit 0
fi
if [ "$1" = "run" ]; then
  printf '%s\n' "$*" >> "__LOG__"
  case " $* " in
    *" update-service "*)
      count=""
      prev=""
      for arg in "$@"; do
        if [ "$prev" = "--desired-count" ]; then count="$arg"; fi
        prev="$arg"
      done
      calls=0
      if [ -f "__CALLS__" ]; then IFS= read -r calls < "__CALLS__"; fi
      calls=$((calls + 1))
      printf '%s' "$calls" > "__CALLS__"
      if [ "$calls" -eq 1 ]; then
        printf '99' > "__STATE__"
      else
        printf '%s' "$count" > "__STATE__"
      fi
      printf '{"service":{"desiredCount":%s}}\n' "$count"
      exit 0
      ;;
    *" describe-services "*)
      count=2
      if [ -f "__STATE__" ]; then IFS= read -r count < "__STATE__"; fi
      printf '{"services":[{"desiredCount":%s}]}\n' "$count"
      exit 0
      ;;
  esac
  printf '{}\n'
  exit 0
fi
exit 0
`)
	path := t9WriteExecutable(t, dir, "docker", script)
	return path
}

func t9StepRunsByID(t *testing.T, env *opsTestEnv, runID string) map[string]StepRun {
	t.Helper()
	steps, err := env.ops.ListStepRuns(env.ctx, runID)
	if err != nil {
		t.Fatalf("ListStepRuns: %v", err)
	}
	out := make(map[string]StepRun, len(steps))
	for _, step := range steps {
		out[step.StepID] = step
	}
	return out
}

func TestT9PilotReadOnlyPreflightFixture(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := Actor{SessionID: "session-t9-preflight", TurnID: "turn-t9-preflight", BotKey: "ops-bot"}
	if _, err := env.ops.RegisterPackage(env.ctx, loadFixtureOpsPackage(t), actor); err != nil {
		t.Fatalf("RegisterPackage: %v", err)
	}
	profile := t9FixtureProfile(t, env, actor, "preflight-dev", "dev", nil)
	pv := t9ConfirmFixturePlaybook(t, env, actor, profile.Key, "aws-account-preflight.json")

	statePath := filepath.Join(t.TempDir(), "ecs-state")
	if err := os.WriteFile(statePath, []byte("2"), 0o600); err != nil {
		t.Fatalf("write state: %v", err)
	}
	t9InstallFakeAWS(t, statePath)

	eng := t6Engine(t, env, ExecutorOptions{}, t6DefaultOpts())
	started, err := eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key,
		Params:         map[string]any{"expected_account_id": "123456789012"},
		IdempotencyKey: "t9-preflight-idem", Actor: actor,
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	done := t6WaitTerminal(t, env, started.ID)
	if done.Status != RunSucceeded {
		t.Fatalf("read-only preflight status = %s, want succeeded: %+v", done.Status, done)
	}
	if done.PlaybookKey != pv.PlaybookKey || done.PlaybookVersion != pv.Version {
		t.Fatalf("run pinned %s@%d, want %s@%d", done.PlaybookKey, done.PlaybookVersion, pv.PlaybookKey, pv.Version)
	}

	steps := t9StepRunsByID(t, env, done.ID)
	if len(steps) != 2 {
		t.Fatalf("preflight step count = %d, want 2: %+v", len(steps), steps)
	}
	for _, id := range []string{"caller", "buckets"} {
		step, ok := steps[id]
		if !ok || step.Status != StepSucceeded || len(step.EvidenceRefs) == 0 {
			t.Fatalf("step %s not succeeded with evidence: %+v", id, step)
		}
	}
	stdout := t5EvidenceByKind(t, env, done.ID, EvidenceStdout)
	if len(stdout) != 2 {
		t.Fatalf("stdout evidence count = %d, want 2", len(stdout))
	}
	combined := stdout[0].Content + "\n" + stdout[1].Content
	for _, want := range []string{`"Account":"123456789012"`, "t9-pilot-bucket"} {
		if !strings.Contains(combined, want) {
			t.Fatalf("stdout evidence missing %q: %s", want, combined)
		}
	}
	if _, err := env.ops.GetLock(env.ctx, profile.Key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("read-only preflight must not hold a write lock, err=%v", err)
	}
	events, err := env.ops.ListEvents(env.ctx, EventFilter{RunID: done.ID, Limit: 100})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	foundStarted := false
	for _, ev := range events {
		if ev.Kind == EventRunStarted && ev.Actor.SessionID == actor.SessionID {
			foundStarted = true
			break
		}
	}
	if !foundStarted {
		t.Fatalf("run events should include %s with starter actor: %+v", EventRunStarted, events)
	}
}

func TestT9PilotNonProdGuardedWriteRollbackFixture(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := Actor{SessionID: "session-t9-write", TurnID: "turn-t9-write", BotKey: "ops-bot"}
	if _, err := env.ops.RegisterPackage(env.ctx, loadFixtureOpsPackage(t), actor); err != nil {
		t.Fatalf("RegisterPackage: %v", err)
	}
	profile := t9FixtureProfile(t, env, actor, "write-dev", "dev", map[string]any{
		"allow_write":  true,
		"docker_image": "demo/aws-cli:1",
	})
	pv := t9ConfirmFixturePlaybook(t, env, actor, profile.Key, "aws-ecs-guarded-scale.json")

	statePath := filepath.Join(t.TempDir(), "ecs-state")
	if err := os.WriteFile(statePath, []byte("2"), 0o600); err != nil {
		t.Fatalf("write state: %v", err)
	}
	dockerLog := filepath.Join(t.TempDir(), "docker-runs.log")
	t9InstallFakeAWS(t, statePath)
	fakeDocker := t9InstallFakeDocker(t, statePath, dockerLog)

	eng := t6Engine(t, env, ExecutorOptions{DockerSandbox: &DockerSandbox{Binary: fakeDocker}}, t6DefaultOpts())
	started, err := eng.StartRun(env.ctx, StartRunRequest{
		PlaybookKey: pv.PlaybookKey, ProfileKey: profile.Key,
		Params: map[string]any{
			"cluster": "t9-cluster", "service": "svc-a", "desired_count": 3,
		},
		IdempotencyKey: "t9-write-idem", Actor: actor,
	})
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	waiting := t6WaitStatus(t, env, started.ID, RunWaitingGate, 5*time.Second)
	if waiting.CurrentStep != "scale" {
		t.Fatalf("waiting current_step = %q, want scale", waiting.CurrentStep)
	}
	stepsBefore := t9StepRunsByID(t, env, started.ID)
	if before, ok := stepsBefore["before"]; !ok || before.Status != StepSucceeded {
		t.Fatalf("before step should finish before gate: %+v", stepsBefore)
	}
	if _, ok := stepsBefore["scale"]; ok {
		t.Fatalf("scale step must not run before gate approval: %+v", stepsBefore)
	}
	lock, err := env.ops.GetLock(env.ctx, profile.Key)
	if err != nil || lock.RunID != started.ID {
		t.Fatalf("waiting write run should hold profile lock: lock=%+v err=%v", lock, err)
	}

	gates, err := env.ops.ListGatesByRun(env.ctx, started.ID)
	if err != nil {
		t.Fatalf("ListGatesByRun: %v", err)
	}
	if len(gates) != 1 || gates[0].Status != GatePending || gates[0].StepID != "scale" {
		t.Fatalf("expected one pending gate on scale: %+v", gates)
	}
	approver := Actor{SessionID: "session-t9-approver", TurnID: "turn-t9-approve", BotKey: "ops-bot"}
	decided, err := eng.DecideGate(env.ctx, gates[0].ID, "approve", "T9 试点批准", "bob", approver)
	if err != nil {
		t.Fatalf("DecideGate approve: %v", err)
	}
	if decided.Status != GateApproved || decided.DecidedBy != "bob" || decided.Comment != "T9 试点批准" {
		t.Fatalf("unexpected approved gate: %+v", decided)
	}

	done := t6WaitTerminal(t, env, started.ID)
	if done.Status != RunRolledBack {
		t.Fatalf("guarded write status = %s, want rolled_back: %+v", done.Status, done)
	}
	if done.FailureStep != "verify" || done.CurrentStep != "rollback" || done.EndedAt == nil {
		t.Fatalf("unexpected rolled_back metadata: %+v", done)
	}
	if !strings.Contains(done.Summary, "verify") || !strings.Contains(done.Summary, "回滚") {
		t.Fatalf("run summary should mention verify failure and rollback: %q", done.Summary)
	}

	steps := t9StepRunsByID(t, env, done.ID)
	if len(steps) != 4 {
		t.Fatalf("guarded write step count = %d, want 4: %+v", len(steps), steps)
	}
	if steps["before"].Status != StepSucceeded || steps["scale"].Status != StepSucceeded {
		t.Fatalf("before/scale should succeed: before=%+v scale=%+v", steps["before"], steps["scale"])
	}
	if steps["verify"].Status != StepFailed || steps["verify"].ErrorKind != ErrorKindVerification {
		t.Fatalf("verify should fail verification: %+v", steps["verify"])
	}
	if steps["rollback"].Status != StepRolledBack || steps["rollback"].ErrorKind != "" {
		t.Fatalf("rollback should succeed: %+v", steps["rollback"])
	}

	gates, err = env.ops.ListGatesByRun(env.ctx, done.ID)
	if err != nil {
		t.Fatalf("ListGatesByRun after rollback: %v", err)
	}
	if len(gates) != 1 || gates[0].Status != GateApproved {
		t.Fatalf("rollback must reuse the approved gate: %+v", gates)
	}
	gateEvents, err := env.ops.ListEvents(env.ctx, EventFilter{RunID: done.ID, Kind: EventGateDecided, Limit: 100})
	if err != nil {
		t.Fatalf("ListEvents gate decided: %v", err)
	}
	if len(gateEvents) != 1 || gateEvents[0].Actor.SessionID != approver.SessionID {
		t.Fatalf("gate decision event should carry approver session: %+v", gateEvents)
	}

	plan := t5EvidenceByKind(t, env, done.ID, EvidencePlan)
	foundDockerPlan := false
	for _, ev := range plan {
		if strings.Contains(ev.Content, `"docker_required":true`) && strings.Contains(ev.Content, `"sandbox":"docker"`) {
			foundDockerPlan = true
			break
		}
	}
	if !foundDockerPlan {
		t.Fatalf("write/rollback plan evidence should record Docker sandbox: %+v", plan)
	}
	stdout := t5EvidenceByKind(t, env, done.ID, EvidenceStdout)
	foundVerifyFailure := false
	foundRollbackCount := false
	for _, ev := range stdout {
		if strings.Contains(ev.Content, `"desiredCount":99`) {
			foundVerifyFailure = true
		}
		if strings.Contains(ev.Content, `"desiredCount":2`) {
			foundRollbackCount = true
		}
	}
	if !foundVerifyFailure || !foundRollbackCount {
		t.Fatalf("stdout evidence should show failed verification (99) and rollback (2): %+v", stdout)
	}

	state, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	if strings.TrimSpace(string(state)) != "2" {
		t.Fatalf("state after rollback = %q, want 2", strings.TrimSpace(string(state)))
	}
	logBytes, err := os.ReadFile(dockerLog)
	if err != nil {
		t.Fatalf("read docker log: %v", err)
	}
	logText := string(logBytes)
	if strings.Count(logText, "update-service") != 2 ||
		!strings.Contains(logText, "--desired-count 3") ||
		!strings.Contains(logText, "--desired-count 2") {
		t.Fatalf("docker log should contain write(3) then rollback(2): %s", logText)
	}
	if strings.Index(logText, "--desired-count 3") > strings.Index(logText, "--desired-count 2") {
		t.Fatalf("rollback update must occur after the guarded write: %s", logText)
	}
	if _, err := env.ops.GetLock(env.ctx, profile.Key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("lock should be released after rollback, err=%v", err)
	}
}
