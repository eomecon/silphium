package memory

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
)

func TestCandidateDueBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	ttl := 30 * 24 * time.Hour
	base := core.Item{ID: "memory:a", Status: "candidate", CreatedAt: now.Add(-ttl - time.Second)}

	if !CandidateDue(base, now, ttl) {
		t.Fatal("candidate older than ttl should be due")
	}
	exact := base
	exact.CreatedAt = now.Add(-ttl)
	if CandidateDue(exact, now, ttl) {
		t.Fatal("candidate created exactly ttl ago is not due (超过 N 天 is strict)")
	}
	fresh := base
	fresh.CreatedAt = now.Add(-ttl + time.Second)
	if CandidateDue(fresh, now, ttl) {
		t.Fatal("candidate younger than ttl should not be due")
	}
	for name, mutate := range map[string]func(*core.Item){
		"adopted":    func(it *core.Item) { it.Status = "adopted" },
		"stale":      func(it *core.Item) { it.Status = "stale" },
		"pinned":     func(it *core.Item) { it.Pinned = true },
		"deleted":    func(it *core.Item) { d := now; it.DeletedAt = &d },
		"use_count":  func(it *core.Item) { it.UseCount = 1 },
		"inject":     func(it *core.Item) { it.InjectCount = 1 },
		"fetch":      func(it *core.Item) { it.FetchCount = 1 },
		"cite":       func(it *core.Item) { it.CiteCount = 1 },
		"ok":         func(it *core.Item) { it.OKCount = 1 },
		"fail":       func(it *core.Item) { it.FailCount = 1 },
		"no_created": func(it *core.Item) { it.CreatedAt = time.Time{} },
	} {
		item := base
		mutate(&item)
		if CandidateDue(item, now, ttl) {
			t.Fatalf("%s candidate must not be due", name)
		}
	}
}

func TestDecayStepFloorCapAndIdempotence(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	const rate, floor, maxStep = 0.005, 0.05, 0.2

	// A long-idle memory loses the capped amount, not 100 days' worth.
	after, delta, idleDays, capped, floorHit, changed := DecayStep(0.8, now.Add(-100*24*time.Hour), now, rate, floor, maxStep)
	if !changed || !capped || floorHit {
		t.Fatalf("cap case: changed=%v capped=%v floorHit=%v", changed, capped, floorHit)
	}
	if math.Abs(after-0.6) > 1e-9 || math.Abs(delta-0.2) > 1e-9 || math.Abs(idleDays-100) > 1e-6 {
		t.Fatalf("cap case: after=%v delta=%v idleDays=%v, want 0.6/0.2/100", after, delta, idleDays)
	}

	// Below max step: plain rate * idle days.
	after, delta, _, capped, floorHit, changed = DecayStep(0.5, now.Add(-10*24*time.Hour), now, rate, floor, maxStep)
	if !changed || capped || floorHit || math.Abs(after-0.45) > 1e-9 || math.Abs(delta-0.05) > 1e-9 {
		t.Fatalf("linear case: after=%v delta=%v capped=%v floorHit=%v changed=%v", after, delta, capped, floorHit, changed)
	}

	// Floor holds: never below 0.05.
	after, delta, _, _, floorHit, changed = DecayStep(0.1, now.Add(-1000*24*time.Hour), now, rate, floor, maxStep)
	if !changed || !floorHit || math.Abs(after-0.05) > 1e-9 || math.Abs(delta-0.05) > 1e-9 {
		t.Fatalf("floor case: after=%v delta=%v floorHit=%v changed=%v", after, delta, floorHit, changed)
	}
	if _, _, _, _, _, changed := DecayStep(0.05, now.Add(-1000*24*time.Hour), now, rate, floor, maxStep); changed {
		t.Fatal("a row already at the floor must not change")
	}

	// No idle time (same clock re-run after applying) is a no-op.
	if _, _, _, _, _, changed := DecayStep(0.5, now, now, rate, floor, maxStep); changed {
		t.Fatal("zero idle time must not decay")
	}
	// Simulate the first pass writing last_decay_at=now: a second pass at the
	// same Now starts from the new baseline and charges nothing again.
	after1, _, _, _, _, _ := DecayStep(0.5, now.Add(-10*24*time.Hour), now, rate, floor, maxStep)
	after2, _, _, _, _, changed2 := DecayStep(after1, now, now, rate, floor, maxStep)
	if changed2 || after2 != after1 {
		t.Fatalf("second pass with same clock changed %v -> %v", after1, after2)
	}
	// A later pass only charges the time since the last decay.
	after3, delta3, idle3, _, _, changed3 := DecayStep(after1, now, now.Add(24*time.Hour), rate, floor, maxStep)
	if !changed3 || math.Abs(after3-0.445) > 1e-9 || math.Abs(delta3-0.005) > 1e-9 || math.Abs(idle3-1) > 1e-6 {
		t.Fatalf("next-day decay: after=%v delta=%v idle=%v", after3, delta3, idle3)
	}
}

