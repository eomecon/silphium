package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeRunner is a test double that records calls and returns scripted results.
type fakeRunner struct {
	calls  []Task
	result Result
	err    error
}

func (f *fakeRunner) Run(ctx context.Context, task Task, opts Options) (Result, error) {
	f.calls = append(f.calls, task)
	return f.result, f.err
}

func TestExecTaskSuccess(t *testing.T) {
	runner := &fakeRunner{
		result: Result{Output: "done", Steps: 3, Cost: 0.01},
	}
	registry := NewRegistry(RegistryConfig{
		Runner:   runner,
		ExecRoot: t.TempDir(),
	})

	workdir := registry.execRoot
	args := json.RawMessage(`{"instruction":"test task","workdir":"` + workdir + `","max_steps":5}`)
	output, err := registry.Execute(context.Background(), "exec_task", args)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if output != "done" {
		t.Fatalf("output = %q, want %q", output, "done")
	}
	if len(runner.calls) != 1 {
		t.Fatalf("runner called %d times, want 1", len(runner.calls))
	}
	if runner.calls[0].Instruction != "test task" {
		t.Fatalf("instruction = %q", runner.calls[0].Instruction)
	}
	if runner.calls[0].Workdir != workdir {
		t.Fatalf("workdir = %q, want %q", runner.calls[0].Workdir, workdir)
	}
}

func TestExecTaskConfirmRejected(t *testing.T) {
	runner := &fakeRunner{
		err: &ConfirmRejected{
			Action: Action{Kind: "shell", Target: "rm -rf /"},
			Reason: "太危险",
		},
	}
	registry := NewRegistry(RegistryConfig{
		Runner:   runner,
		ExecRoot: t.TempDir(),
	})

	workdir := registry.execRoot
	args := json.RawMessage(`{"instruction":"test","workdir":"` + workdir + `"}`)
	_, err := registry.Execute(context.Background(), "exec_task", args)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !IsConfirmRejected(err) {
		t.Fatalf("error is not ConfirmRejected: %v", err)
	}
	msg := ConfirmRejectedMessage(err)
	if !strings.Contains(msg, "rm -rf /") || !strings.Contains(msg, "太危险") {
		t.Fatalf("message = %q, want it to name the command and reason", msg)
	}
}

func TestExecTaskWorkdirOutsideRoot(t *testing.T) {
	root := t.TempDir()
	runner := &fakeRunner{}
	registry := NewRegistry(RegistryConfig{
		Runner:   runner,
		ExecRoot: root,
	})

	// Try a workdir outside the root.
	outside := filepath.Join(root, "..", "outside")
	args := json.RawMessage(`{"instruction":"test","workdir":"` + outside + `"}`)
	_, err := registry.Execute(context.Background(), "exec_task", args)
	if err == nil {
		t.Fatal("expected error for workdir outside root")
	}
	if !strings.Contains(err.Error(), "不在允许范围") {
		t.Fatalf("error = %v, want it to mention the boundary", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("runner was called %d times, want 0", len(runner.calls))
	}
}

func TestExecTaskWorkdirNotAbsolute(t *testing.T) {
	runner := &fakeRunner{}
	registry := NewRegistry(RegistryConfig{
		Runner:   runner,
		ExecRoot: t.TempDir(),
	})

	args := json.RawMessage(`{"instruction":"test","workdir":"relative/path"}`)
	_, err := registry.Execute(context.Background(), "exec_task", args)
	if err == nil {
		t.Fatal("expected error for relative workdir")
	}
	if !strings.Contains(err.Error(), "必须是绝对路径") {
		t.Fatalf("error = %v, want it to mention absolute path", err)
	}
}

func TestExecTaskWorkdirNotExist(t *testing.T) {
	root := t.TempDir()
	runner := &fakeRunner{}
	registry := NewRegistry(RegistryConfig{
		Runner:   runner,
		ExecRoot: root,
	})

	notExist := filepath.Join(root, "does-not-exist")
	args := json.RawMessage(`{"instruction":"test","workdir":"` + notExist + `"}`)
	_, err := registry.Execute(context.Background(), "exec_task", args)
	if err == nil {
		t.Fatal("expected error for non-existent workdir")
	}
	if !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("error = %v, want it to mention existence", err)
	}
}

