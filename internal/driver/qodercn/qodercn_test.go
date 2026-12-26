//go:build !windows

package qodercn

import (
	"context"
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
	})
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
