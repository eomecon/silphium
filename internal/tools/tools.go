// Package tools is the tool registry for silphium. It owns exec_task, the only
// tool in v1, and the Runner interface that wraps heron.Run so tests can
// substitute a fake.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/core"
)

// Runner is the execution contract. One implementation wraps heron.Run; tests
// substitute a fake that records calls and returns scripted results.
type Runner interface {
	// Run executes one task and returns its result. The context is the same
	// one the tool received, so cancellation propagates.
	Run(ctx context.Context, task Task, opts Options) (Result, error)
}

// Task is one unit of work handed to a Runner.
type Task struct {
	Instruction string
	Workdir     string
}

// Options configures one run.
type Options struct {
	// MaxSteps caps the number of model calls. Zero means the runner's default.
	MaxSteps int
	// OnEvent observes every step. nil disables events.
	OnEvent func(Event)
	// Confirm is called once per action when Mode is "confirm". Returning
	// false aborts the run with an error that names the rejected action.
	Confirm func(ctx context.Context, a Action) (bool, error)
	// Mode is "yolo" or "confirm". Empty means "yolo".
	Mode string
}

// Event is one observation from a run.
type Event struct {
	Kind   string // assistant | tool | exit | done
	Detail string
}

// Action is one pending action, for Confirm to judge.
type Action struct {
	Kind   string // shell
	Target string // command text
}

// Result is what a finished run returns.
type Result struct {
	// Output is the submission the runner finished with. For heron that is
	// only the text after its completion marker, which is often empty.
	Output string
	Steps  int
	Cost   float64
	// Status is the runner's own exit status for the whole run, such as
	// heron's "Submitted". Empty when the runner does not report one.
	Status string
	// Message is the runner's last report in its own words: for heron, the
	// text of the model's final reply. Empty when the runner does not report
	// one.
	Message string
	// LastOutput is the output of the last command the run executed. Empty
	// when no command produced output or the runner does not report it.
	LastOutput string
}

// resultPartLimit bounds each part of the text a finished run hands back to
// the model.
const resultPartLimit = 2000

