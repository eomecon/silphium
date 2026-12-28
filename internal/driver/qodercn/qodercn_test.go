//go:build !windows

package qodercn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/driver"
)

func writeScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-qodercn")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	return path
}

func collectEvents(t *testing.T, ch <-chan driver.Event) []driver.Event {
	t.Helper()
	var events []driver.Event
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return events
			}
			events = append(events, ev)
		case <-timeout:
			t.Fatal("timed out waiting for driver events")
		}
	}
}

func TestBuildArgsAndEnv(t *testing.T) {
	args := buildArgs(driver.Request{
		Cwd:            "/tmp/project",
		SessionID:      "sess-1",
		Model:          "model-x",
		PermissionMode: "bypass_permissions",
		AllowedTools:   []string{"Read", "Bash", " "},
		Prompt:         "hello",
	}, "")
	want := []string{
		"-p", "--output-format", "stream-json",
		"--permission-mode", "bypass_permissions",
		"-m", "model-x", "-w", "/tmp/project",
		"--resume", "sess-1",
		"--allowed-tools", "Read", "--allowed-tools", "Bash",
		"hello",
	}
	if strings.Join(args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("args = %#v, want %#v", args, want)
	}

	t.Setenv("QODER_TOKEN", "drop")
	t.Setenv("SILPHIUM_SECRET", "drop")
	t.Setenv("KEEP_ME", "keep")
	env := buildEnv(map[string]string{"EXTRA": "ok", "QODER_FORCE": "override"})
	joined := "\n" + strings.Join(env, "\n") + "\n"
	for _, dropped := range []string{"\nQODER_TOKEN=", "\nSILPHIUM_SECRET="} {
		if strings.Contains(joined, dropped) {
			t.Fatalf("env should drop %q: %s", dropped, joined)
		}
	}
	for _, kept := range []string{"\nKEEP_ME=keep\n", "\nEXTRA=ok\n", "\nQODER_FORCE=override\n"} {
		if !strings.Contains(joined, kept) {
			t.Fatalf("env should contain %q: %s", kept, joined)
		}
	}
}

func TestBuildArgsThinking(t *testing.T) {
	args := buildArgs(driver.Request{
		Model:    "silphium",
		Thinking: " adaptive ",
		Prompt:   "hello",
	}, "")
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, " --thinking adaptive ") {
		t.Fatalf("args missing thinking mode: %#v", args)
	}
	if strings.Contains(strings.Join(args, " "), "--thinking-budget") {
		t.Fatalf("adaptive thinking must not add a budget: %#v", args)
	}
}

func TestResolveBinaryFromEnv(t *testing.T) {
	t.Setenv("SILPHIUM_QODERCLI_BIN", "/custom/qoderclicn")
	got, err := New("").resolveBinary()
	if err != nil || got != "/custom/qoderclicn" {
		t.Fatalf("resolve = %q, %v", got, err)
	}
	explicit, err := New("/explicit/bin").resolveBinary()
	if err != nil || explicit != "/explicit/bin" {
		t.Fatalf("explicit resolve = %q, %v", explicit, err)
	}
}

