// Package heron runs one agent task: a model that answers with bash commands,
// a local environment that executes them, and a loop that ties the two
// together until the task submits.
//
// It is the library surface over internal/agent; the loop itself is not
// duplicated here. The CLI in cmd/heron does not use this package yet.
//
//	res, err := heron.Run(ctx, heron.Task{Instruction: "add a README", Workdir: dir},
//	    heron.Options{Client: myClient, MaxSteps: 20})
package heron

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eomecon/heron/internal/action"
	"github.com/eomecon/heron/internal/agent"
	"github.com/eomecon/heron/internal/env"
	"github.com/eomecon/heron/internal/jsonx"
	"github.com/eomecon/heron/internal/model"
	"github.com/eomecon/heron/internal/msg"
	"github.com/eomecon/heron/internal/prompt"
)

// Mode 决定动作执行前是否需要外部确认。只接受 ModeYolo 或 ModeConfirm，
// 其它值（包括拼写错误、CLI 的 "human"）会被 Run 拒绝，不会静默退化成 yolo。
type Mode string

const (
	// ModeYolo 直接执行动作，不询问（默认）。
	ModeYolo Mode = "yolo"
	// ModeConfirm 每个动作执行前调用 Options.Confirm，被拒绝则中止任务。
	ModeConfirm Mode = "confirm"
)

// Action 是一次待执行的动作，供 Confirm 判断。
type Action struct {
	Kind   string // 动作类型，如 "shell"
	Target string // 主要目标，如命令文本
	Detail string // 其余可读细节（可为空）
}

// Task is one unit of work.
type Task struct {
	// Instruction is what the agent should do. Required.
	Instruction string
	// Workdir is where the agent's bash commands run. Empty means the
	// working directory of the calling process.
	Workdir string
}

// Message is one model message: role and content plus any provider fields
// such as tool_calls, passed through untouched.
//
// It is public, and a plain map, so that a Client can be written in another
// module: Go forbids importing internal/ from outside this module, so a
// signature that named internal/msg would leave Client implementable only in
// here.
//
// A Client receives the conversation without heron's bookkeeping ("extra")
// and replies in the shape an OpenAI-compatible provider uses. To run a
// command, reply with top-level tool_calls; heron decodes them for the loop:
//
//	heron.Message{
//		"role": "assistant",
//		"tool_calls": []any{map[string]any{
//			"id":   "call_1",
//			"type": "function",
//			"function": map[string]any{
//				"name":      "bash",
//				"arguments": `{"command":"ls"}`,
//			},
//		}},
//	}
//
// A reply without tool_calls is a format error to the loop, which asks the
// model again. Cost and usage are reported under "extra" as the built-in
// clients do: heron.Message{"role": "assistant", "extra": map[string]any{"cost": 0.01}}.
type Message map[string]any

// Client is the transport contract: send one conversation, get one reply.
// Implementations live in the caller's module; the default client wraps
// internal/model's chat transport.
type Client interface {
	Query(msgs []Message) (Message, error)
}

// Event is one observation handed to Options.OnEvent.
//
// Kind is the role of the message the loop just recorded: "assistant" carries
// the model's text followed by one "$ <command>" line per requested command,
// "tool" carries the command output, "system" and "user" carry the rendered
// prompts, "exit" carries the exit status. A final event of Kind "done"
// summarizes the run as "status=<exit status> steps=<model calls> cost=<USD>".
type Event struct {
	Kind   string
	Detail string
}