// formatResult is what the model reads for a finished run.
//
// The submission alone is not enough: a model that just echoes heron's
// completion marker submits nothing, and an empty tool result reads as
// "nothing happened". Seen in a real run, the model then spent its remaining
// tool rounds probing the tool. So the result says how the run ended and
// shows the output of the last command, which is usually the evidence the
// task asked for. A runner that reports none of this is passed through
// unchanged.
func formatResult(r Result) string {
	if r.Status == "" && r.Message == "" && r.LastOutput == "" {
		return r.Output
	}
	var b strings.Builder
	if r.Status != "" {
		fmt.Fprintf(&b, "任务已完成（%s，共 %d 步）。\n", r.Status, r.Steps)
	}
	if out := strings.TrimSpace(r.Output); out != "" {
		b.WriteString(clip(out, resultPartLimit))
		b.WriteString("\n")
	}
	// The report is what the task actually asked for when the last command
	// was only the completion marker.
	if msg := strings.TrimSpace(r.Message); msg != "" {
		b.WriteString("执行器的说明：\n")
		b.WriteString(clip(msg, resultPartLimit))
		b.WriteString("\n")
	}
	if r.Status != "" {
		b.WriteString("最后一条命令的输出：\n")
		last := strings.TrimRight(strings.TrimLeft(r.LastOutput, "\n"), "\n")
		if last == "" {
			b.WriteString("（没有输出）")
		} else {
			b.WriteString(clip(last, resultPartLimit))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// Registry is the tool list the core sees. It holds one tool: exec_task.
type Registry struct {
	runner Runner
	// execRoot is the allowed root for workdir. Empty means the process's
	// current directory at startup.
	execRoot string
	// confirm is the approval callback. nil means yolo.
	confirm func(ctx context.Context, a Action) (bool, error)
	// onEvent observes every step. nil disables events.
	onEvent func(Event)
	// onCreate is called before the runner starts, with the task_run id.
	onCreate func(taskRunID string)
	// onFinish is called after the runner returns, with the terminal state.
	onFinish func(taskRunID, status string, steps int, cost float64)
}

// RegistryConfig configures a Registry.
type RegistryConfig struct {
	Runner   Runner
	ExecRoot string
	Confirm  func(ctx context.Context, a Action) (bool, error)
	OnEvent  func(Event)
	OnCreate func(taskRunID string)
	OnFinish func(taskRunID, status string, steps int, cost float64)
}

// NewRegistry builds a Registry. runner must not be nil.
func NewRegistry(cfg RegistryConfig) *Registry {
	if cfg.Runner == nil {
		panic("tools: Runner is nil")
	}
	root := cfg.ExecRoot
	if root == "" {
		root, _ = os.Getwd()
	}
	return &Registry{
		runner:   cfg.Runner,
		execRoot: root,
		confirm:  cfg.Confirm,
		onEvent:  cfg.OnEvent,
		onCreate: cfg.OnCreate,
		onFinish: cfg.OnFinish,
	}
}

// List implements core.Tools.
func (r *Registry) List() []core.Tool {
	return []core.Tool{{
		Name:        "exec_task",
		Description: "执行一个子任务：给一段指令，让执行器在指定目录里跑命令直到完成。用于改文件、跑测试、部署等需要多步操作的任务。",
		Schema: `{
			"type": "object",
			"properties": {
				"instruction": {"type": "string", "description": "要执行的任务描述"},
				"workdir": {"type": "string", "description": "工作目录，必须是绝对路径且在允许范围内；省略则用当前目录"},
				"max_steps": {"type": "integer", "description": "最大步数，1..30，默认 10", "minimum": 1, "maximum": 30}
			},
			"required": ["instruction"]
		}`,
		Capability: "exec",
	}}
}

// Execute implements core.Tools.
func (r *Registry) Execute(ctx context.Context, name string, args json.RawMessage) (string, error) {
	if name != "exec_task" {
		return "", fmt.Errorf("未知工具 %q", name)
	}
	var params struct {
		Instruction string `json:"instruction"`
		Workdir     string `json:"workdir"`
		MaxSteps    int    `json:"max_steps"`
	}
	if err := json.Unmarshal(args, &params); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}
	if strings.TrimSpace(params.Instruction) == "" {
		return "", errors.New("instruction 不能为空")
	}
	if params.MaxSteps < 0 {
		return "", errors.New("max_steps 不能为负")
	}
	if params.MaxSteps > 30 {
		params.MaxSteps = 30
	}
	if params.MaxSteps == 0 {
		params.MaxSteps = 10
	}

	workdir := params.Workdir
	if workdir == "" {
		workdir, _ = os.Getwd()
	}
	if !filepath.IsAbs(workdir) {
		return "", fmt.Errorf("workdir 必须是绝对路径: %q", workdir)
	}
	if !r.isWithinRoot(workdir) {
		return "", fmt.Errorf("workdir %q 不在允许范围 %q 内", workdir, r.execRoot)
	}
	if info, err := os.Stat(workdir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("workdir %q 不存在或不是目录", workdir)
	}

	task := Task{Instruction: params.Instruction, Workdir: workdir}
	opts := Options{
		MaxSteps: params.MaxSteps,
		OnEvent:  r.onEvent,
		Confirm:  r.confirm,
		Mode:     modeOf(r.confirm),
	}

	// Notify the caller that a task_run is about to start. The id is generated
	// by the store; the caller (CLI) wires onCreate to capture it.
	taskRunID := ""
	if r.onCreate != nil {
		// The caller generates the id and passes it back via a closure.
		// For now, we just signal "about to create".
	}
	_ = taskRunID

	result, err := r.runner.Run(ctx, task, opts)
	if err != nil {
		if r.onFinish != nil {
			r.onFinish(taskRunID, "failed", 0, 0)
		}
		return "", err
	}
	if r.onFinish != nil {
		r.onFinish(taskRunID, "done", result.Steps, result.Cost)
	}
	return formatResult(result), nil
}

// isWithinRoot reports whether path is within execRoot.
func (r *Registry) isWithinRoot(path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	root, err := filepath.Abs(r.execRoot)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return false
	}
	return !strings.HasPrefix(rel, "..")
}

// modeOf returns the mode string for Options.
func modeOf(confirm func(context.Context, Action) (bool, error)) string {
	if confirm == nil {
		return "yolo"
	}
	return "confirm"
}

// ConfirmRejected is the error a Runner returns when the user refused an
// action. The tool layer catches it and turns it into a tool result instead of
// letting the whole conversation fail.
type ConfirmRejected struct {
	Action Action
	Reason string
}

func (e *ConfirmRejected) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("用户拒绝了命令 %q；理由：%s", e.Action.Target, e.Reason)
	}
	return fmt.Sprintf("用户拒绝了命令 %q", e.Action.Target)
}

// IsConfirmRejected reports whether err is a ConfirmRejected.
func IsConfirmRejected(err error) bool {
	var rej *ConfirmRejected
	return errors.As(err, &rej)
}

// ConfirmRejectedMessage is the tool result handed back to the model when the
// user refused an action. It names the command and the reason so the model can
// try a different approach.
func ConfirmRejectedMessage(err error) string {
	var rej *ConfirmRejected
	if !errors.As(err, &rej) {
		return err.Error()
	}
	if rej.Reason != "" {
		return fmt.Sprintf("用户拒绝了命令 %q；理由：%s。请换一种方案。", rej.Action.Target, rej.Reason)
	}
	return fmt.Sprintf("用户拒绝了命令 %q。请换一种方案。", rej.Action.Target)
}

// TruncateOutput shortens s to max runes, appending a marker if truncated.
func TruncateOutput(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + fmt.Sprintf("\n…（已截断，共 %d 字符）", len(runes))
}

// TruncateLines shortens s to max lines, appending a marker if truncated.
func TruncateLines(s string, max int) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= max {
		return s
	}
	return strings.Join(lines[:max], "\n") + fmt.Sprintf("\n…（已截断，共 %d 行）", len(lines))
}

// Now is the time source. Tests can override it.
var Now = time.Now
