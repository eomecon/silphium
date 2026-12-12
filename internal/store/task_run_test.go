package store

import (
	"context"
	"encoding/json"
	"os"
	"testing"
)

// TestTaskRunRoundTrip is the integration test for the M3 tables. It writes
// every run_event.type the schema allows, which is what caught the stale
// ASSERT: 0003 could not widen it on an existing database, so tool events
// were rejected and, because the runner ignores the write error, silently
// dropped.
//
// It runs against a real server when SILPHIUM_TEST_ENDPOINT is set:
//
//	SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:8000 go test -run TestTaskRunRoundTrip ./internal/store
func TestTaskRunRoundTrip(t *testing.T) {
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过集成测试")
	}

	ctx := context.Background()
	s, err := Open(ctx, Config{
		Endpoint:  endpoint,
		Username:  envOrTest("SILPHIUM_TEST_USER", "root"),
		Password:  envOrTest("SILPHIUM_TEST_PASS", "root"),
		Namespace: "silphium_test",
		Database:  "main",
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close(ctx) }()

	if _, err := s.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}

	session, err := s.CreateSession(ctx, "task_run 测试会话")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	turn, err := s.AppendTurn(ctx, session.ID, "user", "给 README 加一行", false)
	if err != nil {
		t.Fatalf("AppendTurn: %v", err)
	}

	run, err := s.CreateTaskRun(ctx, session.ID, turn.ID, "add a line", "/tmp/repo")
	if err != nil {
		t.Fatalf("CreateTaskRun: %v", err)
	}
	if run.Status != "running" || run.FinishedAt != nil {
		t.Fatalf("new task_run = %+v, want running without finished_at", run)
	}

	types := []string{"run.start", "text.delta", "tool.call", "tool.result", "memory.proposed", "run.end", "error"}
	for i, eventType := range types {
		payload, _ := json.Marshal(map[string]any{"kind": eventType, "i": i})
		ev, err := s.AppendRunEvent(ctx, run.ID, eventType, payload)
		if err != nil {
			t.Fatalf("AppendRunEvent(%s): %v", eventType, err)
		}
		if ev.Seq != i+1 {
			t.Fatalf("seq = %d, want %d", ev.Seq, i+1)
		}
	}

	events, err := s.RunEvents(ctx, run.ID)
	if err != nil {
		t.Fatalf("RunEvents: %v", err)
	}
	if len(events) != len(types) {
		t.Fatalf("got %d events, want %d", len(events), len(types))
	}
	for i, ev := range events {
		if ev.Seq != i+1 || ev.Type != types[i] {
			t.Fatalf("event %d = seq %d type %q, want seq %d type %q", i, ev.Seq, ev.Type, i+1, types[i])
		}
	}

	finished, err := s.FinishTaskRun(ctx, run.ID, "done", 3, 0)
	if err != nil {
		t.Fatalf("FinishTaskRun: %v", err)
	}
	if finished.Status != "done" || finished.Steps != 3 || finished.FinishedAt == nil {
		t.Fatalf("finished task_run = %+v", finished)
	}

	// Applying the schema again must leave the rows as they are: 0004
	// rewrites run_event.type with OVERWRITE on every run.
	if _, err := s.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema again: %v", err)
	}
	if events, err = s.RunEvents(ctx, run.ID); err != nil || len(events) != len(types) {
		t.Fatalf("events after re-applying the schema = %d, %v; want %d", len(events), err, len(types))
	}
}