func TestDecayBaselineUsesLatestTimestamp(t *testing.T) {
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	used := created.Add(10 * 24 * time.Hour)
	accessed := created.Add(20 * 24 * time.Hour)
	lastDecay := created.Add(30 * 24 * time.Hour)

	if got := DecayBaseline(created, nil, nil, nil); !got.Equal(created) {
		t.Fatalf("baseline without stamps = %v, want created %v", got, created)
	}
	if got := DecayBaseline(created, &used, nil, nil); !got.Equal(used) {
		t.Fatalf("baseline with last_used = %v, want %v", got, used)
	}
	if got := DecayBaseline(created, &used, &accessed, nil); !got.Equal(accessed) {
		t.Fatalf("baseline with last_accessed = %v, want %v", got, accessed)
	}
	if got := DecayBaseline(created, &used, &accessed, &lastDecay); !got.Equal(lastDecay) {
		t.Fatalf("baseline with last_decay = %v, want %v", got, lastDecay)
	}
}

func TestComputeDistribution(t *testing.T) {
	empty := ComputeDistribution(nil)
	if empty.Count != 0 || len(empty.Buckets) != 5 {
		t.Fatalf("empty distribution = %+v", empty)
	}
	d := ComputeDistribution([]float64{0.05, 0.5, 0.5, 0.9, 1.0})
	if d.Count != 5 || math.Abs(d.Min-0.05) > 1e-9 || math.Abs(d.Max-1) > 1e-9 || math.Abs(d.Avg-0.59) > 1e-9 {
		t.Fatalf("distribution = %+v", d)
	}
	want := []int{1, 0, 2, 0, 2}
	for i, b := range d.Buckets {
		if b.Count != want[i] {
			t.Fatalf("bucket %s count = %d, want %d", b.Label, b.Count, want[i])
		}
	}
}

// ---- integration: real SurrealDB ------------------------------------------

func setMemoryFields(t *testing.T, s *store.Store, vars map[string]any) {
	t.Helper()
	assign := ""
	for k := range vars {
		if k == "id" {
			continue
		}
		if assign != "" {
			assign += ", "
		}
		assign += k + " = $" + k
	}
	if _, err := store.QueryMany[map[string]any](context.Background(), s,
		`UPDATE type::record($id) SET `+assign+`;`, vars); err != nil {
		t.Fatalf("更新记忆字段失败: %v", err)
	}
}

