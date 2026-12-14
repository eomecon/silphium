package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

// TaskRun is one exec_task invocation. It is created before the runner starts
// and updated to a terminal state when the runner returns.
type TaskRun struct {
	ID          string
	SessionID   string
	TurnID      string
	Instruction string
	Workdir     string
	Status      string // running | done | failed | aborted
	Steps       int
	Cost        float64
	Env         string
	// Memories are the memory rows that were in the prompt of the turn this run
	// was dispatched from. It is copied from the turn at creation, so a run can
	// answer "what did the model know when it decided to run this".
	Memories   []string
	StartedAt  time.Time
	FinishedAt *time.Time
}

// RunEvent is one observation of a run. The run field points at a task_run id
// (for exec_task) or a conversation run id (for the chat loop).
type RunEvent struct {
	ID        string
	Run       string
	Seq       int
	Type      string
	Payload   json.RawMessage
	CreatedAt time.Time
}

// CreateTaskRun inserts a new task_run row with status=running and returns it.
//
// memories are copied in one statement from the turn that dispatched the run
// (the runner's SetContext turn), never passed by the caller: the run inherits
// the prompt of the turn that decided to start it, and a second copy in Go would
// just be a place for the two to drift apart.
func (s *Store) CreateTaskRun(ctx context.Context, sessionID, turnID, instruction, workdir string) (TaskRun, error) {
	rows, err := list[taskRunRow](ctx, s.db, `
		CREATE task_run SET
			session = type::record($sid),
			turn = type::record($tid),
			instruction = $instruction,
			workdir = $workdir,
			status = 'running',
			steps = 0,
			cost = 0.0,
			memories = (SELECT VALUE memories FROM turn WHERE id = type::record($tid))[0] ?? [],
			started_at = time::now();`,
		map[string]any{
			"sid":         sessionID,
			"tid":         turnID,
			"instruction": instruction,
			"workdir":     workdir,
		})
	if err != nil {
		return TaskRun{}, fmt.Errorf("创建 task_run 失败: %w", err)
	}
	if len(rows) == 0 {
		return TaskRun{}, fmt.Errorf("创建 task_run 没有返回记录")
	}
	return rows[0].taskRun(), nil
}

// FinishTaskRun sets the terminal state of a task_run.
func (s *Store) FinishTaskRun(ctx context.Context, id string, status string, steps int, cost float64) (TaskRun, error) {
	rows, err := list[taskRunRow](ctx, s.db, `
		UPDATE type::record($id) SET
			status = $status,
			steps = $steps,
			cost = $cost,
			finished_at = time::now();`,
		map[string]any{
			"id":     id,
			"status": status,
			"steps":  steps,
			"cost":   cost,
		})
	if err != nil {
		return TaskRun{}, fmt.Errorf("更新 task_run 失败: %w", err)
	}
	if len(rows) == 0 {
		return TaskRun{}, fmt.Errorf("更新 task_run 没有返回记录")
	}
	return rows[0].taskRun(), nil
}

// AppendRunEvent adds one event to a run. seq is read-then-write, so two
// writers can race; the unique index on (run, seq) rejects the loser.
func (s *Store) AppendRunEvent(ctx context.Context, runID, eventType string, payload json.RawMessage) (RunEvent, error) {
	return appendEventWithRetry(func() (RunEvent, error) {
		return s.appendRunEvent(ctx, runID, eventType, payload)
	})
}

func (s *Store) appendRunEvent(ctx context.Context, runID, eventType string, payload json.RawMessage) (RunEvent, error) {
	// The driver sends []byte as a binary value, which the `object` field
	// rejects, so the payload travels as a decoded value instead.
	payloadValue, err := eventPayloadValue(payload)
	if err != nil {
		return RunEvent{}, err
	}
	rows, err := list[runEventRow](ctx, s.db, `
		CREATE run_event SET
			run = $run,
			seq = ((SELECT VALUE seq FROM run_event WHERE run = $run ORDER BY seq DESC LIMIT 1)[0] ?? 0) + 1,
			type = $type,
			payload = $payload,
			created_at = time::now();`,
		map[string]any{
			"run":     runID,
			"type":    eventType,
			"payload": payloadValue,
		})
	if err != nil {
		if isRunEventSeqConflict(err) {
			return RunEvent{}, fmt.Errorf("%w: %v", ErrSeqConflict, err)
		}
		return RunEvent{}, fmt.Errorf("追加 run_event 失败: %w", err)
	}
	if len(rows) == 0 {
		return RunEvent{}, fmt.Errorf("追加 run_event 没有返回记录")
	}
	return rows[0].runEvent(), nil
}

