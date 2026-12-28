package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func t5Actor() Actor {
	return Actor{SessionID: "session-t5", TurnID: "turn-t5", BotKey: "ops-bot"}
}

func t5WriteScript(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("write script %s: %v", name, err)
	}
	return path
}

func t5RegisterCapability(t *testing.T, env *opsTestEnv, actor Actor, c Capability) Capability {
	t.Helper()
	if c.Version == 0 {
		c.Version = 1
	}
	if c.Name == "" {
		c.Name = c.Key
	}
	if c.Description == "" {
		c.Description = "T5 test capability " + c.Key
	}
	if c.Effect == "" {
		c.Effect = EffectRead
	}
	if c.Risk == "" {
		c.Risk = "low"
	}
	if c.TimeoutSec == 0 {
		c.TimeoutSec = 5
	}
	created, err := env.ops.RegisterCapability(env.ctx, c, actor)
	if err != nil {
		t.Fatalf("RegisterCapability %s: %v", c.Key, err)
	}
	return created
}

func t5RegisterAdapter(t *testing.T, env *opsTestEnv, actor Actor, a Adapter) Adapter {
	t.Helper()
	if a.Version == 0 {
		a.Version = 1
	}
	if a.CapabilityVersion == 0 {
		a.CapabilityVersion = 1
	}
	if a.ArgsTemplate == nil {
		a.ArgsTemplate = []string{}
	}
	if a.EnvAllowlist == nil {
		a.EnvAllowlist = []string{}
	}
	if a.TimeoutSec == 0 {
		a.TimeoutSec = 5
	}
	created, err := env.ops.RegisterAdapter(env.ctx, a, actor)
	if err != nil {
		t.Fatalf("RegisterAdapter %s: %v", a.Key, err)
	}
	return created
}

func t5CreateProfile(t *testing.T, env *opsTestEnv, actor Actor, suffix, envName string, bindings []Binding, vars map[string]any, secretRefs map[string]string, policy map[string]any) Profile {
	t.Helper()
	if envName == "" {
		envName = "dev"
	}
	profile, err := env.ops.CreateProfile(env.ctx, Profile{
		Key:        env.prefix + suffix,
		Project:    "demo",
		Env:        envName,
		Bindings:   bindings,
		Vars:       vars,
		SecretRefs: secretRefs,
		Policy:     policy,
		CreatedBy:  "alice",
	}, actor)
	if err != nil {
		t.Fatalf("CreateProfile %s: %v", suffix, err)
	}
	return profile
}

func t5PlaybookDoc(env *opsTestEnv, name, capabilityKey string, with, inputs map[string]any) map[string]any {
	step := map[string]any{
		"id":         "run",
		"capability": capabilityKey,
		"version":    1,
	}
	if len(with) > 0 {
		step["with"] = with
	}
	doc := map[string]any{
		"api_version": "ops.silphium/v1",
		"key":         env.prefix + name,
		"name":        name,
		"steps":       []any{step},
	}
	if len(inputs) > 0 {
		doc["inputs"] = inputs
	}
	return doc
}

func t5ConfirmPlaybook(t *testing.T, env *opsTestEnv, actor Actor, profileKey string, doc map[string]any) PlaybookVersion {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal playbook doc: %v", err)
	}
	draft, err := env.ops.CreatePlaybookDraft(env.ctx, raw, actor)
	if err != nil {
		t.Fatalf("CreatePlaybookDraft: %v", err)
	}
	confirmed, err := env.ops.ConfirmPlaybookDraft(env.ctx, draft.PlaybookKey, draft.Version, draft.Rev, profileKey, "alice", actor)
	if err != nil {
		t.Fatalf("ConfirmPlaybookDraft %s: %v", draft.PlaybookKey, err)
	}
	return confirmed
}

func t5CreateRun(t *testing.T, env *opsTestEnv, actor Actor, pv PlaybookVersion, profile Profile, params map[string]any, idem string) Run {
	t.Helper()
	run, err := env.ops.CreateRun(env.ctx, Run{
		PlaybookKey:     pv.PlaybookKey,
		PlaybookVersion: pv.Version,
		ProfileKey:      profile.Key,
		ProfileSnapshot: SnapshotProfile(profile),
		Params:          params,
		Status:          RunRunning,
		IdempotencyKey:  env.prefix + idem,
	}, actor)
	if err != nil {
		t.Fatalf("CreateRun %s: %v", idem, err)
	}
	return run
}

func t5EvidenceByKind(t *testing.T, env *opsTestEnv, runID, kind string) []Evidence {
	t.Helper()
	items, err := env.ops.ListEvidence(env.ctx, runID, EvidenceFilter{Limit: 100})
	if err != nil {
		t.Fatalf("ListEvidence: %v", err)
	}
	var out []Evidence
	for _, item := range items {
		if item.Kind == kind {
			out = append(out, item)
		}
	}
	return out
}

func t5AssertNoSecret(t *testing.T, label, content, secret string) {
	t.Helper()
	if strings.Contains(content, secret) {
		t.Fatalf("%s 不应包含密钥 %q: %s", label, secret, content)
	}
}

