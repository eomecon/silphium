package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// TestFormatResult is the regression test for a real run: a finished task
// whose submission was empty read as "nothing happened", and the model spent
// its remaining tool rounds probing the tool.
func TestFormatResult(t *testing.T) {
	tests := []struct {
		name string
		in   Result
		want string
	}{
		{
			name: "a runner that reports nothing extra is passed through",
			in:   Result{Output: "done", Steps: 3},
			want: "done",
		},
		{
			name: "an empty submission still says the task finished",
			in:   Result{Steps: 4, Status: "Submitted"},
			want: "任务已完成（Submitted，共 4 步）。\n最后一条命令的输出：\n（没有输出）\n",
		},
		{
			name: "the last command's output is the evidence",
			in:   Result{Steps: 2, Status: "Submitted", LastOutput: " 3 README.md\n"},
			want: "任务已完成（Submitted，共 2 步）。\n最后一条命令的输出：\n 3 README.md\n",
		},
		{
			name: "the runner's own report is what the task asked for",
			in:   Result{Steps: 2, Status: "Submitted", Message: "README now has 4 lines."},
			want: "任务已完成（Submitted，共 2 步）。\n执行器的说明：\nREADME now has 4 lines.\n最后一条命令的输出：\n（没有输出）\n",
		},
		{
			name: "a submission is kept",
			in:   Result{Output: " done ", Steps: 1, Status: "Submitted"},
			want: "任务已完成（Submitted，共 1 步）。\ndone\n最后一条命令的输出：\n（没有输出）\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatResult(tc.in); got != tc.want {
				t.Fatalf("formatResult =\n%q\nwant\n%q", got, tc.want)
			}
		})
	}
}

// TestFormatResultIsBounded: neither part may flood the model's context.
func TestFormatResultIsBounded(t *testing.T) {
	got := formatResult(Result{Output: strings.Repeat("x", resultPartLimit*2), Status: "Submitted",
		LastOutput: strings.Repeat("y", resultPartLimit*2)})
	if n := len([]rune(got)); n > 2*resultPartLimit+100 {
		t.Fatalf("result is %d runes, want it bounded by %d per part", n, resultPartLimit)
	}
}

// TestExecTaskReturnsRunSummary checks the summary survives the registry,
// which is what the model actually receives.
func TestExecTaskReturnsRunSummary(t *testing.T) {
	runner := &fakeRunner{result: Result{Steps: 2, Status: "Submitted", LastOutput: "ok\n"}}
	registry := NewRegistry(RegistryConfig{Runner: runner, ExecRoot: t.TempDir()})
	args := json.RawMessage(`{"instruction":"test","workdir":"` + registry.execRoot + `"}`)
	output, err := registry.Execute(context.Background(), "exec_task", args)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	want := "任务已完成（Submitted，共 2 步）。\n最后一条命令的输出：\nok\n"
	if output != want {
		t.Fatalf("output = %q, want %q", output, want)
	}
}

// TestExecTaskFailureIsReadable: a failed run reaches the model as the
// runner's own reason, not as a stack or an empty string.
func TestExecTaskFailureIsReadable(t *testing.T) {
	runner := &fakeRunner{err: errors.New(`heron: run ended with exit status "LimitsExceeded" after 10 model call(s)`)}
	registry := NewRegistry(RegistryConfig{Runner: runner, ExecRoot: t.TempDir()})
	args := json.RawMessage(`{"instruction":"test","workdir":"` + registry.execRoot + `"}`)
	_, err := registry.Execute(context.Background(), "exec_task", args)
	if err == nil || !strings.Contains(err.Error(), "LimitsExceeded") {
		t.Fatalf("err = %v, want it to name the exit status", err)
	}
}
