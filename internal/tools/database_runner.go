package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/eomecon/silphium/internal/store"
)

// DatabaseRunner wraps a Runner and writes task_run + run_event to the store.
type DatabaseRunner struct {
	inner     Runner
	store     *store.Store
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
func NewDatabaseRunner(inner Runner, s *store.Store, sessionID, turnID string, onEvent func(Event)) *DatabaseRunner {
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

	// Wrap OnEvent to write run_event.
	origOnEvent := opts.OnEvent
	seq := 0
	opts.OnEvent = func(e Event) {
		// Write to run_event.
		payload, _ := json.Marshal(map[string]any{
			"kind":   e.Kind,
			"detail": e.Detail,
		})
		seq++
		_, _ = d.store.AppendRunEvent(ctx, taskRunID, "tool.call", payload) // Use tool.call for all events for now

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
	_, _ = d.store.FinishTaskRun(ctx, taskRunID, status, steps, cost)

	return result, err
}
