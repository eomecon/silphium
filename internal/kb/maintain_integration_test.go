package kb

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/memory"
	"github.com/eomecon/silphium/internal/store"
)

var maintSeq atomic.Int64

type maintRowState struct {
	Status     string  `json:"status"`
	Importance float64 `json:"importance"`
	Rev        int     `json:"rev"`
	Expired    bool    `json:"expired"`
	Decayed    bool    `json:"decayed"`
	Pinned     bool    `json:"pinned"`
}

func readMaintRow(t *testing.T, st *store.Store, id string) maintRowState {
	t.Helper()
	rows, err := store.QueryMany[maintRowState](context.Background(), st,
		`SELECT status, importance, rev, pinned, expired_at != NONE AS expired,
		        last_decay_at != NONE AS decayed FROM type::record($id);`,
		map[string]any{"id": id})
	if err != nil || len(rows) != 1 {
		t.Fatalf("read %s: rows=%+v err=%v", id, rows, err)
	}
	return rows[0]
}

// insertMaintRow creates one memory row with a fixed status/importance/created_at
// so the maintenance predicates see the exact age and counters under test.
func insertMaintRow(t *testing.T, st *store.Store, status string, importance float64, createdAt time.Time, extra map[string]any) string {
	t.Helper()
	ctx := context.Background()
	n := maintSeq.Add(1)
	content := fmt.Sprintf("维护集成测试行 %s %d %d", status, time.Now().UnixNano(), n)
	dedupe := memory.Dedupe("person", "fact", content)
	sets := `scope = 'person', type = 'fact', status = $status, content = $content,
		dedupe = $dedupe, importance = $importance, created_at = $createdAt`
	vars := map[string]any{
		"status": status, "content": content, "dedupe": dedupe,
		"importance": importance, "createdAt": createdAt,
	}
	for k, v := range extra {
		sets += ", " + k + " = $" + k
		vars[k] = v
	}
	if _, err := store.QueryMany[map[string]any](ctx, st, `CREATE memory SET `+sets+`;`, vars); err != nil {
		t.Fatalf("create memory: %v", err)
	}
	rows, err := store.QueryMany[struct {
		ID string `json:"id"`
	}](ctx, st, `SELECT type::string(id) AS id FROM memory WHERE dedupe = $dedupe;`, map[string]any{"dedupe": dedupe})
	if err != nil || len(rows) != 1 {
		t.Fatalf("lookup created memory: rows=%+v err=%v", rows, err)
	}
	id := rows[0].ID
	t.Cleanup(func() {
		if _, err := store.QueryMany[map[string]any](context.Background(), st,
			`DELETE type::record($id);`, map[string]any{"id": id}); err != nil {
			t.Logf("清理记忆 %s 失败: %v", id, err)
		}
	})
	return id
}

func maintTestActor(t *testing.T, st *store.Store) driver.Actor {
	t.Helper()
	sid := fmt.Sprintf("maint-test-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = store.QueryMany[map[string]any](context.Background(), st,
			`DELETE kb_event WHERE session_id = $sid;`, map[string]any{"sid": sid})
	})
	return driver.Actor{SessionID: sid}
}

func countMaintainEvents(t *testing.T, st *store.Store) int {
	t.Helper()
	events, err := st.ListKBEvents(context.Background(), store.KBEventFilter{Kind: "maintain", Limit: 500})
	if err != nil {
		t.Fatalf("ListKBEvents: %v", err)
	}
	return len(events)
}