func TestCandidateTTLExpireAndRestore(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.ApplySchema(context.Background()); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	m := New(s)
	ctx := context.Background()
	now := time.Now()
	turn, _ := sourceTurn(t, s)

	old := createRow(t, s, "person", "preference", "candidate", unique("过期候选：本地跑测试"), turn)
	setMemoryFields(t, s, map[string]any{"id": old, "created_at": now.Add(-40 * 24 * time.Hour)})
	usedID := createRow(t, s, "person", "preference", "candidate", unique("被读取过的候选"), turn)
	setMemoryFields(t, s, map[string]any{"id": usedID, "created_at": now.Add(-40 * 24 * time.Hour), "fetch_count": 1})
	pinnedID := createRow(t, s, "person", "preference", "candidate", unique("置顶候选"), turn)
	setMemoryFields(t, s, map[string]any{"id": pinnedID, "created_at": now.Add(-40 * 24 * time.Hour), "pinned": true})
	freshID := createRow(t, s, "person", "preference", "candidate", unique("新鲜候选"), turn)

	due, err := m.DueCandidates(ctx, 30, now, 100)
	if err != nil {
		t.Fatalf("DueCandidates: %v", err)
	}
	found := map[string]bool{}
	for _, it := range due {
		found[it.ID] = true
	}
	if !found[old] || found[usedID] || found[pinnedID] || found[freshID] {
		t.Fatalf("due = %v, want only %s", found, old)
	}

	changed, err := m.ExpireCandidate(ctx, old, now)
	if err != nil || !changed {
		t.Fatalf("ExpireCandidate = %v, %v", changed, err)
	}
	row, err := m.Get(ctx, old)
	if err != nil {
		t.Fatalf("expired row must still exist: %v", err)
	}
	if row.Status != "stale" {
		t.Fatalf("status after expiry = %q, want stale", row.Status)
	}
	rows, err := store.QueryMany[struct {
		Expired bool `json:"expired"`
	}](ctx, s, `SELECT expired_at != NONE AS expired FROM type::record($id);`, map[string]any{"id": old})
	if err != nil || len(rows) != 1 || !rows[0].Expired {
		t.Fatalf("expired_at stamp missing: %+v, %v", rows, err)
	}
	if changed, err := m.ExpireCandidate(ctx, old, now); err != nil || changed {
		t.Fatalf("second expiry must be a no-op, got %v, %v", changed, err)
	}

	// Restore puts the row back in the candidate pool and clears the stamp.
	if err := m.Restore(ctx, old); err != nil {
		t.Fatalf("Restore expired candidate: %v", err)
	}
	restored, err := m.Get(ctx, old)
	if err != nil {
		t.Fatalf("Get restored: %v", err)
	}
	if restored.Status != "candidate" {
		t.Fatalf("status after restore = %q, want candidate", restored.Status)
	}
	rows, err = store.QueryMany[struct {
		Expired bool `json:"expired"`
	}](ctx, s, `SELECT expired_at != NONE AS expired FROM type::record($id);`, map[string]any{"id": old})
	if err != nil || len(rows) != 1 || rows[0].Expired {
		t.Fatalf("expired_at should be cleared after restore: %+v, %v", rows, err)
	}

	// A stale row retired by merge/drop (no stamp) is not restored by this path.
	if err := m.Drop(ctx, usedID); err != nil {
		t.Fatalf("Drop: %v", err)
	}
	if err := m.Restore(ctx, usedID); err == nil {
		t.Fatal("a dropped row without expired_at must not restore")
	}
}