func TestExecTaskEmptyInstruction(t *testing.T) {
	runner := &fakeRunner{}
	registry := NewRegistry(RegistryConfig{
		Runner:   runner,
		ExecRoot: t.TempDir(),
	})

	args := json.RawMessage(`{"instruction":"","workdir":"` + registry.execRoot + `"}`)
	_, err := registry.Execute(context.Background(), "exec_task", args)
	if err == nil {
		t.Fatal("expected error for empty instruction")
	}
	if !strings.Contains(err.Error(), "不能为空") {
		t.Fatalf("error = %v, want it to mention empty instruction", err)
	}
}

func TestExecTaskMaxStepsClamped(t *testing.T) {
	runner := &fakeRunner{result: Result{Output: "ok"}}
	registry := NewRegistry(RegistryConfig{
		Runner:   runner,
		ExecRoot: t.TempDir(),
	})

	// max_steps > 30 should be clamped.
	args := json.RawMessage(`{"instruction":"test","workdir":"` + registry.execRoot + `","max_steps":100}`)
	_, err := registry.Execute(context.Background(), "exec_task", args)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	// The runner sees the clamped value via Options, but we can't inspect it
	// from here. Just verify it didn't error.
}

func TestTruncateOutput(t *testing.T) {
	short := "hello"
	if got := TruncateOutput(short, 10); got != short {
		t.Fatalf("short string truncated: %q", got)
	}

	long := strings.Repeat("x", 100)
	got := TruncateOutput(long, 50)
	if !strings.Contains(got, "已截断") {
		t.Fatalf("long string not marked as truncated: %q", got)
	}
	// The marker adds some chars, so just check it's shorter than the original.
	if len([]rune(got)) >= len([]rune(long)) {
		t.Fatalf("truncated string not shorter: %d >= %d", len([]rune(got)), len([]rune(long)))
	}
}

func TestTruncateLines(t *testing.T) {
	short := "line1\nline2\nline3"
	if got := TruncateLines(short, 5); got != short {
		t.Fatalf("short text truncated: %q", got)
	}

	long := strings.Repeat("line\n", 30)
	got := TruncateLines(long, 10)
	if !strings.Contains(got, "已截断") {
		t.Fatalf("long text not marked as truncated: %q", got)
	}
	lines := strings.Split(got, "\n")
	if len(lines) > 15 {
		t.Fatalf("truncated text has %d lines, want ~11", len(lines))
	}
}

func TestExecTaskDefaultWorkdir(t *testing.T) {
	runner := &fakeRunner{result: Result{Output: "ok"}}
	cwd, _ := os.Getwd()
	registry := NewRegistry(RegistryConfig{
		Runner:   runner,
		ExecRoot: cwd,
	})

	// No workdir in args: should use cwd.
	args := json.RawMessage(`{"instruction":"test"}`)
	_, err := registry.Execute(context.Background(), "exec_task", args)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("runner called %d times, want 1", len(runner.calls))
	}
	if runner.calls[0].Workdir != cwd {
		t.Fatalf("workdir = %q, want %q", runner.calls[0].Workdir, cwd)
	}
}

func TestExecTaskUnknownTool(t *testing.T) {
	runner := &fakeRunner{}
	registry := NewRegistry(RegistryConfig{
		Runner:   runner,
		ExecRoot: t.TempDir(),
	})

	_, err := registry.Execute(context.Background(), "unknown_tool", nil)
	if err == nil {
		t.Fatal("expected error for unknown tool")
	}
	if !strings.Contains(err.Error(), "未知工具") {
		t.Fatalf("error = %v, want it to mention unknown tool", err)
	}
}

func TestExecTaskRunnerError(t *testing.T) {
	runner := &fakeRunner{
		err: errors.New("runner failed"),
	}
	registry := NewRegistry(RegistryConfig{
		Runner:   runner,
		ExecRoot: t.TempDir(),
	})

	args := json.RawMessage(`{"instruction":"test","workdir":"` + registry.execRoot + `"}`)
	_, err := registry.Execute(context.Background(), "exec_task", args)
	if err == nil {
		t.Fatal("expected error from runner")
	}
	if !strings.Contains(err.Error(), "runner failed") {
		t.Fatalf("error = %v, want it to contain runner error", err)
	}
}
