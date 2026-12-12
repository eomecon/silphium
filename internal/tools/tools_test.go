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

// scriptedApprover answers each dispatch from a script and records what the
// user was shown, so a test can assert the prompt happened exactly once.
type scriptedApprover struct {
	calls   []Approval
	answers []Decision
}

func (s *scriptedApprover) approve(_ context.Context, a Approval) (Decision, error) {
	s.calls = append(s.calls, a)
	if len(s.calls) > len(s.answers) {
		return Decision{Approved: true}, nil
	}
	return s.answers[len(s.calls)-1], nil
}

// rejectedDispatch is one refused dispatch as the recorder saw it.
type rejectedDispatch struct {
	task   Task
	steps  int
	reason string
}

type rejectRecorder struct {
	calls []rejectedDispatch
}

func (r *rejectRecorder) record(_ context.Context, task Task, steps int, reason string) error {
	r.calls = append(r.calls, rejectedDispatch{task: task, steps: steps, reason: reason})
	return nil
}

// TestExecTaskApprovedOnce: one dispatch, one question, one runner call. The
// whole task then runs on that single answer.
func TestExecTaskApprovedOnce(t *testing.T) {
	runner := &fakeRunner{result: Result{Output: "done", Steps: 3}}
	approver := &scriptedApprover{answers: []Decision{{Approved: true}}}
	registry := NewRegistry(RegistryConfig{
		Runner:   runner,
		ExecRoot: t.TempDir(),
		Approve:  approver.approve,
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
	if len(approver.calls) != 1 {
		t.Fatalf("approved %d times, want exactly 1", len(approver.calls))
	}
	if a := approver.calls[0]; a.Instruction != "test task" || a.Workdir != workdir || a.MaxSteps != 5 {
		t.Fatalf("approval = %+v", a)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("runner called %d times, want 1", len(runner.calls))
	}
}

// TestExecTaskDispatchRejected: a refusal runs nothing, records an aborted
// dispatch, and comes back as a normal tool result so the turn survives and
// the model can change its plan.
func TestExecTaskDispatchRejected(t *testing.T) {
	runner := &fakeRunner{}
	approver := &scriptedApprover{answers: []Decision{{Reason: "先别动这个仓库"}}}
	recorder := &rejectRecorder{}
	registry := NewRegistry(RegistryConfig{
		Runner:   runner,
		ExecRoot: t.TempDir(),
		Approve:  approver.approve,
		OnReject: recorder.record,
	})

	workdir := registry.execRoot
	args := json.RawMessage(`{"instruction":"改 README","workdir":"` + workdir + `","max_steps":7}`)
	output, err := registry.Execute(context.Background(), "exec_task", args)
	if err != nil {
		t.Fatalf("a refused dispatch must not fail the tool call: %v", err)
	}
	if !strings.Contains(output, "用户拒绝这次执行") || !strings.Contains(output, "先别动这个仓库") {
		t.Fatalf("result = %q, want the refusal and the reason", output)
	}
	if !strings.Contains(output, "修改 instruction") {
		t.Fatalf("result = %q, want the model told what it can do", output)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("runner was called %d times after a refusal, want 0", len(runner.calls))
	}
	if len(recorder.calls) != 1 {
		t.Fatalf("recorded %d refused dispatches, want 1", len(recorder.calls))
	}
	if got := recorder.calls[0]; got.task.Instruction != "改 README" || got.task.Workdir != workdir || got.steps != 7 || got.reason != "先别动这个仓库" {
		t.Fatalf("recorded = %+v", got)
	}
}

// TestExecTaskEmptyReasonNamesTheRefusal: a bare refusal still gives the model
// a reason to work with instead of an empty sentence.
func TestExecTaskEmptyReasonNamesTheRefusal(t *testing.T) {
	approver := &scriptedApprover{answers: []Decision{{}}}
	registry := NewRegistry(RegistryConfig{
		Runner:   &fakeRunner{},
		ExecRoot: t.TempDir(),
		Approve:  approver.approve,
	})
	output, err := registry.Execute(context.Background(), "exec_task",
		json.RawMessage(`{"instruction":"x","workdir":"`+registry.execRoot+`"}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(output, "用户拒绝") {
		t.Fatalf("result = %q", output)
	}
}

// TestExecTaskWithoutApprovalRuns: --yes wires no Approve callback, so nothing
// is asked and the runner starts directly.
func TestExecTaskWithoutApprovalRuns(t *testing.T) {
	runner := &fakeRunner{result: Result{Output: "ok"}}
	registry := NewRegistry(RegistryConfig{
		Runner:   runner,
		ExecRoot: t.TempDir(),
	})
	if _, err := registry.Execute(context.Background(), "exec_task",
		json.RawMessage(`{"instruction":"x","workdir":"`+registry.execRoot+`"}`)); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("runner called %d times, want 1", len(runner.calls))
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
	approver := &scriptedApprover{answers: []Decision{{Approved: true}}}
	registry := NewRegistry(RegistryConfig{
		Runner:   runner,
		ExecRoot: t.TempDir(),
		Approve:  approver.approve,
	})

	// max_steps > 30 should be clamped, and the clamped budget is what the
	// user is shown: the prompt must not promise a runtime that cannot happen.
	args := json.RawMessage(`{"instruction":"test","workdir":"` + registry.execRoot + `","max_steps":100}`)
	_, err := registry.Execute(context.Background(), "exec_task", args)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if len(approver.calls) != 1 || approver.calls[0].MaxSteps != 30 {
		t.Fatalf("approval = %+v, want one approval with max_steps 30", approver.calls)
	}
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