func TestT5LocalCLINoShellEnvAllowlistWorkdirAndRedaction(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := t5Actor()
	secret := "sup3r-secret-token-123"
	t.Setenv("T5_SECRET", secret)
	t.Setenv("T5_OTHER", "host-other")

	script := t5WriteScript(t, "inspect.sh", `
printf '{"arg":"%s","secret":"%s","allowed":"%s","other":"%s","pwd":"%s"}\n' "$1" "$T5_SECRET" "$T5_ALLOWED" "${T5_OTHER-unset}" "$PWD"
`)
	cap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + "local.echo", InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"arg": map[string]any{"type": "string"}},
			"required":   []any{"arg"},
		},
		Effect: EffectRead, Idempotent: true,
	})
	adapter := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + "local.echo.cli", Capability: cap.Key, Kind: AdapterKindCLI,
		Command: script, ArgsTemplate: []string{"{{input.arg}}"},
		EnvAllowlist: []string{"T5_SECRET", "T5_ALLOWED"}, Workdir: "temp",
		TimeoutSec: 5, MaxOutputBytes: 4096,
	})
	profile := t5CreateProfile(t, env, actor, "local-profile", "dev",
		[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
		map[string]any{"T5_ALLOWED": "allowed-value", "T5_OTHER": "profile-other"},
		map[string]string{"t5_secret": "env://T5_SECRET"}, nil)

	injectedArg := `--flag; echo INJECTED $(touch /tmp/t5-pwned)`
	doc := t5PlaybookDoc(env, "local-cli", cap.Key,
		map[string]any{"arg": "{{params.arg}}"},
		map[string]any{
			"type":       "object",
			"properties": map[string]any{"arg": map[string]any{"type": "string"}},
			"required":   []any{"arg"},
		})
	pv := t5ConfirmPlaybook(t, env, actor, profile.Key, doc)

	ex := NewExecutor(env.ops, ExecutorOptions{WorkRoot: t.TempDir()})
	preflight, err := ex.PreflightRun(env.ctx, PreflightRequest{
		PlaybookKey: pv.PlaybookKey, PlaybookVersion: pv.Version,
		ProfileKey: profile.Key, Params: map[string]any{"arg": injectedArg},
	})
	if err != nil || !preflight.OK() {
		t.Fatalf("PreflightRun read step: err=%v result=%+v", err, preflight)
	}
	if preflight.NeedsDocker {
		t.Fatalf("本地只读步骤不应要求 Docker: %+v", preflight)
	}

	run := t5CreateRun(t, env, actor, pv, profile, map[string]any{"arg": injectedArg}, "local-run")
	res, err := ex.ExecuteStep(env.ctx, StepRequest{RunID: run.ID, StepID: "run", Actor: actor})
	if err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	if !res.Succeeded || res.StepRun.Status != StepSucceeded || res.Sandbox != "local" {
		t.Fatalf("unexpected step result: %+v", res)
	}
	if res.StepRun.Adapter != adapter.Key || res.StepRun.AdapterVersion != 1 {
		t.Fatalf("step run adapter = %s@%d, want %s@1", res.StepRun.Adapter, res.StepRun.AdapterVersion, adapter.Key)
	}
	out, ok := res.Output.(map[string]any)
	if !ok {
		t.Fatalf("output = %#v, want JSON object", res.Output)
	}
	if out["arg"] != injectedArg {
		t.Fatalf("arg was interpreted by shell: got %q want %q", out["arg"], injectedArg)
	}
	if out["secret"] != secret {
		t.Fatalf("secret env not passed as configured: %#v", out["secret"])
	}
	if out["allowed"] != "allowed-value" {
		t.Fatalf("allowed profile var not passed: %#v", out["allowed"])
	}
	if out["other"] != "unset" {
		t.Fatalf("non-allowlisted env leaked into sandbox: %#v", out["other"])
	}
	pwd, _ := out["pwd"].(string)
	if pwd == "" {
		t.Fatalf("script did not report workdir")
	}
	cwd, _ := os.Getwd()
	if pwd == cwd {
		t.Fatalf("sandbox did not use a temporary workdir: %s", pwd)
	}
	if _, err := os.Stat(pwd); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary workdir %s should be removed after run, stat err=%v", pwd, err)
	}

	if res.Summary == "" || strings.Contains(res.Summary, secret) || !strings.Contains(res.Summary, RedactedMarker) {
		t.Fatalf("step summary should be redacted: %q", res.Summary)
	}
	evidence, err := env.ops.ListEvidence(env.ctx, run.ID, EvidenceFilter{Limit: 100})
	if err != nil {
		t.Fatalf("ListEvidence: %v", err)
	}
	if len(evidence) != 2 {
		t.Fatalf("evidence count = %d, want plan+stdout: %+v", len(evidence), evidence)
	}
	plan := t5EvidenceByKind(t, env, run.ID, EvidencePlan)
	stdout := t5EvidenceByKind(t, env, run.ID, EvidenceStdout)
	if len(plan) != 1 || len(stdout) != 1 {
		t.Fatalf("evidence kinds unexpected: plan=%d stdout=%d", len(plan), len(stdout))
	}
	t5AssertNoSecret(t, "plan evidence", plan[0].Content, secret)
	t5AssertNoSecret(t, "stdout evidence", stdout[0].Content, secret)
	if !strings.Contains(plan[0].Content, `"env_names"`) || !strings.Contains(plan[0].Content, "T5_SECRET") {
		t.Fatalf("plan evidence should list env names, got %s", plan[0].Content)
	}
	if !stdout[0].Truncated && len(stdout[0].Content) >= len(secret) && !strings.Contains(stdout[0].Content, RedactedMarker) {
		t.Fatalf("stdout evidence should be redacted: %s", stdout[0].Content)
	}
	if stdout[0].ContentSHA256 != sha256Hex(stdout[0].Content) {
		t.Fatalf("stdout evidence sha mismatch")
	}
	reloaded, err := env.ops.GetStepRun(env.ctx, run.ID, "run", 1)
	if err != nil {
		t.Fatalf("GetStepRun: %v", err)
	}
	t5AssertNoSecret(t, "step summary", reloaded.OutputSummary, secret)
	t5AssertNoSecret(t, "step checkpoint", fmt.Sprintf("%v", reloaded.Checkpoint), secret)
	if len(reloaded.EvidenceRefs) != 2 {
		t.Fatalf("step evidence refs = %v", reloaded.EvidenceRefs)
	}
}

