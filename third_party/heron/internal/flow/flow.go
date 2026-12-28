package flow

import "errors"

import "github.com/eomecon/heron/internal/msg"

// InterruptAgentFlow is raised to stop the loop after appending messages.
// It maps 1:1 to the sentinel family in mini-swe-agent v2.
type InterruptAgentFlow struct {
	Messages []map[string]any
}

func (e *InterruptAgentFlow) Error() string {
	return "interrupt agent flow"
}

// Submitted means the model finished the task.
type Submitted struct {
	*InterruptAgentFlow
	Submission string
}

// Error gives the pointer type a direct error implementation, so a Submitted
// can be wrapped with fmt.Errorf("...: %w", err).
func (e *Submitted) Error() string {
	return "interrupt agent flow"
}

// LimitsExceeded means a step/cost budget ran out.
type LimitsExceeded struct {
	*InterruptAgentFlow
}

// Error gives the pointer type a direct error implementation.
func (e *LimitsExceeded) Error() string {
	return "interrupt agent flow"
}

// TimeExceeded means the wall clock ran out.
type TimeExceeded struct {
	*InterruptAgentFlow
}

// Error gives the pointer type a direct error implementation.
func (e *TimeExceeded) Error() string {
	return "interrupt agent flow"
}

// UserInterruption means a human took over.
type UserInterruption struct {
	*InterruptAgentFlow
}

// Error gives the pointer type a direct error implementation.
func (e *UserInterruption) Error() string {
	return "interrupt agent flow"
}

// ConfirmRejected means an action was refused by the approval callback.
// Unlike UserInterruption, it is terminal: the loop stops instead of handing
// the rejection back to the model.
type ConfirmRejected struct {
	*InterruptAgentFlow
}

// Error gives the pointer type a direct error implementation.
func (e *ConfirmRejected) Error() string {
	return "interrupt agent flow"
}

// FormatError means the model output was unusable.
type FormatError struct {
	*InterruptAgentFlow
}

// Error gives the pointer type a direct error implementation, so a
// FormatError can be wrapped with fmt.Errorf("...: %w", err).
func (e *FormatError) Error() string {
	return "interrupt agent flow"
}

func base(msgs ...map[string]any) *InterruptAgentFlow {
	return &InterruptAgentFlow{Messages: msgs}
}

// exitMessage builds the terminal message. run() reads exit_status and
// submission from extra, so they must live there.
func exitMessage(status string, content string, extra map[string]any) map[string]any {
	e := map[string]any{
		"exit_status": status,
		"submission":  "",
	}
	for k, v := range extra {
		e[k] = v
	}
	return map[string]any{
		"role":    "exit",
		"content": content,
		"extra":   e,
	}
}

// NewSubmitted builds the exit message carrying the final submission.
func NewSubmitted(submission string) error {
	return &Submitted{
		InterruptAgentFlow: base(exitMessage("Submitted", submission, map[string]any{"submission": submission})),
		Submission:         submission,
	}
}

// NewLimitsExceeded reports a step or cost limit hit.
func NewLimitsExceeded(detail string) error {
	return &LimitsExceeded{base(exitMessage("LimitsExceeded", detail, nil))}
}

// NewTimeExceeded reports a wall-clock limit hit.
func NewTimeExceeded(detail string) error {
	return &TimeExceeded{base(exitMessage("TimeExceeded", detail, nil))}
}

// NewUserInterruption reports that a human interrupted the run.
func NewUserInterruption(content string) error {
	return &UserInterruption{base(map[string]any{
		"role":    "user",
		"content": content,
		"extra":   map[string]any{"interrupt_type": "UserInterruption"},
	})}
}

// NewConfirmRejected reports that an action was refused by the approval
// callback. It is terminal: the exit message stops the loop, and its content
// carries the rejection reason (the rejected action or the callback's error).
func NewConfirmRejected(content string) error {
	return &ConfirmRejected{base(exitMessage("ConfirmRejected", content, map[string]any{"rejection": content}))}
}

// NewFormatError carries the corrective message sent back to the model.
func NewFormatError(content string) error {
	return &FormatError{base(map[string]any{
		"role":    "user",
		"content": content,
		"extra":   map[string]any{"interrupt_type": "FormatError"},
	})}
}

// NewFormatErrorWith builds a format error whose message is already rendered.
func NewFormatErrorWith(content string) error {
	return &FormatError{base(map[string]any{
		"role":    "user",
		"content": content,
		"extra":   map[string]any{"interrupt_type": "FormatError"},
	})}
}

// NewFormatErrorWithMsg takes a fully-built message, so transports with their
// own message shape (Responses API) can supply it unchanged.
func NewFormatErrorWithMsg(m msg.Message) error {
	return &FormatError{base(map[string]any(m))}
}

// MessagesOf returns the messages attached to an interrupt, or nil.
// It unwraps, so a wrapped interrupt still carries its messages.
func MessagesOf(err error) []map[string]any {
	var flow *InterruptAgentFlow
	if errors.As(err, &flow) {
		return flow.Messages
	}
	// The concrete interrupt types embed InterruptAgentFlow, so errors.As
	// against the embedded type does not match them. Check each one.
	var submitted *Submitted
	if errors.As(err, &submitted) {
		return submitted.Messages
	}
	var limits *LimitsExceeded
	if errors.As(err, &limits) {
		return limits.Messages
	}
	var timeout *TimeExceeded
	if errors.As(err, &timeout) {
		return timeout.Messages
	}
	var interruption *UserInterruption
	if errors.As(err, &interruption) {
		return interruption.Messages
	}
	var rejected *ConfirmRejected
	if errors.As(err, &rejected) {
		return rejected.Messages
	}
	var formatErr *FormatError
	if errors.As(err, &formatErr) {
		return formatErr.Messages
	}
	return nil
}

// IsFormatError reports whether err is a format error.
func IsFormatError(err error) bool {
	var formatErr *FormatError
	return errors.As(err, &formatErr)
}
