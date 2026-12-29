package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/eomecon/silphium/internal/store"
)

// taskStore is the slice of store.Store the runner writes through. Keeping it
// an interface lets the event mapping and the terminal state be tested without
// a database.
type taskStore interface {
	CreateTaskRun(ctx context.Context, sessionID, turnID, instruction, workdir string) (store.TaskRun, error)
	FinishTaskRun(ctx context.Context, id, status string, steps int, cost float64) (store.TaskRun, error)
	AppendRunEvent(ctx context.Context, runID, eventType string, payload json.RawMessage) (store.RunEvent, error)
}

// DatabaseRunner wraps a Runner and writes task_run + run_event to the store.
type DatabaseRunner struct {
	inner     Runner
	store     taskStore
	sessionID string
	turnID    string
	// onEvent is called for every event, in addition to writing run_event.
	onEvent func(Event)
	// OnTaskDone observes a finished run after its task_run row reaches a
	// terminal state. It runs in its own goroutine, so a slow observer (a model
	// call that distils a conclusion) cannot delay the tool result.
	OnTaskDone func(ctx context.Context, run store.TaskRun, result Result)
	// OnTaskTerminal observes a run that reached done or failed, right after
	// the task_run row is final, with the final run (including its memories).
	// Used to bind KB outcomes to the task result; it runs inline because it
	// only writes counters and audit events, and a cancellation must not drop
	// the attribution.
	OnTaskTerminal func(ctx context.Context, run store.TaskRun)
}

// SetContext updates the session and turn IDs for the next run.
func (d *DatabaseRunner) SetContext(sessionID, turnID string) {
	d.sessionID = sessionID
	d.turnID = turnID
}

// NewDatabaseRunner builds a DatabaseRunner.
func NewDatabaseRunner(inner Runner, s taskStore, sessionID, turnID string, onEvent func(Event)) *DatabaseRunner {
	return &DatabaseRunner{
		inner:     inner,
		store:     s,
		sessionID: sessionID,
		turnID:    turnID,
		onEvent:   onEvent,
	}
}

// Run implements Runner.
func (d *DatabaseRunner) Run(ctx context.Context, task Task, opts Options) (Result, error) {
	// Create task_run before starting.
	taskRun, err := d.store.CreateTaskRun(ctx, d.sessionID, d.turnID, task.Instruction, task.Workdir)
	if err != nil {
		return Result{}, fmt.Errorf("创建 task_run 失败: %w", err)
	}
	taskRunID := taskRun.ID

	// The record of a run has to outlive a cancellation: Ctrl-C is exactly
	// when someone asks what the run did. heron also keeps emitting events
	// for the step in flight after Run has returned.
	writeCtx := context.WithoutCancel(ctx)

	// Wrap OnEvent to write run_event.
	origOnEvent := opts.OnEvent
	opts.OnEvent = func(e Event) {
		// Write to run_event. Only the kinds that carry information become
		// rows; see runEventType.
		if eventType, payload, ok := runEventOf(e.Kind, e.Detail); ok {
			// A failed write is not a failed run: the commands already
			// happened, and the terminal state below is what the caller
			// relies on.
			_, _ = d.store.AppendRunEvent(writeCtx, taskRunID, eventType, payload)
		}

		// Call the original OnEvent.
		if origOnEvent != nil {
			origOnEvent(e)
		}
		if d.onEvent != nil {
			d.onEvent(e)
		}
	}

	// Run the inner runner.
	result, err := d.inner.Run(ctx, task, opts)

	// Update task_run with terminal state.
	status := "done"
	if err != nil {
		status = "failed"
	}
	steps := 0
	cost := 0.0
	if err == nil {
		steps = result.Steps
		cost = result.Cost
	}
	finished, finishErr := d.store.FinishTaskRun(writeCtx, taskRunID, status, steps, cost)
	if finishErr != nil || finished.ID == "" {
		finished = taskRun
	}
	finished.Status = status
	finished.Steps = steps
	finished.Cost = cost
	if finished.SessionID == "" {
		finished.SessionID = d.sessionID
	}
	if finished.TurnID == "" {
		finished.TurnID = d.turnID
	}
	if len(finished.Memories) == 0 && len(taskRun.Memories) > 0 {
		finished.Memories = taskRun.Memories
	}

	// Bind the task's terminal state to the memories that guided it before
	// any async consumer runs, and only for states where the task actually
	// ran: a done run is a success signal, a failed one a failure signal.
	if d.OnTaskTerminal != nil && (status == "done" || status == "failed") {
		d.OnTaskTerminal(writeCtx, finished)
	}

	// The conclusion sink is fed after the row is final, on its own goroutine:
	// distilling a memory costs a model call, and the tool result must not wait
	// for it. Only a successful run has a conclusion worth keeping; a failed or
	// refused one would teach the wrong lesson.
	if d.OnTaskDone != nil && status == "done" {
		go d.OnTaskDone(writeCtx, finished, result)
	}

	return result, err
}

// dispatchRejectedEvent is the payload of the run_event that records a
// dispatch the user refused. Kind names what was refused, reason is the
// user's own words (the same text the model gets), and Steps is the budget
// that was on the prompt when the dispatch was refused.
type dispatchRejectedEvent struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
	Steps  int    `json:"max_steps"`
}

// Reject records a dispatch the user refused. Nothing runs, so the task_run
// exists only as evidence: it is created and immediately finished aborted,
// with one error row saying the dispatch itself was refused.
func (d *DatabaseRunner) Reject(ctx context.Context, task Task, steps int, reason string) error {
	writeCtx := context.WithoutCancel(ctx)
	taskRun, err := d.store.CreateTaskRun(writeCtx, d.sessionID, d.turnID, task.Instruction, task.Workdir)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(dispatchRejectedEvent{Kind: "dispatch", Reason: reason, Steps: steps})
	if err != nil {
		payload = json.RawMessage(`{"kind":"dispatch"}`)
	}
	// Same rule as the run path: a failed event write does not block the
	// terminal state, which is what a reader relies on.
	_, _ = d.store.AppendRunEvent(writeCtx, taskRun.ID, "error", payload)
	_, _ = d.store.FinishTaskRun(writeCtx, taskRun.ID, "aborted", 0, 0)
	if d.onEvent != nil {
		d.onEvent(Event{Kind: "reject", Detail: reason})
	}
	return nil
}
