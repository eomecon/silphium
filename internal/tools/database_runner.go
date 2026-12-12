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
		if IsConfirmRejected(err) {
			status = "aborted"
		}
	}
	steps := 0
	cost := 0.0
	if err == nil {
		steps = result.Steps
		cost = result.Cost
	}
	_, _ = d.store.FinishTaskRun(writeCtx, taskRunID, status, steps, cost)

	return result, err
}
