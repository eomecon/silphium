package tools

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/eomecon/heron"
)

// localNoAuthToken stands in for the gateway token when none is configured.
//
// heron validates that Options.Token is non-empty whenever Options.Client is
// nil, even when the gateway ignores Authorization, so without it no run can
// reach a model. The local gateway does not authenticate, so a named
// placeholder is sent as the bearer credential. A real credential always
// wins: set SILPHIUM_API_KEY when the gateway does authenticate, because the
// placeholder is rejected there.
//
// Implementing heron.Client instead would avoid the placeholder, but that
// means re-declaring heron's bash tool schema here, where it can drift from
// heron's own parsing protocol.
const localNoAuthToken = "silphium-local"

// HeronRunner wraps heron.Run behind the Runner interface.
type HeronRunner struct {
	// Gateway is the base URL of the gateway's OpenAI-compatible API.
	Gateway string
	// Token is the bearer credential. Empty means the gateway does not
	// authenticate and the placeholder is sent.
	Token string
	// Model is the model name. Empty means "auto".
	Model string
}

// heronOptions builds the Options for one heron.Run. It is separate from Run
// so the arguments heron validates can be tested without a model.
func (h *HeronRunner) heronOptions(ctx context.Context, opts Options) heron.Options {
	token := h.Token
	if token == "" {
		token = localNoAuthToken
	}
	heronOpts := heron.Options{
		Gateway:  h.Gateway,
		Token:    token,
		Model:    h.Model,
		MaxSteps: opts.MaxSteps,
		OnEvent:  nil,
		Mode:     heron.Mode(opts.Mode),
		Confirm:  nil,
	}
	if opts.OnEvent != nil {
		heronOpts.OnEvent = func(e heron.Event) {
			opts.OnEvent(Event{Kind: e.Kind, Detail: e.Detail})
		}
	}
	if opts.Confirm != nil {
		heronOpts.Confirm = func(ctx context.Context, a heron.Action) (bool, error) {
			return opts.Confirm(ctx, Action{Kind: a.Kind, Target: a.Target})
		}
	}
	return heronOpts
}

// Run implements Runner.
func (h *HeronRunner) Run(ctx context.Context, task Task, opts Options) (Result, error) {
	// Watch the events on their way to the caller, to learn how the run
	// ended and what its last command printed.
	track := &runTracker{next: opts.OnEvent}
	opts.OnEvent = track.observe

	res, err := heron.Run(ctx, heron.Task{
		Instruction: task.Instruction,
		Workdir:     task.Workdir,
	}, h.heronOptions(ctx, opts))
	if err != nil {
		// heron returns an error wrapping "action rejected" when Confirm returns
		// false. We translate it to ConfirmRejected so the tool layer can turn
		// it into a tool result instead of failing the whole conversation.
		if isHeronReject(err) {
			return Result{}, &ConfirmRejected{
				Action: Action{Kind: "shell", Target: extractRejectedAction(err)},
				Reason: extractRejectReason(err),
			}
		}
		return Result{}, err
	}
	return Result{
		Output:     res.Output,
		Steps:      res.Steps,
		Cost:       0, // heron does not report cost in Result
		Status:     track.status,
		Message:    track.message,
		LastOutput: track.lastOutput,
	}, nil
}

// runTracker remembers the exit status, the last report and the last command
// output of a run while forwarding every event.
type runTracker struct {
	next       func(Event)
	status     string
	message    string
	lastOutput string
}

func (t *runTracker) observe(e Event) {
	switch e.Kind {
	case kindAssistant:
		t.message, _ = splitAssistantDetail(e.Detail)
	case kindTool:
		t.lastOutput = e.Detail
	case kindExit:
		t.status = e.Detail
		// The last command of a submitted run only echoed heron's marker;
		// what follows it is the submission, already in Result.Output.
		t.lastOutput = strings.TrimPrefix(strings.TrimLeft(t.lastOutput, "\n"), submitMarker+"\n")
	}
	if t.next != nil {
		t.next(e)
	}
}

// submitMarker is the command output that ends a heron run (env.CheckFinished
// in heron). Heron's Event does not expose it, so it is spelled out here.
const submitMarker = "COMPLETE_TASK_AND_SUBMIT_FINAL_OUTPUT"

// isHeronReject reports whether err is a confirm rejection from heron.
func isHeronReject(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "action rejected") || strings.Contains(msg, "ConfirmRejected")
}

// extractRejectedAction pulls the command text from a heron rejection error.
func extractRejectedAction(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	// heron formats it as: "heron: action rejected: shell \"<command>\""
	idx := strings.Index(msg, `shell "`)
	if idx < 0 {
		return ""
	}
	// The command is formatted with %q, so quotes and newlines inside it are
	// escaped. Unquote restores the text the user actually refused; when the
	// message does not end with the closing quote, keep the escaped form.
	quoted := msg[idx+len("shell "):]
	if cmd, err := strconv.Unquote(quoted); err == nil {
		return cmd
	}
	return strings.TrimSuffix(strings.TrimPrefix(quoted, `"`), `"`)
}

// extractRejectReason pulls the reason from a heron rejection error.
func extractRejectReason(err error) string {
	if err == nil {
		return ""
	}
	// If the error wraps another, use that.
	var wrapped error
	if errors.Unwrap(err) != nil {
		wrapped = errors.Unwrap(err)
	}
	if wrapped != nil {
		return wrapped.Error()
	}
	return err.Error()
}

// NewHeronRunner builds a HeronRunner from the gateway config.
func NewHeronRunner(gateway, token, model string) *HeronRunner {
	return &HeronRunner{
		Gateway: gateway,
		Token:   token,
		Model:   model,
	}
}

// HeronError wraps a heron error for reporting.
func HeronError(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf("执行失败: %v", err)
}
