package kb

import (
	"context"
	"fmt"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/store"
)

// AttributeTaskRun binds a finished exec_task run to the memories that were
// injected or recalled during its turn. A done run counts as a positive
// outcome (ok), a failed run as a negative one (fail); any other state is
// ignored because nothing was learned from a dispatch that never ran.
//
// The memory ids come from the run's own memories copy (the prompt of the turn
// that dispatched it) plus any injection/recall event left in kb_event for the
// same turn, so a row recalled while the task was running is attributed too.
// Every write goes through RecordOutcome and appends an outcome event carrying
// who=auto, the run id, and the counter it moved, which keeps it auditable and
// reversible by the same counter math as kb_record. Calling it twice for the
// same (task_run, memory) writes nothing the second time.
func AttributeTaskRun(ctx context.Context, sink EventSink, mem MemoryAttributor, actor driver.Actor, run store.TaskRun) []string {
	if mem == nil {
		return nil
	}
	ok := false
	switch run.Status {
	case "done":
		ok = true
	case "failed":
		ok = false
	default:
		return nil
	}
	if actor.SessionID == "" {
		actor.SessionID = run.SessionID
	}
	if actor.TurnID == "" {
		actor.TurnID = run.TurnID
	}

	ids := uniqueIDs(run.Memories)
	lister, canList := sink.(eventLister)
	if canList && run.TurnID != "" {
		for _, kind := range []string{"inject", "search", "get"} {
			evs, err := lister.ListKBEvents(ctx, store.KBEventFilter{Kind: kind, TurnID: run.TurnID, Limit: alignMaxEvents})
			if err != nil {
				continue
			}
			for _, ev := range evs {
				ids = append(ids, ev.TargetIDs...)
				ids = append(ids, ev.HitIDs...)
			}
		}
		ids = uniqueIDs(ids)
	}
	if len(ids) == 0 {
		return nil
	}

	attributed := attributedByRun(ctx, lister, canList, run)
	outcome := "fail"
	counter := "fail_count"
	if ok {
		outcome = "ok"
		counter = "ok_count"
	}
	reader, canRead := mem.(memoryReader)
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if attributed[id] {
			continue
		}
		if canRead {
			if _, err := reader.Get(ctx, id); err != nil {
				continue
			}
		}
		if err := mem.RecordOutcome(ctx, id, ok); err != nil {
			continue
		}
		out = append(out, id)
		if sink == nil {
			continue
		}
		ev := eventFor(actor, "outcome", "auto_task_outcome")
		ev.TargetIDs = []string{id}
		ev.Outcome = outcome
		ev.Payload = map[string]any{
			"source":      "task_run",
			"task_run_id": run.ID,
			"status":      run.Status,
			"outcome":     outcome,
			"who":         "auto",
			"why":         "task_run reached terminal state " + run.Status,
			"counter":     counter,
			"undo":        map[string]any{"counter": counter, "delta": -1},
		}
		_, _ = sink.InsertKBEvent(ctx, ev)
	}
	return out
}

// attributedByRun returns the memory ids an earlier call already bound for the
// same task_run, so a retried hook does not move counters twice.
func attributedByRun(ctx context.Context, lister eventLister, canList bool, run store.TaskRun) map[string]bool {
	out := map[string]bool{}
	if !canList || run.TurnID == "" || run.ID == "" {
		return out
	}
	evs, err := lister.ListKBEvents(ctx, store.KBEventFilter{
		Kind: "outcome", Tool: "auto_task_outcome", TurnID: run.TurnID, Limit: 500,
	})
	if err != nil {
		return out
	}
	for _, ev := range evs {
		if fmt.Sprint(ev.Payload["task_run_id"]) != run.ID {
			continue
		}
		for _, id := range ev.TargetIDs {
			out[id] = true
		}
	}
	return out
}