// Options configures one run.
type Options struct {
	// Gateway is the base URL of the gateway's OpenAI-compatible API, used
	// only when Client is nil.
	Gateway string
	// Token is the device token the gateway issued. The default client sends
	// it as its bearer credential; nothing else reads it.
	Token string
	// Model is the model name the default client asks the gateway for, used
	// only when Client is nil. Empty means "auto", the gateway's model that
	// picks a route by itself.
	Model string
	// Client is the transport to use. When set, Gateway, Token and Model are
	// all ignored; nil means build the default client from them.
	Client Client
	// MaxSteps caps the number of model calls. Must be greater than 0: a
	// library run is never unbounded.
	MaxSteps int
	// OnEvent observes every message of the run, plus a final "done" event.
	// nil disables events.
	OnEvent func(Event)
	// Mode decides whether actions run directly (ModeYolo, the default) or
	// require external approval (ModeConfirm). An empty value is treated as
	// ModeYolo for backward compatibility.
	Mode Mode
	// Confirm is called once per action when Mode is ModeConfirm. Returning
	// false aborts the run with an error that names the rejected action.
	// Returning a non-nil error aborts the run wrapping that error. Required
	// when Mode is ModeConfirm; Run fails fast otherwise.
	//
	// The callback is invoked synchronously for each command in the batch:
	// the task blocks until Confirm returns, so do not perform long-running
	// interaction without a timeout. Action.Kind is always "shell" (the
	// internal confirmation hook only handles shell commands); Action.Target
	// is the command text.
	Confirm func(ctx context.Context, a Action) (bool, error)
}

// Result is what a finished run returns.
type Result struct {
	// Output is the submission the agent finished with.
	Output string
	// Steps is the number of model calls the run made.
	Steps int
}

const (
	// statusSubmitted is the exit status the loop reports when the agent
	// submitted; every other status is a failure.
	statusSubmitted = "Submitted"
	// defaultModel is the gateway's model that routes by itself, used when
	// Options.Model is empty.
	defaultModel = "auto"
	// defaultCommandTimeout bounds one bash command, like the CLI's default.
	defaultCommandTimeout = 30 * time.Second
	// defaultMaxConsecutiveFmtErr is how many unusable replies in a row end
	// the run, like the CLI's default.
	defaultMaxConsecutiveFmtErr = 3
)

// Run executes one task to completion and returns its submission.
//
// A run that ends for any reason other than a submission (step limit,
// repeated format errors, transport failure) returns an error naming the
// exit status. Invalid arguments return an error before anything runs.
//
// Canceling ctx makes Run return an error wrapping ctx.Err(). The step in
// flight still finishes in the background, then the loop stops at its next
// model call, so OnEvent can still fire for that step after Run has returned.
func Run(ctx context.Context, t Task, o Options) (*Result, error) {
	if err := validate(t, o); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("heron: run not started: %w", err)
	}

	client := o.Client
	if client == nil {
		// The gateway token is the only credential; no environment variable
		// is consulted, so Options alone decides what the run can reach.
		name := o.Model
		if name == "" {
			name = defaultModel
		}
		client = chatClient{Chat: model.NewChat(model.Config{
			Name:    name,
			BaseURL: o.Gateway,
			APIKey:  o.Token,
		}, func(string) string { return "" })}
	}

	// Determine the agent mode: empty or ModeYolo → "yolo", ModeConfirm → "confirm".
	// validate() already rejected ModeConfirm without a Confirm callback.
	agentMode := "yolo"
	if o.Mode == ModeConfirm {
		agentMode = "confirm"
	}

	a := agent.New(agent.Settings{
		SystemTemplate:       prompt.DefaultSystem,
		InstanceTemplate:     prompt.DefaultInstance,
		FormatErrorTemplate:  prompt.FormatErrorTemplate,
		StepLimit:            o.MaxSteps,
		MaxConsecutiveFmtErr: defaultMaxConsecutiveFmtErr,
		Mode:                 agentMode,
		// In the library, a rejected approval aborts the run instead of
		// feeding the rejection back to the model (the CLI's behavior).
		AbortOnConfirmReject: o.Mode == ModeConfirm,
		ActionProtocol:       "toolcall",
	}, ctxModel{ctx: ctx, Client: client}, env.NewLocal(t.Workdir, nil, defaultCommandTimeout))
	if o.OnEvent != nil {
		a.OnMessage = func(m msg.Message) {
			o.OnEvent(Event{Kind: m.Role(), Detail: detailOf(m)})
		}
	}
	// Wire the Confirm callback when Mode is ModeConfirm. The agent's Confirm
	// takes a list of commands; the library's Confirm takes one Action at a
	// time. The adapter calls the library's Confirm for each command and
	// rejects the batch if any action is rejected or returns an error.
	// rejectErr records why so Run can return a precise error naming the
	// rejected action (or wrapping the callback's error).
	var rejectErr error
	if o.Mode == ModeConfirm && o.Confirm != nil {
		a.Confirm = func(commands []string) (bool, string) {
			for _, cmd := range commands {
				action := Action{
					Kind:   "shell",
					Target: cmd,
					Detail: "",
				}
				ok, err := o.Confirm(ctx, action)
				if err != nil {
					rejectErr = fmt.Errorf("heron: approval of action %q failed: %w", action.Target, err)
					return false, rejectErr.Error()
				}
				if !ok {
					rejectErr = fmt.Errorf("heron: action rejected: %s %q", action.Kind, action.Target)
					return false, rejectErr.Error()
				}
			}
			return true, ""
		}
	}

	// The loop has no context parameter, so it runs in the background and
	// ctxModel stops it at the next model call once ctx is canceled.
	exited := make(chan map[string]any, 1)
	go func() { exited <- a.Task(t.Instruction, nil) }()

	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("heron: run aborted: %w", ctx.Err())
	case extra := <-exited:
		status, _ := extra["exit_status"].(string)
		submission, _ := extra["submission"].(string)
		if o.OnEvent != nil {
			o.OnEvent(Event{Kind: "done", Detail: fmt.Sprintf(
				"status=%s steps=%d cost=%.4f", status, a.NCalls, a.Cost)})
		}
		// A rejected approval is the cause of a failed run: return it verbatim
		// so the error names the action (or wraps the callback's error).
		if rejectErr != nil {
			return nil, rejectErr
		}
		if status != statusSubmitted {
			return nil, fmt.Errorf("heron: run ended with exit status %q after %d model call(s)", status, a.NCalls)
		}
		return &Result{Output: submission, Steps: a.NCalls}, nil
	}
}