func TestT5CLITimeoutAndOutputLimit(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		env := openOpsTestEnv(t)
		actor := t5Actor()
		script := t5WriteScript(t, "slow.sh", "exec /bin/sleep 5")
		cap := t5RegisterCapability(t, env, actor, Capability{
			Key: env.prefix + "slow", Effect: EffectRead, Idempotent: true,
		})
		adapter := t5RegisterAdapter(t, env, actor, Adapter{
			Key: env.prefix + "slow.cli", Capability: cap.Key, Kind: AdapterKindCLI,
			Command: script, TimeoutSec: 1,
		})
		profile := t5CreateProfile(t, env, actor, "slow-profile", "dev",
			[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
			nil, nil, nil)
		pv := t5ConfirmPlaybook(t, env, actor, profile.Key, t5PlaybookDoc(env, "slow-pb", cap.Key, nil, nil))
		run := t5CreateRun(t, env, actor, pv, profile, nil, "slow-run")
		ex := NewExecutor(env.ops, ExecutorOptions{WorkRoot: t.TempDir()})
		start := time.Now()
		res, err := ex.ExecuteStep(env.ctx, StepRequest{RunID: run.ID, StepID: "run", Actor: actor})
		elapsed := time.Since(start)
		var execErr *ExecutionError
		if !errors.As(err, &execErr) || execErr.Kind != ErrorKindTimeout {
			t.Fatalf("timeout error = %v, want kind timeout", err)
		}
		if elapsed > 4*time.Second {
			t.Fatalf("timeout took too long: %s", elapsed)
		}
		if res.Succeeded || res.StepRun.Status != StepFailed || res.StepRun.ErrorKind != ErrorKindTimeout || !res.Retryable {
			t.Fatalf("unexpected timeout step result: %+v", res)
		}
		if res.StepRun.Checkpoint["timed_out"] != true {
			t.Fatalf("checkpoint timed_out = %#v", res.StepRun.Checkpoint)
		}
	})

	t.Run("output limit", func(t *testing.T) {
		env := openOpsTestEnv(t)
		actor := t5Actor()
		script := t5WriteScript(t, "loud.sh", `
i=0
while [ "$i" -lt 200 ]; do
  printf '0123456789'
  i=$((i+1))
done
`)
		cap := t5RegisterCapability(t, env, actor, Capability{
			Key: env.prefix + "loud", Effect: EffectRead, Idempotent: true,
		})
		adapter := t5RegisterAdapter(t, env, actor, Adapter{
			Key: env.prefix + "loud.cli", Capability: cap.Key, Kind: AdapterKindCLI,
			Command: script, TimeoutSec: 5, MaxOutputBytes: 64,
		})
		profile := t5CreateProfile(t, env, actor, "loud-profile", "dev",
			[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
			nil, nil, nil)
		pv := t5ConfirmPlaybook(t, env, actor, profile.Key, t5PlaybookDoc(env, "loud-pb", cap.Key, nil, nil))
		run := t5CreateRun(t, env, actor, pv, profile, nil, "loud-run")
		ex := NewExecutor(env.ops, ExecutorOptions{WorkRoot: t.TempDir()})
		res, err := ex.ExecuteStep(env.ctx, StepRequest{RunID: run.ID, StepID: "run", Actor: actor})
		var execErr *ExecutionError
		if !errors.As(err, &execErr) || execErr.Kind != ErrorKindOutputLimit {
			t.Fatalf("output limit error = %v, want kind output_limit", err)
		}
		if res.Succeeded || res.StepRun.Status != StepFailed || res.StepRun.ErrorKind != ErrorKindOutputLimit || !res.Retryable {
			t.Fatalf("unexpected output limit result: %+v", res)
		}
		if res.StepRun.Checkpoint["output_limit_exceeded"] != true {
			t.Fatalf("checkpoint output_limit_exceeded = %#v", res.StepRun.Checkpoint)
		}
		stdout := t5EvidenceByKind(t, env, run.ID, EvidenceStdout)
		if len(stdout) != 1 || len(stdout[0].Content) > 64 || !stdout[0].Truncated {
			t.Fatalf("stdout evidence should be capped and truncated: %+v", stdout)
		}
	})

	t.Run("non-idempotent exit is not retryable", func(t *testing.T) {
		env := openOpsTestEnv(t)
		actor := t5Actor()
		script := t5WriteScript(t, "fail.sh", "printf 'boom\\n'; exit 3")
		cap := t5RegisterCapability(t, env, actor, Capability{
			Key: env.prefix + "fail", Effect: EffectRead, Idempotent: false,
		})
		adapter := t5RegisterAdapter(t, env, actor, Adapter{
			Key: env.prefix + "fail.cli", Capability: cap.Key, Kind: AdapterKindCLI,
			Command: script, TimeoutSec: 5,
		})
		profile := t5CreateProfile(t, env, actor, "fail-profile", "dev",
			[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
			nil, nil, nil)
		pv := t5ConfirmPlaybook(t, env, actor, profile.Key, t5PlaybookDoc(env, "fail-pb", cap.Key, nil, nil))
		run := t5CreateRun(t, env, actor, pv, profile, nil, "fail-run")
		ex := NewExecutor(env.ops, ExecutorOptions{WorkRoot: t.TempDir()})
		res, err := ex.ExecuteStep(env.ctx, StepRequest{RunID: run.ID, StepID: "run", Actor: actor})
		var execErr *ExecutionError
		if !errors.As(err, &execErr) || execErr.Kind != ErrorKindExitNonzero || execErr.ExitCode != 3 {
			t.Fatalf("exit error = %v, want exit_nonzero code 3", err)
		}
		if res.Retryable || res.StepRun.ErrorKind != ErrorKindExitNonzero || res.StepRun.Status != StepFailed {
			t.Fatalf("non-idempotent failure should not be retryable: %+v", res)
		}
		if res.Summary != "命令退出码 3" {
			t.Fatalf("summary = %q", res.Summary)
		}
	})
}

func TestScenario17ReadEvidenceIsRedacted(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := t5Actor()
	secret := "config-secret-value-xyz"
	script := t5WriteScript(t, "leak.sh", `
printf 'err token=%s\n' "$T5_SECRET" >&2
printf '{"echo":"%s","ok":true}\n' "$T5_SECRET"
`)
	cap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + "leak", Effect: EffectRead, Idempotent: true,
	})
	adapter := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + "leak.cli", Capability: cap.Key, Kind: AdapterKindCLI,
		Command: script, EnvAllowlist: []string{"T5_SECRET"}, TimeoutSec: 5,
	})
	profile := t5CreateProfile(t, env, actor, "leak-profile", "dev",
		[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
		nil, map[string]string{"t5_secret": "local_secret_key"}, nil)
	pv := t5ConfirmPlaybook(t, env, actor, profile.Key, t5PlaybookDoc(env, "leak-pb", cap.Key, nil, nil))
	run := t5CreateRun(t, env, actor, pv, profile, nil, "leak-run")
	ex := NewExecutor(env.ops, ExecutorOptions{
		SecretResolver: NewLocalSecretResolver(map[string]string{"local_secret_key": secret}),
		WorkRoot:       t.TempDir(),
	})
	res, err := ex.ExecuteStep(env.ctx, StepRequest{RunID: run.ID, StepID: "run", Actor: actor})
	if err != nil || !res.Succeeded {
		t.Fatalf("ExecuteStep: res=%+v err=%v", res, err)
	}
	out, ok := res.Output.(map[string]any)
	if !ok || out["echo"] != secret {
		t.Fatalf("in-memory output = %#v, want echo secret", res.Output)
	}
	t5AssertNoSecret(t, "step summary", res.Summary, secret)
	if !strings.Contains(res.Summary, RedactedMarker) {
		t.Fatalf("step summary should contain redaction marker: %q", res.Summary)
	}
	evidence, err := env.ops.ListEvidence(env.ctx, run.ID, EvidenceFilter{Limit: 100})
	if err != nil {
		t.Fatalf("ListEvidence: %v", err)
	}
	if len(evidence) != 3 {
		t.Fatalf("evidence count = %d, want plan+stdout+stderr: %+v", len(evidence), evidence)
	}
	for _, ev := range evidence {
		t5AssertNoSecret(t, "evidence "+ev.Kind, ev.Content, secret)
		switch ev.Kind {
		case EvidenceStdout, EvidenceStderr:
			if !strings.Contains(ev.Content, RedactedMarker) {
				t.Fatalf("evidence %s should contain redaction marker: %s", ev.Kind, ev.Content)
			}
			if ev.Kind == EvidenceStdout && ev.ContentSHA256 != sha256Hex(ev.Content) {
				t.Fatalf("stdout evidence sha mismatch")
			}
		case EvidencePlan:
			if ev.MediaType != "application/json" {
				t.Fatalf("plan media type = %q", ev.MediaType)
			}
		}
		readBack, err := env.ops.GetEvidence(env.ctx, ev.ID)
		if err != nil {
			t.Fatalf("GetEvidence %s: %v", ev.ID, err)
		}
		t5AssertNoSecret(t, "read back evidence "+ev.Kind, readBack.Content, secret)
	}
	events := countEvents(t, env, EventFilter{RunID: run.ID})
	rawEvents, err := json.Marshal(events)
	if err != nil {
		t.Fatalf("marshal events: %v", err)
	}
	t5AssertNoSecret(t, "events", string(rawEvents), secret)
	stepRun, err := env.ops.GetStepRun(env.ctx, run.ID, "run", 1)
	if err != nil {
		t.Fatalf("GetStepRun: %v", err)
	}
	t5AssertNoSecret(t, "stored step summary", stepRun.OutputSummary, secret)
	t5AssertNoSecret(t, "stored step checkpoint", fmt.Sprintf("%v", stepRun.Checkpoint), secret)
}