func TestMaintainDryRunDoesNotModifyData(t *testing.T) {
	st := openTestStore(t)
	svc := New(st)
	ctx := context.Background()
	actor := maintTestActor(t, st)
	now := time.Now()

	cand := insertMaintRow(t, st, "candidate", 0.5, now.Add(-40*24*time.Hour), nil)
	adopted := insertMaintRow(t, st, "adopted", 0.8, now.Add(-100*24*time.Hour), nil)
	beforeCand := readMaintRow(t, st, cand)
	beforeAdopted := readMaintRow(t, st, adopted)

	res, err := svc.Maintain(ctx, actor, map[string]any{
		"apply":              false,
		"candidate_ttl_days": 30,
		"decay_rate_per_day": 0.005,
		"decay_floor":        0.05,
		"decay_max_step":     0.2,
	})
	if err != nil {
		t.Fatalf("Maintain dry-run: %v", err)
	}
	m, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("result type = %T", res)
	}
	if m["dry_run"] != true || m["apply"] != false {
		t.Fatalf("dry-run flags = %v/%v", m["dry_run"], m["apply"])
	}
	for _, key := range []string{"stale", "conflicts", "tidy", "expire", "decay", "importance"} {
		if _, ok := m[key]; !ok {
			t.Fatalf("dry-run result missing %q", key)
		}
	}

	expire, _ := m["expire"].(map[string]any)
	ids, _ := expire["ids"].([]string)
	foundCand := false
	for _, id := range ids {
		if id == cand {
			foundCand = true
		}
	}
	if !foundCand {
		t.Fatalf("dry-run expire ids = %v, want %s", ids, cand)
	}
	decay, _ := m["decay"].(map[string]any)
	changes, _ := decay["changes"].([]memory.DecayChange)
	foundDecay := false
	for _, c := range changes {
		if c.ID == adopted {
			foundDecay = true
			if c.After != 0.6 || !c.Capped {
				t.Fatalf("dry-run decay change = %+v, want 0.6 capped", c)
			}
		}
	}
	if !foundDecay {
		t.Fatalf("dry-run decay changes = %+v, want %s", changes, adopted)
	}

	// Nothing may have changed in the database.
	afterCand := readMaintRow(t, st, cand)
	afterAdopted := readMaintRow(t, st, adopted)
	if afterCand != beforeCand || afterAdopted != beforeAdopted {
		t.Fatalf("dry-run mutated rows: cand %+v -> %+v, adopted %+v -> %+v",
			beforeCand, afterCand, beforeAdopted, afterAdopted)
	}
	events, err := st.ListKBEvents(ctx, store.KBEventFilter{Kind: "maintain", SessionID: actor.SessionID, Limit: 10})
	if err != nil || len(events) != 1 {
		t.Fatalf("maintain dry-run events = %d err=%v, want 1", len(events), err)
	}
	if events[0].Outcome != "ok" || events[0].Payload["apply"] != false {
		t.Fatalf("dry-run event = %+v", events[0])
	}
}

func TestMaintainApplyExpiresCandidateAndRestoreWorks(t *testing.T) {
	st := openTestStore(t)
	svc := New(st)
	ctx := context.Background()
	actor := maintTestActor(t, st)
	now := time.Now()

	old := insertMaintRow(t, st, "candidate", 0.5, now.Add(-40*24*time.Hour), nil)
	referenced := insertMaintRow(t, st, "candidate", 0.5, now.Add(-40*24*time.Hour), map[string]any{"fetch_count": 1})
	pinned := insertMaintRow(t, st, "candidate", 0.5, now.Add(-40*24*time.Hour), map[string]any{"pinned": true})
	fresh := insertMaintRow(t, st, "candidate", 0.5, now.Add(-5*24*time.Hour), nil)

	res, err := svc.Maintain(ctx, actor, map[string]any{
		"apply":              true,
		"reason":             "集成测试：候选 TTL 过期",
		"candidate_ttl_days": 30,
		"decay":              false,
	})
	if err != nil {
		t.Fatalf("Maintain apply: %v", err)
	}
	m := res.(map[string]any)
	expire := m["expire"].(map[string]any)
	expired, _ := expire["expired"].([]string)
	if len(expired) != 1 || expired[0] != old {
		t.Fatalf("expired = %v, want [%s]", expired, old)
	}
	if got := readMaintRow(t, st, old); got.Status != "stale" || !got.Expired || got.Rev <= 1 {
		t.Fatalf("expired row state = %+v", got)
	}
	// The row is still there, not physically deleted, and the other candidates
	// were left alone.
	for name, id := range map[string]string{"referenced": referenced, "pinned": pinned, "fresh": fresh} {
		if got := readMaintRow(t, st, id); got.Status != "candidate" || got.Expired {
			t.Fatalf("%s candidate changed: %+v", name, got)
		}
	}

	events, err := st.ListKBEvents(ctx, store.KBEventFilter{Kind: "maintain", SessionID: actor.SessionID, Limit: 10})
	if err != nil || len(events) != 1 {
		t.Fatalf("maintain apply events = %d err=%v", len(events), err)
	}
	if events[0].Outcome != "ok" || events[0].Payload["apply"] != true {
		t.Fatalf("apply event = %+v", events[0])
	}
	undo, _ := events[0].Payload["undo"].(map[string]any)
	if undo == nil {
		t.Fatalf("apply event payload missing undo: %+v", events[0].Payload)
	}

	// Reversible: kb_restore returns the expired candidate to the pool.
	if _, err := svc.Call(ctx, "kb_restore", actor, map[string]any{"id": old, "reason": "集成测试：恢复过期候选"}); err != nil {
		t.Fatalf("kb_restore: %v", err)
	}
	restored := readMaintRow(t, st, old)
	if restored.Status != "candidate" || restored.Expired {
		t.Fatalf("restored row state = %+v", restored)
	}
}

