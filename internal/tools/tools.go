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
//
// There is no per-command approval here: the user approves the dispatch once,
// before the runner starts, and the runner then executes the whole task
// without asking again.
type Options struct {
	// MaxSteps caps the number of model calls. Zero means the runner's default.
	MaxSteps int
	// OnEvent observes every step. nil disables events.
	OnEvent func(Event)
}

// Event is one observation from a run.
type Event struct {
	Kind   string // assistant | tool | exit | done
	Detail string
}

// Approval is one dispatch waiting for the user's decision. It carries what
// the user needs to judge the task as a whole: the instruction, the directory
// it runs in, and how many model steps it may take.
type Approval struct {
	Instruction string
	Workdir     string
	MaxSteps    int
}

// Decision is the answer to one Approval. Reason is what the user typed
// instead of yes; it is empty for a plain refusal.
type Decision struct {
	Approved bool
	Reason   string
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
// Registry is the tool registry. It owns exec_task and recall_memory, and
// dispatches calls to the right one.
type Registry struct {
	runner Runner
	// execRoot is the allowed root for workdir. Empty means the process's
	// current directory at startup.
	execRoot string
	// approve is the dispatch approval. nil means --yes: everything runs
	// without asking.
	approve func(ctx context.Context, a Approval) (Decision, error)
	// onReject records a refused dispatch. nil keeps no record.
	onReject func(ctx context.Context, task Task, steps int, reason string) error
	// onEvent observes every step. nil disables events.
	onEvent func(Event)
	// memory is the memory layer for recall_memory. nil disables the tool.
	memory Memory
	// turns is the history layer for search_turns. nil disables the tool.
	turns TurnSearcher
	// session resolves the current session id for search_turns' default.
	session func() string
}

// RegistryConfig configures a Registry.
type RegistryConfig struct {
	Runner   Runner
	ExecRoot string
	// Approve asks once per exec_task call, before the runner starts.
	Approve func(ctx context.Context, a Approval) (Decision, error)
	// OnReject records a refused dispatch as an aborted task_run plus one
	// run_event. A refusal that leaves no trace is indistinguishable from a
	// dispatch the model never made.
	OnReject func(ctx context.Context, task Task, steps int, reason string) error
	OnEvent  func(Event)
	// Memory is the memory layer for recall_memory. nil disables the tool.
	Memory Memory
	// Turns is the history layer for search_turns. nil disables the tool.
	Turns TurnSearcher
	// Session resolves the current session id, the default target of
	// search_turns. nil means a call must name its session.
	Session func() string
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
		approve:  cfg.Approve,
		onReject: cfg.OnReject,
		onEvent:  cfg.OnEvent,
		memory:   cfg.Memory,
		turns:    cfg.Turns,
		session:  cfg.Session,
	}
}

// List implements core.Tools.
func (r *Registry) List() []core.Tool {
	tools := []core.Tool{{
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
	if r.memory != nil {
		recall := NewRecallMemory(r.memory)
		tools = append(tools, core.Tool{
			Name:        recall.Name(),
			Description: recall.Description(),
			Schema:      string(recall.Parameters()),
			Capability:  recall.Capability(),
		})
	}
	if r.turns != nil {
		search := NewSearchTurns(r.turns, r.session)
		tools = append(tools, core.Tool{
			Name:        search.Name(),
			Description: search.Description(),
			Schema:      string(search.Parameters()),
			Capability:  search.Capability(),
		})
	}
	return tools
}

// Execute implements core.Tools.
func (r *Registry) Execute(ctx context.Context, name string, args json.RawMessage) (string, error) {
	switch name {
	case "exec_task":
		return r.executeTask(ctx, args)
	case "recall_memory":
		if r.memory == nil {
			return "", fmt.Errorf("recall_memory 未启用")
		}
		recall := NewRecallMemory(r.memory)
		return recall.Execute(ctx, args)
	case "search_turns":
		if r.turns == nil {
			return "", fmt.Errorf("search_turns 未启用")
		}
		search := NewSearchTurns(r.turns, r.session)
		return search.Execute(ctx, args)
	default:
		return "", fmt.Errorf("未知工具 %q", name)
	}
}

// executeTask runs exec_task.
func (r *Registry) executeTask(ctx context.Context, args json.RawMessage) (string, error) {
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

	// Approval happens here, once per dispatch, and only here: the runner
	// executes the whole task without further prompts. A refusal is not an
	// error, because the turn must survive it: the model gets a tool result
	// it can act on and changes its plan.
	if r.approve != nil {
		decision, err := r.approve(ctx, Approval{
			Instruction: task.Instruction,
			Workdir:     task.Workdir,
			MaxSteps:    params.MaxSteps,
		})
		if err != nil {
			return "", err
		}
		if !decision.Approved {
			reason := strings.TrimSpace(decision.Reason)
			if reason == "" {
				reason = "用户拒绝"
			}
			if r.onReject != nil {
				// A failed record is not a failed refusal: the model still
				// needs the answer, and a database error is not something it
				// can act on. This matches how run_event writes fail silently.
				_ = r.onReject(ctx, task, params.MaxSteps, reason)
			}
			return RejectionResult(reason), nil
		}
	}

	opts := Options{
		MaxSteps: params.MaxSteps,
		OnEvent:  r.onEvent,
	}

	result, err := r.runner.Run(ctx, task, opts)
	if err != nil {
		return "", err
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

// RejectionResult is the tool result handed back to the model when the user
// refuses a dispatch. It says what happened and what the model can do about
// it, so the model changes its plan instead of retrying the same call.
func RejectionResult(reason string) string {
	return fmt.Sprintf("用户拒绝这次执行：%s。可以修改 instruction 或改用别的办法。", reason)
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