func TestT5EvidenceLimitsAndFailuresNeverStoreRaw(t *testing.T) {
	t.Run("evidence and summary limits", func(t *testing.T) {
		env := openOpsTestEnv(t)
		actor := t5Actor()
		script := t5WriteScript(t, "large.sh", `
printf '{"value":"'
i=0
while [ "$i" -lt 60 ]; do
  printf 'abcdefghij'
  i=$((i+1))
done
printf '"}\n'
`)
		cap := t5RegisterCapability(t, env, actor, Capability{
			Key: env.prefix + "large", Effect: EffectRead, Idempotent: true,
		})
		adapter := t5RegisterAdapter(t, env, actor, Adapter{
			Key: env.prefix + "large.cli", Capability: cap.Key, Kind: AdapterKindCLI,
			Command: script, TimeoutSec: 5, MaxOutputBytes: 4096,
		})
		profile := t5CreateProfile(t, env, actor, "large-profile", "dev",
			[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
			nil, nil, nil)
		pv := t5ConfirmPlaybook(t, env, actor, profile.Key, t5PlaybookDoc(env, "large-pb", cap.Key, nil, nil))
		run := t5CreateRun(t, env, actor, pv, profile, nil, "large-run")
		ex := NewExecutor(env.ops, ExecutorOptions{
			WorkRoot: t.TempDir(), MaxEvidenceBytes: 96, MaxSummaryBytes: 32,
		})
		res, err := ex.ExecuteStep(env.ctx, StepRequest{RunID: run.ID, StepID: "run", Actor: actor})
		if err != nil || !res.Succeeded {
			t.Fatalf("ExecuteStep: res=%+v err=%v", res, err)
		}
		stdout := t5EvidenceByKind(t, env, run.ID, EvidenceStdout)
		if len(stdout) != 1 {
			t.Fatalf("stdout evidence count = %d", len(stdout))
		}
		ev := stdout[0]
		if !ev.Truncated || len(ev.Content) > 96 || ev.OriginalBytes <= 96 {
			t.Fatalf("evidence should be redacted/truncated to limit: len=%d original=%d truncated=%v", len(ev.Content), ev.OriginalBytes, ev.Truncated)
		}
		if ev.ContentSHA256 != sha256Hex(ev.Content) {
			t.Fatalf("evidence sha mismatch")
		}
		if len(res.StepRun.OutputSummary) > 32 {
			t.Fatalf("summary length = %d, want <=32", len(res.StepRun.OutputSummary))
		}
	})

	t.Run("redaction failure prevents execution and storage", func(t *testing.T) {
		env := openOpsTestEnv(t)
		actor := t5Actor()
		marker := filepath.Join(t.TempDir(), "ran.marker")
		script := t5WriteScript(t, "marker.sh", `printf 'ran' > "$1"; printf '{"ok":true}\n'`)
		cap := t5RegisterCapability(t, env, actor, Capability{
			Key: env.prefix + "redactfail", InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"marker": map[string]any{"type": "string"}},
				"required":   []any{"marker"},
			},
			Effect: EffectRead, Idempotent: true,
		})
		adapter := t5RegisterAdapter(t, env, actor, Adapter{
			Key: env.prefix + "redactfail.cli", Capability: cap.Key, Kind: AdapterKindCLI,
			Command: script, ArgsTemplate: []string{"{{input.marker}}"}, TimeoutSec: 5,
		})
		profile := t5CreateProfile(t, env, actor, "redactfail-profile", "dev",
			[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
			nil, nil, nil)
		pv := t5ConfirmPlaybook(t, env, actor, profile.Key, t5PlaybookDoc(env, "redactfail-pb", cap.Key,
			map[string]any{"marker": "{{params.marker}}"},
			map[string]any{"type": "object", "properties": map[string]any{"marker": map[string]any{"type": "string"}}, "required": []any{"marker"}}))
		run := t5CreateRun(t, env, actor, pv, profile, map[string]any{"marker": marker}, "redactfail-run")
		ex := NewExecutor(env.ops, ExecutorOptions{
			WorkRoot: t.TempDir(),
			RedactorFactory: func(secrets []string) (Redactor, error) {
				return nil, errors.New("redactor unavailable")
			},
		})
		res, err := ex.ExecuteStep(env.ctx, StepRequest{RunID: run.ID, StepID: "run", Actor: actor})
		var execErr *ExecutionError
		if !errors.As(err, &execErr) || execErr.Kind != ErrorKindRedactionFailed {
			t.Fatalf("redaction failure error = %v, want redaction_failed", err)
		}
		if res.StepRun.Status != StepFailed || res.StepRun.ErrorKind != ErrorKindRedactionFailed || res.Retryable {
			t.Fatalf("unexpected failed step: %+v", res)
		}
		if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("command must not execute when plan evidence cannot be redacted, stat err=%v", statErr)
		}
		evidence, listErr := env.ops.ListEvidence(env.ctx, run.ID, EvidenceFilter{Limit: 100})
		if listErr != nil {
			t.Fatalf("ListEvidence: %v", listErr)
		}
		if len(evidence) != 0 {
			t.Fatalf("redaction failure must not store evidence: %+v", evidence)
		}
	})

	t.Run("evidence storage failure never falls back to raw output", func(t *testing.T) {
		env := openOpsTestEnv(t)
		actor := t5Actor()
		marker := filepath.Join(t.TempDir(), "ran.marker")
		script := t5WriteScript(t, "storage.sh", `printf 'ran' > "$1"; printf 'sensitive-raw-output-marker\n'`)
		cap := t5RegisterCapability(t, env, actor, Capability{
			Key: env.prefix + "storagefail", InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"marker": map[string]any{"type": "string"}},
				"required":   []any{"marker"},
			},
			Effect: EffectRead, Idempotent: true,
		})
		adapter := t5RegisterAdapter(t, env, actor, Adapter{
			Key: env.prefix + "storagefail.cli", Capability: cap.Key, Kind: AdapterKindCLI,
			Command: script, ArgsTemplate: []string{"{{input.marker}}"}, TimeoutSec: 5,
		})
		profile := t5CreateProfile(t, env, actor, "storagefail-profile", "dev",
			[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
			nil, nil, nil)
		pv := t5ConfirmPlaybook(t, env, actor, profile.Key, t5PlaybookDoc(env, "storagefail-pb", cap.Key,
			map[string]any{"marker": "{{params.marker}}"},
			map[string]any{"type": "object", "properties": map[string]any{"marker": map[string]any{"type": "string"}}, "required": []any{"marker"}}))
		run := t5CreateRun(t, env, actor, pv, profile, map[string]any{"marker": marker}, "storagefail-run")
		calls := 0
		ex := NewExecutor(env.ops, ExecutorOptions{
			WorkRoot: t.TempDir(),
			RecordEvidence: func(ctx context.Context, e Evidence, actor Actor) (Evidence, error) {
				calls++
				if calls == 2 {
					return Evidence{}, errors.New("evidence store down")
				}
				return env.ops.CreateEvidence(ctx, e, actor)
			},
		})
		res, err := ex.ExecuteStep(env.ctx, StepRequest{RunID: run.ID, StepID: "run", Actor: actor})
		var execErr *ExecutionError
		if !errors.As(err, &execErr) || execErr.Kind != ErrorKindEvidenceFailed {
			t.Fatalf("storage failure error = %v, want evidence_failed", err)
		}
		if res.StepRun.Status != StepFailed || res.StepRun.ErrorKind != ErrorKindEvidenceFailed || res.Retryable {
			t.Fatalf("unexpected failed step: %+v", res)
		}
		if _, statErr := os.Stat(marker); statErr != nil {
			t.Fatalf("command should have run before stdout storage failed: %v", statErr)
		}
		evidence, listErr := env.ops.ListEvidence(env.ctx, run.ID, EvidenceFilter{Limit: 100})
		if listErr != nil {
			t.Fatalf("ListEvidence: %v", listErr)
		}
		if len(evidence) != 1 || evidence[0].Kind != EvidencePlan {
			t.Fatalf("only plan evidence should remain after stdout storage failure: %+v", evidence)
		}
		t5AssertNoSecret(t, "stored evidence", evidence[0].Content, "sensitive-raw-output-marker")
		t5AssertNoSecret(t, "step summary", res.Summary, "sensitive-raw-output-marker")
		if len(res.StepRun.EvidenceRefs) != 1 {
			t.Fatalf("evidence refs = %v, want only plan", res.StepRun.EvidenceRefs)
		}
	})
}