// eventPayloadValue turns a JSON payload into the value the driver can send.
// Empty means no payload, which the schema accepts as none.
func eventPayloadValue(payload json.RawMessage) (any, error) {
	if len(payload) == 0 {
		return nil, nil
	}
	var value any
	if err := json.Unmarshal(payload, &value); err != nil {
		return nil, fmt.Errorf("payload 不是合法 JSON: %w", err)
	}
	return value, nil
}

// appendEventWithRetry tolerates one lost race on (run, seq).
func appendEventWithRetry(create func() (RunEvent, error)) (RunEvent, error) {
	const attempts = 2
	var conflict error
	for attempt := 0; attempt < attempts; attempt++ {
		ev, err := create()
		if err == nil {
			return ev, nil
		}
		if !isSeqConflictErr(err) {
			return RunEvent{}, err
		}
		conflict = err
	}
	return RunEvent{}, fmt.Errorf("追加 run_event 失败，%d 次仍冲突: %w", attempts, conflict)
}

// isRunEventSeqConflict reports whether err is the unique index rejecting a
// duplicate (run, seq).
func isRunEventSeqConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "run_event_run_seq") && strings.Contains(msg, seqConflictMarker)
}

// isSeqConflictErr reports whether err wraps ErrSeqConflict.
func isSeqConflictErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), ErrSeqConflict.Error())
}

// RunEvents returns every event of a run in seq order.
func (s *Store) RunEvents(ctx context.Context, runID string) ([]RunEvent, error) {
	rows, err := list[runEventRow](ctx, s.db, `
		SELECT id, run, seq, type, payload, created_at
		FROM run_event WHERE run = $run ORDER BY seq ASC;`,
		map[string]any{"run": runID})
	if err != nil {
		return nil, err
	}
	events := make([]RunEvent, 0, len(rows))
	for _, row := range rows {
		events = append(events, row.runEvent())
	}
	return events, nil
}

// row types

type taskRunRow struct {
	ID          *models.RecordID   `json:"id,omitempty"`
	Session     *models.RecordID   `json:"session"`
	Turn        *models.RecordID   `json:"turn"`
	Instruction string             `json:"instruction"`
	Workdir     string             `json:"workdir"`
	Status      string             `json:"status"`
	Steps       int                `json:"steps"`
	Cost        float64            `json:"cost"`
	Env         string             `json:"env"`
	Memories    []*models.RecordID `json:"memories"`
	StartedAt   time.Time          `json:"started_at"`
	FinishedAt  *time.Time         `json:"finished_at"`
}

func (r taskRunRow) taskRun() TaskRun {
	memories := make([]string, 0, len(r.Memories))
	for _, id := range r.Memories {
		memories = append(memories, recordID(id))
	}
	return TaskRun{
		ID:          recordID(r.ID),
		SessionID:   recordID(r.Session),
		TurnID:      recordID(r.Turn),
		Instruction: r.Instruction,
		Workdir:     r.Workdir,
		Status:      r.Status,
		Steps:       r.Steps,
		Cost:        r.Cost,
		Env:         r.Env,
		Memories:    memories,
		StartedAt:   r.StartedAt,
		FinishedAt:  r.FinishedAt,
	}
}

type runEventRow struct {
	ID        *models.RecordID `json:"id,omitempty"`
	Run       string           `json:"run"`
	Seq       int              `json:"seq"`
	Type      string           `json:"type"`
	Payload   map[string]any   `json:"payload"`
	CreatedAt time.Time        `json:"created_at"`
}

func (r runEventRow) runEvent() RunEvent {
	// The payload is decoded as a map on the way in: the driver cannot
	// deliver an object straight into json.RawMessage.
	payload, _ := json.Marshal(r.Payload)
	return RunEvent{
		ID:        recordID(r.ID),
		Run:       r.Run,
		Seq:       r.Seq,
		Type:      r.Type,
		Payload:   payload,
		CreatedAt: r.CreatedAt,
	}
}