func TestMaintainApplyDecayIsIdempotentAndBounded(t *testing.T) {
	st := openTestStore(t)
	svc := New(st)
	ctx := context.Background()
	actor := maintTestActor(t, st)
	now := time.Now()

	cappedID := insertMaintRow(t, st, "adopted", 0.8, now.Add(-100*24*time.Hour), nil)
	floorID := insertMaintRow(t, st, "adopted", 0.06, now.Add(-100*24*time.Hour), nil)
	pinnedID := insertMaintRow(t, st, "adopted", 0.9, now.Add(-100*24*time.Hour), map[string]any{"pinned": true})
	candID := insertMaintRow(t, st, "candidate", 0.5, now.Add(-100*24*time.Hour), nil)

	args := map[string]any{
		"apply":              true,
		"reason":             "集成测试：importance 衰减",
		"expire":             false,
		"decay_rate_per_day": 0.005,
		"decay_floor":        0.05,
		"decay_max_step":     0.2,
	}
	if _, err := svc.Maintain(ctx, actor, args); err != nil {
		t.Fatalf("Maintain apply #1: %v", err)
	}
	if got := readMaintRow(t, st, cappedID); got.Importance != 0.6 || !got.Decayed {
		t.Fatalf("capped row = %+v, want 0.6 decayed", got)
	}
	if got := readMaintRow(t, st, floorID); got.Importance != 0.05 || !got.Decayed {
		t.Fatalf("floor row = %+v, want 0.05 decayed", got)
	}
	if got := readMaintRow(t, st, pinnedID); got.Importance != 0.9 || got.Decayed {
		t.Fatalf("pinned row = %+v, want unchanged", got)
	}
	if got := readMaintRow(t, st, candID); got.Importance != 0.5 || got.Decayed {
		t.Fatalf("candidate row = %+v, want unchanged", got)
	}
	cappedAfterFirst := readMaintRow(t, st, cappedID)

	// A second pass right away must not charge the same time again.
	res, err := svc.Maintain(ctx, actor, args)
	if err != nil {
		t.Fatalf("Maintain apply #2: %v", err)
	}
	decay := res.(map[string]any)["decay"].(map[string]any)
	if decay["changed"] != 0 {
		t.Fatalf("second pass decay changed = %v, want 0", decay["changed"])
	}
	if got := readMaintRow(t, st, cappedID); got.Importance != cappedAfterFirst.Importance || got.Decayed != cappedAfterFirst.Decayed {
		t.Fatalf("second pass mutated capped row: %+v -> %+v", cappedAfterFirst, got)
	}
}

func TestSchedulerTriggersRealMaintain(t *testing.T) {
	st := openTestStore(t)
	svc := New(st)
	ctx := context.Background()
	now := time.Now()

	before := countMaintainEvents(t, st)
	cand := insertMaintRow(t, st, "candidate", 0.5, now.Add(-40*24*time.Hour), nil)

	cfg := DefaultMaintainConfig()
	cfg.Interval = 30 * time.Millisecond
	cfg.Timeout = 5 * time.Second
	cfg.Apply = false
	sched := NewScheduler(svc, cfg)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := sched.Start(runCtx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for countMaintainEvents(t, st) <= before {
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("scheduler did not trigger a maintain event within 5s")
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancel()
	if status := sched.Status(); status.Runs < 1 || status.LastError != "" {
		t.Fatalf("scheduler status = %+v", status)
	}
	if got := readMaintRow(t, st, cand); got.Status != "candidate" || got.Expired {
		t.Fatalf("dry-run scheduler mutated candidate: %+v", got)
	}
}