func TestT5SecretResolutionFailureAndPreflightGap(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := t5Actor()
	t.Setenv("T5_MISSING_SECRET", "")
	marker := filepath.Join(t.TempDir(), "ran.marker")
	script := t5WriteScript(t, "secretfail.sh", `printf 'ran' > "$1"; printf '{"ok":true}\n'`)
	cap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + "secretfail", InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"marker": map[string]any{"type": "string"}},
			"required":   []any{"marker"},
		},
		Effect: EffectRead, Idempotent: true,
	})
	adapter := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + "secretfail.cli", Capability: cap.Key, Kind: AdapterKindCLI,
		Command: script, ArgsTemplate: []string{"{{input.marker}}"},
		EnvAllowlist: []string{"T5_MISSING_SECRET"}, TimeoutSec: 5,
	})
	profile := t5CreateProfile(t, env, actor, "secretfail-profile", "dev",
		[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
		nil, map[string]string{"t5_missing": "env://T5_MISSING_SECRET"}, nil)
	pv := t5ConfirmPlaybook(t, env, actor, profile.Key, t5PlaybookDoc(env, "secretfail-pb", cap.Key,
		map[string]any{"marker": "{{params.marker}}"},
		map[string]any{"type": "object", "properties": map[string]any{"marker": map[string]any{"type": "string"}}, "required": []any{"marker"}}))
	run := t5CreateRun(t, env, actor, pv, profile, map[string]any{"marker": marker}, "secretfail-run")
	ex := NewExecutor(env.ops, ExecutorOptions{WorkRoot: t.TempDir()})
	res, err := ex.ExecuteStep(env.ctx, StepRequest{RunID: run.ID, StepID: "run", Actor: actor})
	var execErr *ExecutionError
	if !errors.As(err, &execErr) || execErr.Kind != ErrorKindSecretResolution {
		t.Fatalf("secret failure error = %v, want secret_resolution", err)
	}
	if res.StepRun.Status != StepFailed || res.StepRun.ErrorKind != ErrorKindSecretResolution || res.Retryable {
		t.Fatalf("unexpected secret failure step: %+v", res)
	}
	if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("command must not execute when secret resolution fails, stat err=%v", statErr)
	}
	if len(t5EvidenceByKind(t, env, run.ID, EvidencePlan)) != 1 {
		t.Fatalf("plan evidence should be recorded for secret resolution failure")
	}
	if len(t5EvidenceByKind(t, env, run.ID, EvidenceStdout)) != 0 {
		t.Fatalf("stdout evidence should not exist for secret resolution failure")
	}

	badProfile := t5CreateProfile(t, env, actor, "bad-ref-profile", "dev",
		[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
		nil, map[string]string{"t5_missing": "vault:unsupported"}, nil)
	preflight, preErr := ex.PreflightRun(env.ctx, PreflightRequest{
		PlaybookKey: pv.PlaybookKey, PlaybookVersion: pv.Version,
		ProfileKey: badProfile.Key, Params: map[string]any{"marker": marker},
	})
	var preflightErr *PreflightError
	if !errors.As(preErr, &preflightErr) || !hasIssueCode(PlaybookValidation{Issues: preflight.Gaps}, "invalid_secret_ref") {
		t.Fatalf("invalid secret_ref preflight gp = %v result=%+v", preErr, preflight)
	}
}