func TestDriverRunStreamsEventsAndPassesRequest(t *testing.T) {
	captureDir := t.TempDir()
	script := writeScript(t, `
{
  printf 'CWD=%s\n' "$(pwd -P)"
  printf 'ARGS:\n'
  for a in "$@"; do printf '%s\n' "$a"; done
  printf 'QODER_TOKEN=%s\n' "${QODER_TOKEN-unset}"
  printf 'SILPHIUM_SECRET=%s\n' "${SILPHIUM_SECRET-unset}"
  printf 'KEEP_ME=%s\n' "${KEEP_ME-unset}"
  printf 'EXTRA=%s\n' "${EXTRA-unset}"
} > "$CAPTURE_DIR/capture.txt"
cat <<'JSON'
{"type":"system","subtype":"init","session_id":"sess-1"}
{"type":"user","session_id":"sess-1","message":"plain string user message"}
{"type":"assistant","session_id":"sess-1","message":{"content":[{"type":"thinking","thinking":"plan it"},{"type":"text","text":"working"},{"type":"tool_use","id":"tool-1","name":"Bash","input":{"command":"echo hi"}}]}}
{"type":"user","session_id":"sess-1","message":{"content":[{"type":"tool_result","tool_use_id":"tool-1","content":"hi"}]}}
{"type":"result","session_id":"sess-1","subtype":"success","result":"all done","usage":{"input_tokens":3}}
JSON
`)
	t.Setenv("QODER_TOKEN", "secret")
	t.Setenv("SILPHIUM_SECRET", "secret")
	t.Setenv("KEEP_ME", "keep")

	workDir := t.TempDir()
	d := New(script)
	ch, err := d.Run(context.Background(), driver.Request{
		Prompt:         "修复登录 bug",
		Cwd:            workDir,
		SessionID:      "prev-session",
		Model:          "m1",
		PermissionMode: "accept_edits",
		AllowedTools:   []string{"Bash", "Read"},
		Env:            map[string]string{"CAPTURE_DIR": captureDir, "EXTRA": "ok"},
		Timeout:        10 * time.Second,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	events := collectEvents(t, ch)

	typeSeen := map[driver.EventType]driver.Event{}
	for _, ev := range events {
		typeSeen[ev.Type] = ev
	}
	for _, typ := range []driver.EventType{
		driver.EventRunStarted, driver.EventSession, driver.EventThinking,
		driver.EventText, driver.EventToolCall, driver.EventToolResult,
		driver.EventResult, driver.EventRunFinished,
	} {
		if _, ok := typeSeen[typ]; !ok {
			t.Fatalf("missing event %s in %+v", typ, events)
		}
	}
	if _, ok := typeSeen[driver.EventError]; ok {
		t.Fatalf("unexpected error event for non-object message: %+v", events)
	}
	if typeSeen[driver.EventSession].SessionID != "sess-1" {
		t.Fatalf("session event: %+v", typeSeen[driver.EventSession])
	}
	if typeSeen[driver.EventThinking].Text != "plan it" || typeSeen[driver.EventText].Text != "working" {
		t.Fatalf("text events: %+v", events)
	}
	if call := typeSeen[driver.EventToolCall]; call.ToolName != "Bash" || call.ToolUseID != "tool-1" || call.Input["command"] != "echo hi" {
		t.Fatalf("tool call: %+v", call)
	}
	if result := typeSeen[driver.EventToolResult]; result.Output != "hi" || result.ToolUseID != "tool-1" {
		t.Fatalf("tool result: %+v", result)
	}
	if result := typeSeen[driver.EventResult]; result.Status != driver.RunCompleted || result.Text != "all done" || result.Usage["input_tokens"] != float64(3) {
		t.Fatalf("result event: %+v", result)
	}
	if finished := typeSeen[driver.EventRunFinished]; finished.Status != driver.RunCompleted || finished.SessionID != "sess-1" {
		t.Fatalf("finished event: %+v", finished)
	}

	raw, err := os.ReadFile(filepath.Join(captureDir, "capture.txt"))
	if err != nil {
		t.Fatalf("read capture: %v", err)
	}
	text := string(raw)
	resolvedWorkDir := workDir
	if evaluated, evalErr := filepath.EvalSymlinks(workDir); evalErr == nil {
		resolvedWorkDir = evaluated
	}
	for _, want := range []string{
		"CWD=" + resolvedWorkDir,
		"-p\n--output-format\nstream-json\n--permission-mode\naccept_edits",
		"-m\nm1",
		"-w\n" + workDir,
		"--resume\nprev-session",
		"--allowed-tools\nBash\n--allowed-tools\nRead",
		"修复登录 bug",
		"QODER_TOKEN=unset",
		"SILPHIUM_SECRET=unset",
		"KEEP_ME=keep",
		"EXTRA=ok",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("capture missing %q:\n%s", want, text)
		}
	}
}

func TestDriverRunTimeout(t *testing.T) {
	script := writeScript(t, "sleep 30\n")
	d := New(script)
	start := time.Now()
	ch, err := d.Run(context.Background(), driver.Request{
		Prompt:  "slow",
		Timeout: 150 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	events := collectEvents(t, ch)
	if time.Since(start) > 5*time.Second {
		t.Fatalf("timeout took too long: %s", time.Since(start))
	}
	last := events[len(events)-1]
	if last.Type != driver.EventRunFinished || last.Status != driver.RunTimeout {
		t.Fatalf("last event = %+v", last)
	}
}

func TestDriverRunCancelKillsProcessGroup(t *testing.T) {
	captureDir := t.TempDir()
	script := writeScript(t, `
sleep 30 &
echo $! > "$CAPTURE_DIR/child.pid"
wait
`)
	d := New(script)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch, err := d.Run(ctx, driver.Request{
		Prompt:  "wait",
		Env:     map[string]string{"CAPTURE_DIR": captureDir},
		Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	pidFile := filepath.Join(captureDir, "child.pid")
	deadline := time.Now().Add(3 * time.Second)
	var pid int
	for {
		raw, err := os.ReadFile(pidFile)
		if err == nil && strings.TrimSpace(string(raw)) != "" {
			if _, scanErr := fmt.Sscan(strings.TrimSpace(string(raw)), &pid); scanErr != nil {
				t.Fatalf("parse pid: %v", scanErr)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child pid file not written")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	events := collectEvents(t, ch)
	last := events[len(events)-1]
	if last.Type != driver.EventRunFinished || last.Status != driver.RunCanceled {
		t.Fatalf("last event = %+v", last)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("child process %d still alive after cancel (err=%v)", pid, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDriverRunFailureCases(t *testing.T) {
	t.Run("missing binary", func(t *testing.T) {
		d := New(filepath.Join(t.TempDir(), "no-such-binary"))
		if _, err := d.Run(context.Background(), driver.Request{Prompt: "x"}); err == nil {
			t.Fatal("expected error for missing binary")
		}
	})

	t.Run("empty prompt", func(t *testing.T) {
		d := New("/bin/true")
		if _, err := d.Run(context.Background(), driver.Request{Prompt: "  "}); err == nil {
			t.Fatal("expected error for empty prompt")
		}
	})

	t.Run("exit without result", func(t *testing.T) {
		script := writeScript(t, "echo boom >&2\nexit 2\n")
		ch, err := New(script).Run(context.Background(), driver.Request{Prompt: "x"})
		if err != nil {
			t.Fatalf("run: %v", err)
		}
		events := collectEvents(t, ch)
		last := events[len(events)-1]
		if last.Status != driver.RunFailed || !strings.Contains(last.Error, "boom") {
			t.Fatalf("last = %+v", last)
		}
	})

	t.Run("error result", func(t *testing.T) {
		script := writeScript(t, `cat <<'JSON'
{"type":"result","session_id":"s2","is_error":true,"subtype":"error_during_execution","result":"bad thing"}
JSON
`)
		ch, err := New(script).Run(context.Background(), driver.Request{Prompt: "x"})
		if err != nil {
			t.Fatalf("run: %v", err)
		}
		events := collectEvents(t, ch)
		last := events[len(events)-1]
		if last.Status != driver.RunFailed || last.Error != "bad thing" {
			t.Fatalf("last = %+v", last)
		}
	})
}

func TestBuildArgsWithConfigDir(t *testing.T) {
	args := buildArgs(driver.Request{Prompt: "hi"}, "/tmp/stage")
	if args[0] != "-p" || args[5] != "--config-dir" || args[6] != "/tmp/stage" {
		t.Fatalf("args = %#v", args)
	}
	args = buildArgs(driver.Request{Prompt: "hi", MCP: []driver.MCP{{Key: "fs"}}}, "/tmp/stage")
	if len(args) < 9 || args[7] != "--mcp-config" || args[8] != filepath.Join("/tmp/stage", "mcp.json") {
		t.Fatalf("mcp args = %#v", args)
	}
}

func TestStageConfigSyncsBaseAndSkills(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	base := t.TempDir()
	t.Setenv("QODER_CONFIG_DIR", base)
	if err := os.WriteFile(filepath.Join(base, "settings.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	realSkills := filepath.Join(base, "skills", "global")
	if err := os.MkdirAll(realSkills, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "mcp.json"), []byte(`{"mcpServers":{"base":{}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	skillA := filepath.Join(t.TempDir(), "a")
	skillB := filepath.Join(t.TempDir(), "b")
	for _, dir := range []string{skillA, skillB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: x\n---\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	d := &Driver{}
	req := driver.Request{
		ConfigScope: "bot-1",
		Skills:      []driver.Skill{{Key: "alpha", Dir: skillA}},
		MCP: []driver.MCP{{
			Key: "fs", Transport: "stdio", Command: "npx", Args: []string{"-y", "server-fs"},
			Env: map[string]string{"TOKEN": "secret"},
		}, {
			Key: "remote", Transport: "http", URL: "https://mcp.example/sse",
			Headers: map[string]string{"Authorization": "Bearer x"},
		}},
	}
	stage, err := d.stageConfig(req)
	if err != nil {
		t.Fatalf("stageConfig: %v", err)
	}
	if want := filepath.Join(home, ".silphium", "sdlc", "qoder", "bot-1"); stage != want {
		t.Fatalf("stage = %q, want %q", stage, want)
	}
	if target, err := os.Readlink(filepath.Join(stage, "settings.json")); err != nil || target != filepath.Join(base, "settings.json") {
		t.Fatalf("settings link = %q, %v", target, err)
	}
	if _, err := os.Lstat(filepath.Join(stage, "temporary")); !os.IsNotExist(err) {
		t.Fatalf("unexpected entry: %v", err)
	}
	link := filepath.Join(stage, "skills", "alpha")
	if target, err := os.Readlink(link); err != nil || target != skillA {
		t.Fatalf("alpha link = %q, %v", target, err)
	}
	if _, err := os.Lstat(filepath.Join(stage, "skills", "global")); !os.IsNotExist(err) {
		t.Fatalf("global skill should not leak into stage: %v", err)
	}
	mcpPath := filepath.Join(stage, "mcp.json")
	data, err := os.ReadFile(mcpPath)
	if err != nil {
		t.Fatalf("read mcp.json: %v", err)
	}
	if info, err := os.Lstat(mcpPath); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("mcp.json should be a regular file: %v, %v", info, err)
	}
	if info, err := os.Stat(mcpPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mcp.json mode = %v, %v", info.Mode().Perm(), err)
	}
	for _, want := range []string{`"mcpServers"`, `"fs"`, `"remote"`, `"stdio"`, `"https://mcp.example/sse"`, `"Authorization": "Bearer x"`, `"TOKEN": "secret"`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("mcp.json missing %s: %s", want, data)
		}
	}
	if strings.Contains(string(data), `"base"`) {
		t.Fatalf("base mcp config should not leak: %s", data)
	}

	req.Skills = []driver.Skill{{Key: "alpha", Dir: skillB}, {Key: "beta", Dir: skillA}}
	if _, err := d.stageConfig(req); err != nil {
		t.Fatalf("restage: %v", err)
	}
	if target, err := os.Readlink(link); err != nil || target != skillB {
		t.Fatalf("alpha relink = %q, %v", target, err)
	}
	if target, err := os.Readlink(filepath.Join(stage, "skills", "beta")); err != nil || target != skillA {
		t.Fatalf("beta link = %q, %v", target, err)
	}
	req.Skills = []driver.Skill{{Key: "alpha", Dir: skillB}}
	if _, err := d.stageConfig(req); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(stage, "skills", "beta")); !os.IsNotExist(err) {
		t.Fatalf("beta should be pruned: %v", err)
	}
	req.MCP = nil
	if _, err := d.stageConfig(req); err != nil {
		t.Fatalf("clear mcp: %v", err)
	}
	if _, err := os.Lstat(mcpPath); !os.IsNotExist(err) {
		t.Fatalf("mcp.json should be removed: %v", err)
	}
}

func TestStageConfigInjectsActorOnlyIntoKBServer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QODER_CONFIG_DIR", t.TempDir())
	d := &Driver{}
	readEnv := func(t *testing.T, stage string) map[string]map[string]string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(stage, "mcp.json"))
		if err != nil {
			t.Fatalf("read mcp.json: %v", err)
		}
		var cfg struct {
			MCPServers map[string]struct {
				Env map[string]string `json:"env"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			t.Fatalf("parse mcp.json: %v", err)
		}
		out := make(map[string]map[string]string, len(cfg.MCPServers))
		for key, srv := range cfg.MCPServers {
			out[key] = srv.Env
		}
		return out
	}
	req := driver.Request{
		ConfigScope: "chat-s1",
		Actor:       driver.Actor{SessionID: "s1", TurnID: "t1"},
		MCP: []driver.MCP{
			{Key: driver.SilphiumKBServerKey, Transport: "stdio", Command: "silphium",
				Env: map[string]string{driver.ActorEnv: "stale", "KEEP": "1"}},
			{Key: "fs", Transport: "stdio", Command: "npx",
				Env: map[string]string{driver.ActorEnv: "untouched"}},
		},
	}
	stage, err := d.stageConfig(req)
	if err != nil {
		t.Fatalf("stageConfig: %v", err)
	}
	envs := readEnv(t, stage)
	wantActor := `{"session_id":"s1","turn_id":"t1"}`
	if got := envs[driver.SilphiumKBServerKey][driver.ActorEnv]; got != wantActor {
		t.Fatalf("kb actor env = %q, want %q", got, wantActor)
	}
	if got := envs[driver.SilphiumKBServerKey]["KEEP"]; got != "1" {
		t.Fatalf("kb keep env = %q", got)
	}
	if got := envs["fs"][driver.ActorEnv]; got != "untouched" {
		t.Fatalf("non-kb actor env = %q", got)
	}

	req.Actor = driver.Actor{}
	if stage, err = d.stageConfig(req); err != nil {
		t.Fatalf("restage: %v", err)
	}
	envs = readEnv(t, stage)
	if _, ok := envs[driver.SilphiumKBServerKey][driver.ActorEnv]; ok {
		t.Fatalf("stale actor env kept: %+v", envs[driver.SilphiumKBServerKey])
	}
	if got := envs[driver.SilphiumKBServerKey]["KEEP"]; got != "1" {
		t.Fatalf("kb keep env lost: %q", got)
	}
}

func TestStageConfigValidation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	d := &Driver{}
	if stage, err := d.stageConfig(driver.Request{}); err != nil || stage != "" {
		t.Fatalf("no skills = %q, %v", stage, err)
	}
	if _, err := d.stageConfig(driver.Request{Skills: []driver.Skill{{Key: "Bad Key", Dir: t.TempDir()}}}); err == nil {
		t.Fatal("expected invalid key error")
	}
	if _, err := d.stageConfig(driver.Request{Skills: []driver.Skill{{Key: "a", Dir: ""}}}); err == nil {
		t.Fatal("expected empty dir error")
	}
	if _, err := d.stageConfig(driver.Request{Skills: []driver.Skill{{Key: "a", Dir: t.TempDir()}}}); err == nil {
		t.Fatal("expected missing SKILL.md error")
	}
	if _, err := d.stageConfig(driver.Request{MCP: []driver.MCP{{Key: "Bad Key"}}}); err == nil {
		t.Fatal("expected invalid MCP key error")
	}
	if _, err := d.stageConfig(driver.Request{MCP: []driver.MCP{{Key: "ok", Transport: "stdio", Command: "echo"}}}); err != nil {
		t.Fatalf("mcp only stage: %v", err)
	}
}

func TestStageScopeAndValidSkillName(t *testing.T) {
	if got := stageScope(" bot/../1 "); got != "bot1" {
		t.Fatalf("stageScope = %q", got)
	}
	if got := stageScope("///"); got != "default" {
		t.Fatalf("stageScope empty = %q", got)
	}
	if validSkillName("-a") || validSkillName("A") || validSkillName("..") || validSkillName(strings.Repeat("a", 65)) {
		t.Fatal("unexpected valid skill name")
	}
	if !validSkillName("a_1-z") {
		t.Fatal("expected valid skill name")
	}
}