// validate reports every problem with the arguments at once, so a caller
// fixes them in one pass instead of one error per run.
func validate(t Task, o Options) error {
	var problems []string
	if strings.TrimSpace(t.Instruction) == "" {
		problems = append(problems, "Task.Instruction is empty")
	}
	if o.Client == nil {
		var missing []string
		for _, f := range []struct{ name, value string }{
			{"Gateway", o.Gateway},
			{"Token", o.Token},
		} {
			if f.value == "" {
				missing = append(missing, "Options."+f.name)
			}
		}
		if len(missing) > 0 {
			problems = append(problems, fmt.Sprintf(
				"Options.Client is nil and %s not set, so there is no way to reach a model (inject Options.Client, or set Gateway and Token)",
				strings.Join(missing, ", ")))
		}
	}
	if o.MaxSteps <= 0 {
		problems = append(problems, fmt.Sprintf("Options.MaxSteps must be greater than 0, got %d", o.MaxSteps))
	}
	// ModeConfirm requires a Confirm callback; fail fast rather than silently
	// degrading to yolo, which would execute actions without approval.
	if o.Mode == ModeConfirm && o.Confirm == nil {
		problems = append(problems, "Options.Mode is ModeConfirm but Options.Confirm is nil (ModeConfirm requires a Confirm callback to approve actions before execution)")
	}
	// Unknown Mode values are rejected: a misspelled Mode (e.g. "confrim") or
	// a CLI-only value (e.g. "human") must not silently become yolo, which
	// would execute actions without approval.
	switch o.Mode {
	case "", ModeYolo, ModeConfirm:
		// ok
	default:
		problems = append(problems, fmt.Sprintf("Options.Mode must be \"\", %q or %q, got %q", ModeYolo, ModeConfirm, string(o.Mode)))
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("heron: invalid arguments: %s", strings.Join(problems, "; "))
}

// chatClient is the default transport: internal/model's chat client behind
// the public Client shape. The embedding lifts Name and Serialize, so the
// loop's templates and trajectory see what they see from the CLI.
type chatClient struct {
	*model.Chat
}

// Query forwards the conversation in the internal shape and publishes the reply.
func (c chatClient) Query(msgs []Message) (Message, error) {
	m, err := c.Chat.Query(toLoop(msgs))
	return Message(m), err
}

// ctxModel adapts a Client to the loop's Model contract. The three methods
// beyond Query only feed prompt templates and the trajectory.
type ctxModel struct {
	Client
	ctx context.Context
}

// Query refuses the call once ctx is canceled, which makes the loop exit at
// its next model call instead of running on unattended.
func (c ctxModel) Query(msgs []msg.Message) (msg.Message, error) {
	if err := c.ctx.Err(); err != nil {
		return nil, err
	}
	reply, err := c.Client.Query(toClient(msgs))
	if err != nil {
		return nil, err
	}
	return fromClientReply(reply)
}

// Name returns the wrapped client's model name when it has one, as
// internal/model's clients do.
func (c ctxModel) Name() string {
	if namer, ok := c.Client.(interface{ Name() string }); ok {
		return namer.Name()
	}
	return ""
}

// TemplateVars offers the same slots to the prompt templates that
// internal/model's clients do.
func (c ctxModel) TemplateVars() map[string]any {
	return map[string]any{
		"model_name": c.Name(),
		"model_cost": 0.0,
	}
}

// Serialize records the wrapped client's own description when it has one,
// so the default client's trajectory keeps its model settings.
func (c ctxModel) Serialize() map[string]any {
	if s, ok := c.Client.(interface{ Serialize() map[string]any }); ok {
		return s.Serialize()
	}
	return map[string]any{
		"info": map[string]any{
			"config":     map[string]any{"model_type": "heron.Client"},
			"model_type": "heron.Client",
		},
	}
}

// toClient hands the conversation to a Client without heron's bookkeeping.
// Message and msg.Message share the underlying map type, so the conversion
// itself is free; the copy is the strip.
func toClient(msgs []msg.Message) []Message {
	out := make([]Message, len(msgs))
	for i, m := range msgs {
		out[i] = Message(m.Wire())
	}
	return out
}

// toLoop converts back. A slice of one named map type is not a slice of the
// other, so the slice is rebuilt; the maps themselves are shared.
func toLoop(msgs []Message) []msg.Message {
	out := make([]msg.Message, len(msgs))
	for i, m := range msgs {
		out[i] = msg.Message(m)
	}
	return out
}

// fromClientReply turns a Client's reply into the loop's message. The loop's
// parser reads tool calls typed under "extra"; a Client sends them the way a
// provider does, top-level, so they are decoded once here. A reply that
// already carries the typed form is passed through untouched.
func fromClientReply(reply Message) (msg.Message, error) {
	m := msg.Message(reply)
	if m == nil {
		return nil, errors.New("heron: Client returned a nil message")
	}
	if _, typed := m.Extra()["tool_calls"].([]action.ToolCall); typed {
		return m, nil
	}
	raw := m["tool_calls"]
	if raw == nil {
		return m, nil
	}
	data, err := jsonx.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("heron: Client returned tool_calls that cannot be encoded: %w", err)
	}
	var calls []action.ToolCall
	if err := jsonx.Unmarshal(data, &calls); err != nil {
		return nil, fmt.Errorf("heron: Client returned tool_calls outside the OpenAI wire shape (id and function{name, arguments as JSON text}): %w", err)
	}
	if len(calls) == 0 {
		return m, nil
	}
	return m.WithExtra("tool_calls", calls), nil
}

// detailOf renders one message for Event.Detail, without the CLI's colors.
func detailOf(m msg.Message) string {
	switch m.Role() {
	case "assistant":
		lines := []string{}
		if text := m.ContentString(); text != "" {
			lines = append(lines, text)
		}
		actions, _ := m.Extra()["actions"].([]map[string]any)
		for _, act := range actions {
			cmd, _ := act["command"].(string)
			lines = append(lines, "$ "+cmd)
		}
		return strings.Join(lines, "\n")
	case "tool", "user":
		if raw, ok := m.Extra()["raw_output"].(string); ok {
			return raw
		}
		return m.ContentString()
	case "exit":
		status, _ := m.Extra()["exit_status"].(string)
		return status
	}
	return m.ContentString()
}