func TestT5HTTPAdapterSuccessFailureRedactionAndPolicy(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := t5Actor()
	secret := "http-secret-token-abc"
	t.Setenv("T5_HTTP_TOKEN", secret)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != secret {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/items/fail":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprintf(w, `{"error":"boom %s"}`, secret)
		case "/items/big":
			_, _ = fmt.Fprintf(w, `{"data":"%s"}`, strings.Repeat("x", 200))
		default:
			_, _ = fmt.Fprintf(w, `{"ok":true,"echo":"%s","id":"%s"}`, secret, strings.TrimPrefix(r.URL.Path, "/items/"))
		}
	}))
	defer server.Close()

	cap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + "http.get", InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"id": map[string]any{"type": "string"}},
			"required":   []any{"id"},
		},
		Effect: EffectRead, Idempotent: true,
	})
	adapter := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + "http.get.adapter", Capability: cap.Key, Kind: AdapterKindHTTP,
		URL: server.URL + "/items/{{input.id}}", Method: "GET",
		HeadersRef: map[string]string{"Authorization": "api_token"},
		Network:    "allow", TimeoutSec: 2, MaxOutputBytes: 64,
	})
	profile := t5CreateProfile(t, env, actor, "http-profile", "dev",
		[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
		nil, map[string]string{"api_token": "env://T5_HTTP_TOKEN"}, nil)
	inputs := map[string]any{
		"type":       "object",
		"properties": map[string]any{"id": map[string]any{"type": "string"}},
		"required":   []any{"id"},
	}
	pv := t5ConfirmPlaybook(t, env, actor, profile.Key, t5PlaybookDoc(env, "http-pb", cap.Key,
		map[string]any{"id": "{{params.id}}"}, inputs))
	ex := NewExecutor(env.ops, ExecutorOptions{WorkRoot: t.TempDir()})

	run := t5CreateRun(t, env, actor, pv, profile, map[string]any{"id": "42"}, "http-run")
	res, err := ex.ExecuteStep(env.ctx, StepRequest{RunID: run.ID, StepID: "run", Actor: actor})
	if err != nil || !res.Succeeded || res.HTTPStatus != 200 {
		t.Fatalf("HTTP step failed: res=%+v err=%v", res, err)
	}
	out, ok := res.Output.(map[string]any)
	if !ok || out["ok"] != true || out["echo"] != secret || out["id"] != "42" {
		t.Fatalf("HTTP output = %#v", res.Output)
	}
	t5AssertNoSecret(t, "HTTP summary", res.Summary, secret)
	plan := t5EvidenceByKind(t, env, run.ID, EvidencePlan)
	response := t5EvidenceByKind(t, env, run.ID, EvidenceHTTPResponse)
	if len(plan) != 1 || len(response) != 1 {
		t.Fatalf("HTTP evidence kinds unexpected: plan=%d response=%d", len(plan), len(response))
	}
	t5AssertNoSecret(t, "HTTP plan", plan[0].Content, secret)
	t5AssertNoSecret(t, "HTTP response evidence", response[0].Content, secret)
	if !strings.Contains(response[0].Content, RedactedMarker) || !strings.Contains(response[0].MediaType, "application/json") {
		t.Fatalf("HTTP response evidence not redacted/media typed: %+v", response[0])
	}
	if !strings.Contains(plan[0].Content, `"header_names"`) || !strings.Contains(plan[0].Content, "/items/42") {
		t.Fatalf("HTTP plan missing metadata: %s", plan[0].Content)
	}

	failRun := t5CreateRun(t, env, actor, pv, profile, map[string]any{"id": "fail"}, "http-fail-run")
	failRes, failErr := ex.ExecuteStep(env.ctx, StepRequest{RunID: failRun.ID, StepID: "run", Actor: actor})
	var execErr *ExecutionError
	if !errors.As(failErr, &execErr) || execErr.Kind != ErrorKindHTTPStatus {
		t.Fatalf("HTTP status failure = %v, want http_status", failErr)
	}
	if failRes.StepRun.Status != StepFailed || failRes.StepRun.ErrorKind != ErrorKindHTTPStatus || !failRes.Retryable || failRes.HTTPStatus != 500 {
		t.Fatalf("unexpected HTTP failure result: %+v", failRes)
	}
	failResponse := t5EvidenceByKind(t, env, failRun.ID, EvidenceHTTPResponse)
	if len(failResponse) != 1 {
		t.Fatalf("HTTP failure response evidence count = %d", len(failResponse))
	}
	t5AssertNoSecret(t, "HTTP failure evidence", failResponse[0].Content, secret)
	t5AssertNoSecret(t, "HTTP failure summary", failRes.Summary, secret)

	bigRun := t5CreateRun(t, env, actor, pv, profile, map[string]any{"id": "big"}, "http-big-run")
	bigRes, bigErr := ex.ExecuteStep(env.ctx, StepRequest{RunID: bigRun.ID, StepID: "run", Actor: actor})
	if !errors.As(bigErr, &execErr) || execErr.Kind != ErrorKindOutputLimit {
		t.Fatalf("HTTP output limit error = %v, want output_limit", bigErr)
	}
	if !bigRes.Retryable || bigRes.StepRun.ErrorKind != ErrorKindOutputLimit || bigRes.StepRun.Status != StepFailed {
		t.Fatalf("unexpected HTTP output limit result: %+v", bigRes)
	}
	bigResponse := t5EvidenceByKind(t, env, bigRun.ID, EvidenceHTTPResponse)
	if len(bigResponse) != 1 || len(bigResponse[0].Content) > 64 || !bigResponse[0].Truncated {
		t.Fatalf("HTTP response evidence should be capped: %+v", bigResponse)
	}

	deniedProfile := t5CreateProfile(t, env, actor, "http-denied-profile", "dev",
		[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
		nil, map[string]string{"api_token": "env://T5_HTTP_TOKEN"}, map[string]any{"allow_network": false})
	beforeCalls := calls.Load()
	deniedRun := t5CreateRun(t, env, actor, pv, deniedProfile, map[string]any{"id": "42"}, "http-denied-run")
	deniedRes, deniedErr := ex.ExecuteStep(env.ctx, StepRequest{RunID: deniedRun.ID, StepID: "run", Actor: actor})
	if !errors.As(deniedErr, &execErr) || execErr.Kind != ErrorKindNetworkDenied {
		t.Fatalf("network denied error = %v, want network_denied", deniedErr)
	}
	if deniedRes.StepRun.Status != StepFailed || deniedRes.StepRun.ErrorKind != ErrorKindNetworkDenied || deniedRes.Retryable {
		t.Fatalf("unexpected network denied result: %+v", deniedRes)
	}
	if calls.Load() != beforeCalls {
		t.Fatalf("network denied request should not reach server")
	}
	if len(t5EvidenceByKind(t, env, deniedRun.ID, EvidenceHTTPResponse)) != 0 {
		t.Fatalf("network denied should not record HTTP response evidence")
	}
}

func TestT5DockerWriteSandboxPreflightAndUnavailableRejection(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := t5Actor()
	secret := "docker-secret-value-987"
	t.Setenv("T5_SECRET", secret)
	captureDir := t.TempDir()
	unavailableFlag := filepath.Join(captureDir, "unavailable")
	argsFile := filepath.Join(captureDir, "args.txt")
	envFile := filepath.Join(captureDir, "env.txt")
	fakeDocker := t5WriteScript(t, "docker", fmt.Sprintf(`
if [ "$1" = "info" ]; then
  if [ -f "%s" ]; then
    printf 'daemon unavailable\n'
    exit 1
  fi
  printf 'fake-docker-27\n'
  exit 0
fi
if [ "$1" = "run" ]; then
  printf '%%s\n' "$@" > "%s"
  env > "%s"
  printf '{"ok":true,"who":"docker"}\n'
  exit 0
fi
exit 2
`, unavailableFlag, argsFile, envFile))

	cap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + "docker.write", Effect: EffectWrite, Idempotent: true,
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"count": map[string]any{"type": "integer", "minimum": 0}},
			"required":   []any{"count"},
		},
	})
	adapter := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + "docker.write.cli", Capability: cap.Key, Kind: AdapterKindCLI,
		Command: "aws", ArgsTemplate: []string{"ecs", "update-service", "--desired-count", "{{input.count}}"},
		EnvAllowlist: []string{"T5_SECRET"}, Workdir: "temp",
		Image: "demo/aws-cli:1", TimeoutSec: 5, MaxOutputBytes: 4096,
		Mounts: []map[string]any{{"source": "/host/config", "target": "/data", "read_only": true}},
	})
	profile := t5CreateProfile(t, env, actor, "docker-profile", "dev",
		[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapter.Key, AdapterVersion: 1}},
		nil, map[string]string{"t5_secret": "env://T5_SECRET"}, nil)
	pv := t5ConfirmPlaybook(t, env, actor, profile.Key, t5PlaybookDoc(env, "docker-pb", cap.Key,
		map[string]any{"count": "{{params.count}}"},
		map[string]any{
			"type":       "object",
			"properties": map[string]any{"count": map[string]any{"type": "integer", "minimum": 0}},
			"required":   []any{"count"},
		}))
	ex := NewExecutor(env.ops, ExecutorOptions{
		DockerSandbox: &DockerSandbox{Binary: fakeDocker},
		WorkRoot:      t.TempDir(),
	})

	preflight, err := ex.PreflightRun(env.ctx, PreflightRequest{
		PlaybookKey: pv.PlaybookKey, PlaybookVersion: pv.Version,
		ProfileKey: profile.Key, Params: map[string]any{"count": 3},
	})
	if err != nil || !preflight.OK() || !preflight.NeedsDocker {
		t.Fatalf("write preflight should pass with Docker available: err=%v result=%+v", err, preflight)
	}
	run := t5CreateRun(t, env, actor, pv, profile, map[string]any{"count": 3}, "docker-run")
	res, err := ex.ExecuteStep(env.ctx, StepRequest{RunID: run.ID, StepID: "run", Actor: actor})
	if err != nil || !res.Succeeded {
		t.Fatalf("Docker write step failed: res=%+v err=%v", res, err)
	}
	if res.Sandbox != "docker" || res.StepRun.Checkpoint["sandbox"] != "docker" {
		t.Fatalf("step should run in docker sandbox: %+v checkpoint=%#v", res, res.StepRun.Checkpoint)
	}
	argsRaw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read captured docker args: %v", err)
	}
	args := strings.Split(strings.TrimSpace(string(argsRaw)), "\n")
	if !containsArgs(args, []string{"--read-only"}) ||
		!containsArgs(args, []string{"--user", "65534:65534"}) ||
		!containsArgs(args, []string{"--network", "none"}) ||
		!containsArgs(args, []string{"--mount", "type=bind,source=/host/config,target=/data,readonly"}) ||
		!containsArgs(args, []string{"-e", "T5_SECRET"}) ||
		!containsArgs(args, []string{"demo/aws-cli:1", "aws", "ecs", "update-service", "--desired-count", "3"}) {
		t.Fatalf("docker args missing sandbox constraints: %#v", args)
	}
	for _, arg := range args {
		t5AssertNoSecret(t, "docker argv", arg, secret)
	}
	envRaw, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatalf("read captured docker env: %v", err)
	}
	if !strings.Contains(string(envRaw), "T5_SECRET="+secret) {
		t.Fatalf("docker child env should inherit allowlisted secret via -e: %s", envRaw)
	}
	plan := t5EvidenceByKind(t, env, run.ID, EvidencePlan)
	if len(plan) != 1 || !strings.Contains(plan[0].Content, `"docker_required":true`) || !strings.Contains(plan[0].Content, `"image":"demo/aws-cli:1"`) {
		t.Fatalf("docker plan evidence missing docker metadata: %+v", plan)
	}
	t5AssertNoSecret(t, "docker plan evidence", plan[0].Content, secret)
	t5AssertNoSecret(t, "docker stdout evidence", t5EvidenceByKind(t, env, run.ID, EvidenceStdout)[0].Content, secret)

	if err := os.WriteFile(unavailableFlag, []byte("1"), 0o600); err != nil {
		t.Fatalf("mark docker unavailable: %v", err)
	}
	runsBefore, err := env.ops.ListRuns(env.ctx, RunFilter{Limit: 100})
	if err != nil {
		t.Fatalf("ListRuns before preflight: %v", err)
	}
	blocked, blockedErr := ex.PreflightRun(env.ctx, PreflightRequest{
		PlaybookKey: pv.PlaybookKey, PlaybookVersion: pv.Version,
		ProfileKey: profile.Key, Params: map[string]any{"count": 3},
	})
	var preflightErr *PreflightError
	if !errors.As(blockedErr, &preflightErr) || !hasIssueCode(PlaybookValidation{Issues: blocked.Gaps}, "docker_unavailable") {
		t.Fatalf("Docker unavailable preflight should report docker_unavailable: err=%v result=%+v", blockedErr, blocked)
	}
	runsAfter, err := env.ops.ListRuns(env.ctx, RunFilter{Limit: 100})
	if err != nil {
		t.Fatalf("ListRuns after preflight: %v", err)
	}
	if len(runsAfter) != len(runsBefore) {
		t.Fatalf("rejected preflight must not create a run: before=%d after=%d", len(runsBefore), len(runsAfter))
	}
	stepsBefore, err := env.ops.ListStepRuns(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("ListStepRuns before blocked execute: %v", err)
	}
	evidenceBefore, err := env.ops.ListEvidence(env.ctx, run.ID, EvidenceFilter{Limit: 100})
	if err != nil {
		t.Fatalf("ListEvidence before blocked execute: %v", err)
	}
	_, execErr := ex.ExecuteStep(env.ctx, StepRequest{RunID: run.ID, StepID: "run", Attempt: 2, Actor: actor})
	var blockedExec *ExecutionError
	if !errors.As(execErr, &blockedExec) || blockedExec.Kind != ErrorKindSandboxUnavailable {
		t.Fatalf("Docker unavailable execute error = %v, want sandbox_unavailable", execErr)
	}
	stepsAfter, err := env.ops.ListStepRuns(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("ListStepRuns after blocked execute: %v", err)
	}
	evidenceAfter, err := env.ops.ListEvidence(env.ctx, run.ID, EvidenceFilter{Limit: 100})
	if err != nil {
		t.Fatalf("ListEvidence after blocked execute: %v", err)
	}
	if len(stepsAfter) != len(stepsBefore) || len(evidenceAfter) != len(evidenceBefore) {
		t.Fatalf("blocked write step must not start or create evidence: steps %d->%d evidence %d->%d",
			len(stepsBefore), len(stepsAfter), len(evidenceBefore), len(evidenceAfter))
	}
}