func TestDecayIntegrationIdempotentAndBounded(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.ApplySchema(context.Background()); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	m := New(s)
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	turn, _ := sourceTurn(t, s)

	cappedID := createRow(t, s, "person", "fact", "adopted", unique("衰减封顶测试"), turn)
	setMemoryFields(t, s, map[string]any{"id": cappedID, "importance": 0.8, "created_at": now.Add(-100 * 24 * time.Hour)})
	floorID := createRow(t, s, "person", "fact", "adopted", unique("衰减下限测试"), turn)
	setMemoryFields(t, s, map[string]any{"id": floorID, "importance": 0.06, "created_at": now.Add(-100 * 24 * time.Hour)})
	recentID := createRow(t, s, "person", "fact", "adopted", unique("刚刚访问过的记忆"), turn)
	setMemoryFields(t, s, map[string]any{"id": recentID, "importance": 0.5, "created_at": now.Add(-100 * 24 * time.Hour), "last_accessed_at": now})
	pinnedID := createRow(t, s, "person", "fact", "adopted", unique("置顶不衰减"), turn)
	setMemoryFields(t, s, map[string]any{"id": pinnedID, "importance": 0.9, "created_at": now.Add(-100 * 24 * time.Hour), "pinned": true})
	candID := createRow(t, s, "person", "fact", "candidate", unique("候选不衰减"), turn)
	setMemoryFields(t, s, map[string]any{"id": candID, "importance": 0.5, "created_at": now.Add(-100 * 24 * time.Hour)})

	opts := DecayOptions{RatePerDay: 0.005, Floor: 0.05, MaxStep: 0.2, Now: now, Limit: 500, Apply: true}
	report, err := m.Decay(ctx, opts)
	if err != nil {
		t.Fatalf("Decay apply: %v", err)
	}
	byID := map[string]DecayChange{}
	for _, c := range report.Changes {
		byID[c.ID] = c
	}
	if c, ok := byID[cappedID]; !ok || math.Abs(c.After-0.6) > 1e-9 || !c.Capped {
		t.Fatalf("capped change = %+v (ok=%v), want 0.6 capped", c, ok)
	}
	if c, ok := byID[floorID]; !ok || math.Abs(c.After-0.05) > 1e-9 || !c.FloorHit {
		t.Fatalf("floor change = %+v (ok=%v), want 0.05 floorHit", c, ok)
	}
	if _, ok := byID[recentID]; ok {
		t.Fatal("recently accessed row must not be charged for old idle time")
	}
	if _, ok := byID[pinnedID]; ok {
		t.Fatal("pinned row must not decay")
	}
	if _, ok := byID[candID]; ok {
		t.Fatal("candidate must not decay")
	}

	check := func(id string, wantImportance float64, wantDecaySet bool) {
		t.Helper()
		got, err := m.Get(ctx, id)
		if err != nil {
			t.Fatalf("Get %s: %v", id, err)
		}
		if math.Abs(got.Importance-wantImportance) > 1e-9 {
			t.Fatalf("%s importance = %v, want %v", id, got.Importance, wantImportance)
		}
		stamp, err := store.QueryMany[struct {
			Set bool `json:"set"`
		}](ctx, s, `SELECT last_decay_at != NONE AS set FROM type::record($id);`, map[string]any{"id": id})
		if err != nil || len(stamp) != 1 || stamp[0].Set != wantDecaySet {
			t.Fatalf("%s last_decay_at set = %+v (err=%v), want %v", id, stamp, err, wantDecaySet)
		}
	}
	check(cappedID, 0.6, true)
	check(floorID, 0.05, true)
	check(recentID, 0.5, false)
	check(pinnedID, 0.9, false)
	check(candID, 0.5, false)

	// Same clock again: nothing is charged twice.
	again, err := m.Decay(ctx, opts)
	if err != nil {
		t.Fatalf("Decay repeat: %v", err)
	}
	if again.Changed != 0 {
		t.Fatalf("repeat pass changed %d rows, want 0: %+v", again.Changed, again.Changes)
	}
	check(cappedID, 0.6, true)

	// One day later only the single day is charged from the last_decay_at.
	later := opts
	later.Now = now.Add(24 * time.Hour)
	next, err := m.Decay(ctx, later)
	if err != nil {
		t.Fatalf("Decay next day: %v", err)
	}
	byID = map[string]DecayChange{}
	for _, c := range next.Changes {
		byID[c.ID] = c
	}
	if c, ok := byID[cappedID]; !ok || math.Abs(c.After-0.595) > 1e-9 {
		t.Fatalf("next-day capped change = %+v (ok=%v), want 0.595", c, ok)
	}
	if _, ok := byID[floorID]; ok {
		t.Fatal("row at floor must stay at floor")
	}
	check(cappedID, 0.595, true)
}
