package kb

import (
	"context"
	"reflect"
	"testing"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/store"
)

func TestAttributeTaskRunDoneBindsSuccess(t *testing.T) {
	sink := &alignEventSink{}
	mem := &alignAttributor{items: map[string]string{"memory:a": "a", "memory:b": "b"}}
	actor := driver.Actor{SessionID: "s1", TurnID: "t1"}
	run := store.TaskRun{
		ID: "task_run:1", SessionID: "s1", TurnID: "t1", Status: "done",
		Memories: []string{"memory:a", "memory:b", "memory:a"},
	}
	got := AttributeTaskRun(context.Background(), sink, mem, actor, run)
	if !reflect.DeepEqual(got, []string{"memory:a", "memory:b"}) {
		t.Fatalf("attributed = %v", got)
	}
	for _, id := range []string{"memory:a", "memory:b"} {
		if outcomes := mem.outcomes[id]; len(outcomes) != 1 || !outcomes[0] {
			t.Fatalf("outcomes[%s] = %v, want one ok", id, outcomes)
		}
	}
	if len(sink.events) != 2 {
		t.Fatalf("events = %+v, want one per memory", sink.events)
	}
	ev := sink.events[0]
	if ev.Kind != "outcome" || ev.Tool != "auto_task_outcome" || ev.Outcome != "ok" {
		t.Fatalf("event = %+v", ev)
	}
	if ev.TargetIDs[0] != "memory:a" || ev.SessionID != "s1" || ev.TurnID != "t1" || ev.Origin != "chat" {
		t.Fatalf("event attribution = %+v", ev)
	}
	if ev.Payload["source"] != "task_run" || ev.Payload["task_run_id"] != "task_run:1" ||
		ev.Payload["status"] != "done" || ev.Payload["who"] != "auto" || ev.Payload["why"] == nil {
		t.Fatalf("payload = %+v", ev.Payload)
	}
	if ev.Payload["counter"] != "ok_count" {
		t.Fatalf("counter = %v", ev.Payload["counter"])
	}
	undo, ok := ev.Payload["undo"].(map[string]any)
	if !ok || undo["counter"] != "ok_count" || undo["delta"] != -1 {
		t.Fatalf("undo = %+v", ev.Payload["undo"])
	}
}

func TestAttributeTaskRunFailedBindsFailure(t *testing.T) {
	sink := &alignEventSink{}
	mem := &alignAttributor{items: map[string]string{"memory:a": "a"}}
	run := store.TaskRun{ID: "task_run:2", SessionID: "s1", TurnID: "t1", Status: "failed", Memories: []string{"memory:a"}}
	got := AttributeTaskRun(context.Background(), sink, mem, driver.Actor{}, run)
	if !reflect.DeepEqual(got, []string{"memory:a"}) {
		t.Fatalf("attributed = %v", got)
	}
	if outcomes := mem.outcomes["memory:a"]; len(outcomes) != 1 || outcomes[0] {
		t.Fatalf("outcomes = %v, want one fail", mem.outcomes)
	}
	if len(sink.events) != 1 {
		t.Fatalf("events = %+v", sink.events)
	}
	ev := sink.events[0]
	if ev.Outcome != "fail" || ev.Payload["outcome"] != "fail" || ev.Payload["status"] != "failed" {
		t.Fatalf("event = %+v", ev)
	}
	if ev.Payload["counter"] != "fail_count" {
		t.Fatalf("counter = %v", ev.Payload["counter"])
	}
	if ev.SessionID != "s1" || ev.TurnID != "t1" {
		t.Fatalf("actor not filled from run: %+v", ev)
	}
}

func TestAttributeTaskRunIgnoresNonTerminalOrAborted(t *testing.T) {
	for _, status := range []string{"running", "aborted", ""} {
		sink := &alignEventSink{}
		mem := &alignAttributor{items: map[string]string{"memory:a": "a"}}
		run := store.TaskRun{ID: "task_run:3", SessionID: "s1", TurnID: "t1", Status: status, Memories: []string{"memory:a"}}
		if got := AttributeTaskRun(context.Background(), sink, mem, driver.Actor{}, run); len(got) != 0 {
			t.Fatalf("status %q attributed %v", status, got)
		}
		if len(mem.outcomes) != 0 || len(sink.events) != 0 {
			t.Fatalf("status %q wrote outcomes=%v events=%+v", status, mem.outcomes, sink.events)
		}
	}
	if got := AttributeTaskRun(context.Background(), nil, nil, driver.Actor{}, store.TaskRun{Status: "done", Memories: []string{"memory:a"}}); len(got) != 0 {
		t.Fatalf("nil memory attributed %v", got)
	}
}

func TestAttributeTaskRunIsIdempotentPerRun(t *testing.T) {
	sink := &alignEventSink{}
	mem := &alignAttributor{items: map[string]string{"memory:a": "a"}}
	run := store.TaskRun{ID: "task_run:4", SessionID: "s1", TurnID: "t1", Status: "done", Memories: []string{"memory:a"}}
	if got := AttributeTaskRun(context.Background(), sink, mem, driver.Actor{}, run); len(got) != 1 {
		t.Fatalf("first call attributed %v", got)
	}
	if got := AttributeTaskRun(context.Background(), sink, mem, driver.Actor{}, run); len(got) != 0 {
		t.Fatalf("second call attributed %v", got)
	}
	if outcomes := mem.outcomes["memory:a"]; len(outcomes) != 1 {
		t.Fatalf("outcomes = %v, want one write", outcomes)
	}
	if len(sink.events) != 1 {
		t.Fatalf("events = %+v, want one write", sink.events)
	}
}

func TestAttributeTaskRunIncludesTurnRecallEvents(t *testing.T) {
	sink := &alignEventSink{}
	mem := &alignAttributor{items: map[string]string{"memory:a": "a", "memory:c": "c"}}
	sink.events = append(sink.events,
		store.KBEvent{Kind: "inject", TurnID: "t1", TargetIDs: []string{"memory:a"}, HitIDs: []string{"memory:a"}},
		store.KBEvent{Kind: "search", TurnID: "t1", HitIDs: []string{"memory:c"}},
	)
	run := store.TaskRun{ID: "task_run:5", SessionID: "s1", TurnID: "t1", Status: "done", Memories: []string{"memory:a"}}
	got := AttributeTaskRun(context.Background(), sink, mem, driver.Actor{}, run)
	if !reflect.DeepEqual(got, []string{"memory:a", "memory:c"}) {
		t.Fatalf("attributed = %v", got)
	}
}

func TestAttributeTaskRunSkipsMissingRow(t *testing.T) {
	sink := &alignEventSink{}
	mem := &alignAttributor{items: map[string]string{"memory:a": "a"}}
	run := store.TaskRun{ID: "task_run:6", SessionID: "s1", TurnID: "t1", Status: "done", Memories: []string{"memory:a", "memory:gone"}}
	got := AttributeTaskRun(context.Background(), sink, mem, driver.Actor{}, run)
	if !reflect.DeepEqual(got, []string{"memory:a"}) {
		t.Fatalf("attributed = %v", got)
	}
	if _, ok := mem.outcomes["memory:gone"]; ok {
		t.Fatalf("missing row moved outcome: %v", mem.outcomes)
	}
}