func containsArgs(args, seq []string) bool {
	if len(seq) == 0 {
		return true
	}
	for i := 0; i+len(seq) <= len(args); i++ {
		match := true
		for j := range seq {
			if args[i+j] != seq[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func TestScenario13RollbackStepUsesDockerSandboxAndEvidence(t *testing.T) {
	captureDir := t.TempDir()
	argsFile := filepath.Join(captureDir, "args.txt")
	envFile := filepath.Join(captureDir, "env.txt")
	fakeDocker := t5WriteScript(t, "docker", fmt.Sprintf(`
if [ "$1" = "info" ]; then
  printf 'fake-docker-27\n'
  exit 0
fi
if [ "$1" = "run" ]; then
  printf '%%s\n' "$@" > "%s"
  env > "%s"
  printf '{"service":{"desiredCount":2}}\n'
  exit 0
fi
exit 2
`, argsFile, envFile))
	env, actor, profile := setupAWSPlaybookEnv(t, map[string]any{
		"allow_write": true, "sandbox": "docker", "docker_image": "demo/aws-cli:1",
	})
	t.Setenv("AWS_PROFILE", "demo-profile")
	raw := fixturePlaybookRaw(t, "aws-ecs-guarded-scale.json")
	draft, err := env.ops.CreatePlaybookDraft(env.ctx, raw, actor)
	if err != nil {
		t.Fatalf("CreatePlaybookDraft guarded scale: %v", err)
	}
	pv, err := env.ops.ConfirmPlaybookDraft(env.ctx, draft.PlaybookKey, draft.Version, draft.Rev, profile.Key, "alice", actor)
	if err != nil {
		t.Fatalf("ConfirmPlaybookDraft guarded scale: %v", err)
	}
	run := t5CreateRun(t, env, actor, pv, profile, map[string]any{
		"cluster": "cluster-a", "service": "service-a", "desired_count": 3,
	}, "rollback-run")
	ex := NewExecutor(env.ops, ExecutorOptions{
		DockerSandbox: &DockerSandbox{Binary: fakeDocker},
		WorkRoot:      t.TempDir(),
	})
	res, err := ex.ExecuteStep(env.ctx, StepRequest{
		RunID: run.ID, StepID: "rollback", Actor: actor,
		StepOutputs: map[string]any{
			"before": map[string]any{"services": []any{map[string]any{"desiredCount": 2}}},
		},
	})
	if err != nil || !res.Succeeded {
		t.Fatalf("rollback step failed: res=%+v err=%v", res, err)
	}
	if res.StepRun.Capability != "aws.ecs.update_service" || res.Sandbox != "docker" {
		t.Fatalf("rollback step metadata = %+v sandbox=%s", res.StepRun, res.Sandbox)
	}
	argsRaw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read rollback docker args: %v", err)
	}
	args := strings.Split(strings.TrimSpace(string(argsRaw)), "\n")
	if !containsArgs(args, []string{"--read-only"}) ||
		!containsArgs(args, []string{"--user", "65534:65534"}) ||
		!containsArgs(args, []string{"--network", "none"}) ||
		!containsArgs(args, []string{"demo/aws-cli:1", "aws", "ecs", "update-service", "--cluster", "cluster-a", "--service", "service-a", "--desired-count", "2"}) {
		t.Fatalf("rollback docker args unexpected: %#v", args)
	}
	envRaw, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatalf("read rollback docker env: %v", err)
	}
	if !strings.Contains(string(envRaw), "AWS_PROFILE=demo-profile") {
		t.Fatalf("rollback docker env missing AWS_PROFILE: %s", envRaw)
	}
	for _, arg := range args {
		t5AssertNoSecret(t, "rollback docker argv", arg, "demo-profile")
	}
	plan := t5EvidenceByKind(t, env, run.ID, EvidencePlan)
	stdout := t5EvidenceByKind(t, env, run.ID, EvidenceStdout)
	if len(plan) != 1 || len(stdout) != 1 {
		t.Fatalf("rollback evidence missing: plan=%d stdout=%d", len(plan), len(stdout))
	}
	if !strings.Contains(plan[0].Content, `"docker_required":true`) {
		t.Fatalf("rollback plan should record Docker sandbox: %s", plan[0].Content)
	}
	t5AssertNoSecret(t, "rollback plan evidence", plan[0].Content, "demo-profile")
}

func TestScenario16PinnedAdapterSurvivesProfileRebinding(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := t5Actor()
	scriptV1 := t5WriteScript(t, "echo-v1.sh", `printf '{"who":"v1","arg":"%s"}\n' "$1"`)
	scriptV2 := t5WriteScript(t, "echo-v2.sh", `printf '{"who":"v2","arg":"%s"}\n' "$1"`)
	cap := t5RegisterCapability(t, env, actor, Capability{
		Key: env.prefix + "pinned.echo",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"arg": map[string]any{"type": "string"}},
			"required":   []any{"arg"},
		},
		Effect: EffectRead, Idempotent: true,
	})
	adapterV1 := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + "pinned.adapter.v1", Capability: cap.Key, Kind: AdapterKindCLI,
		Command: scriptV1, ArgsTemplate: []string{"{{input.arg}}"},
	})
	adapterV2 := t5RegisterAdapter(t, env, actor, Adapter{
		Key: env.prefix + "pinned.adapter.v2", Capability: cap.Key, Kind: AdapterKindCLI,
		Command: scriptV2, ArgsTemplate: []string{"{{input.arg}}"},
	})
	profile := t5CreateProfile(t, env, actor, "pinned-profile", "dev",
		[]Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapterV1.Key, AdapterVersion: 1}},
		nil, nil, nil)
	pv := t5ConfirmPlaybook(t, env, actor, profile.Key, t5PlaybookDoc(env, "pinned-pb", cap.Key,
		map[string]any{"arg": "{{params.arg}}"},
		map[string]any{
			"type":       "object",
			"properties": map[string]any{"arg": map[string]any{"type": "string"}},
			"required":   []any{"arg"},
		}))
	runV1 := t5CreateRun(t, env, actor, pv, profile, map[string]any{"arg": "hello"}, "pinned-run-v1")
	ex := NewExecutor(env.ops, ExecutorOptions{WorkRoot: t.TempDir()})

	res1, err := ex.ExecuteStep(env.ctx, StepRequest{RunID: runV1.ID, StepID: "run", Actor: actor})
	if err != nil || !res1.Succeeded {
		t.Fatalf("v1 step failed: res=%+v err=%v", res1, err)
	}
	if res1.StepRun.Adapter != adapterV1.Key || res1.Output.(map[string]any)["who"] != "v1" {
		t.Fatalf("first run should use adapter v1: step=%+v output=%#v", res1.StepRun, res1.Output)
	}

	rebound := profile
	rebound.Bindings = []Binding{{Capability: cap.Key, CapabilityVersion: 1, Adapter: adapterV2.Key, AdapterVersion: 1}}
	rebound, err = env.ops.UpdateProfile(env.ctx, rebound, profile.Rev, actor)
	if err != nil {
		t.Fatalf("UpdateProfile rebound: %v", err)
	}

	resPinned, err := ex.ExecuteStep(env.ctx, StepRequest{RunID: runV1.ID, StepID: "run", Attempt: 2, Actor: actor})
	if err != nil || !resPinned.Succeeded {
		t.Fatalf("pinned step failed: res=%+v err=%v", resPinned, err)
	}
	if resPinned.StepRun.Adapter != adapterV1.Key || resPinned.Output.(map[string]any)["who"] != "v1" {
		t.Fatalf("existing run must stay pinned to adapter v1: step=%+v output=%#v", resPinned.StepRun, resPinned.Output)
	}

	runV2 := t5CreateRun(t, env, actor, pv, rebound, map[string]any{"arg": "hello"}, "pinned-run-v2")
	res2, err := ex.ExecuteStep(env.ctx, StepRequest{RunID: runV2.ID, StepID: "run", Actor: actor})
	if err != nil || !res2.Succeeded {
		t.Fatalf("v2 step failed: res=%+v err=%v", res2, err)
	}
	if res2.StepRun.Adapter != adapterV2.Key || res2.Output.(map[string]any)["who"] != "v2" {
		t.Fatalf("new run should use rebound adapter v2: step=%+v output=%#v", res2.StepRun, res2.Output)
	}
	storedPV, err := env.ops.GetPlaybookVersion(env.ctx, pv.PlaybookKey, pv.Version)
	if err != nil {
		t.Fatalf("GetPlaybookVersion: %v", err)
	}
	if storedPV.ContentHash != pv.ContentHash || storedPV.PlaybookKey != pv.PlaybookKey || storedPV.Version != pv.Version {
		t.Fatalf("playbook version changed unexpectedly: before=%+v after=%+v", pv, storedPV)
	}
}
