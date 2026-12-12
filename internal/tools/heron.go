package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/eomecon/heron"
)

// HeronRunner wraps heron.Run behind the Runner interface.
type HeronRunner struct {
	// Gateway is the base URL of the gateway's OpenAI-compatible API.
	Gateway string
	// Token is the bearer credential.
	Token string
	// Model is the model name. Empty means "auto".
	Model string
}

// Run implements Runner.
func (h *HeronRunner) Run(ctx context.Context, task Task, opts Options) (Result, error) {
	heronOpts := heron.Options{
		Gateway:   h.Gateway,
		Token:     h.Token,
		Model:     h.Model,
		MaxSteps:  opts.MaxSteps,
		OnEvent:   nil,
		Mode:      heron.Mode(opts.Mode),
		Confirm:   nil,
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

	res, err := heron.Run(ctx, heron.Task{
		Instruction: task.Instruction,
		Workdir:     task.Workdir,
	}, heronOpts)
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
		Output: res.Output,
		Steps:  res.Steps,
		Cost:   0, // heron does not report cost in Result
	}, nil
}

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
	if idx := strings.Index(msg, "shell \""); idx >= 0 {
		rest := msg[idx+7:]
		if end := strings.LastIndex(rest, "\""); end >= 0 {
			return rest[:end]
		}
	}
	return ""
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
