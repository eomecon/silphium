package kb

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/memory"
)

func TestParseMaintainOptionsDefaults(t *testing.T) {
	o := parseMaintainOptions(nil)
	if o.Apply || !o.ExpireEnabled || !o.DecayEnabled {
		t.Fatalf("default switches = apply:%v expire:%v decay:%v", o.Apply, o.ExpireEnabled, o.DecayEnabled)
	}
	if o.AgeDays != 30 || o.CandidateTTLDays != memory.DefaultCandidateTTLDays {
		t.Fatalf("default windows = age:%d ttl:%d", o.AgeDays, o.CandidateTTLDays)
	}
	if o.DecayRatePerDay != memory.DefaultDecayRatePerDay || o.DecayFloor != memory.DefaultDecayFloor || o.DecayMaxStep != memory.DefaultDecayMaxStep {
		t.Fatalf("default decay = %v/%v/%v", o.DecayRatePerDay, o.DecayFloor, o.DecayMaxStep)
	}
	if o.Limit != memory.DefaultMaintainLimit {
		t.Fatalf("default limit = %d", o.Limit)
	}

	custom := parseMaintainOptions(map[string]any{
		"apply":              true,
		"age_days":           45,
		"candidate_ttl_days": 14,
		"expire":             false,
		"decay":              false,
		"decay_rate_per_day": 0.01,
		"decay_floor":        0.1,
		"decay_max_step":     0.3,
		"limit":              20,
	})
	if !custom.Apply || custom.ExpireEnabled || custom.DecayEnabled {
		t.Fatalf("custom switches = %+v", custom)
	}
	if custom.AgeDays != 45 || custom.CandidateTTLDays != 14 || custom.Limit != 20 {
		t.Fatalf("custom windows = %+v", custom)
	}
	if custom.DecayRatePerDay != 0.01 || custom.DecayFloor != 0.1 || custom.DecayMaxStep != 0.3 {
		t.Fatalf("custom decay = %+v", custom)
	}
}

func TestMaintainConfigValidate(t *testing.T) {
	cfg := DefaultMaintainConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config invalid: %v", err)
	}
	cfg.At = "03:30"
	cfg.Interval = 0
	if err := cfg.Validate(); err != nil {
		t.Fatalf("at-only config invalid: %v", err)
	}
	cases := map[string]func(*MaintainConfig){
		"bad clock":     func(c *MaintainConfig) { c.At = "25:00" },
		"bad format":    func(c *MaintainConfig) { c.At = "3pm" },
		"zero interval": func(c *MaintainConfig) { c.At = ""; c.Interval = 0 },
		"floor 1":       func(c *MaintainConfig) { c.At = ""; c.DecayFloor = 1 },
		"rate > 1":      func(c *MaintainConfig) { c.At = ""; c.DecayRatePerDay = 2 },
		"step < 0":      func(c *MaintainConfig) { c.At = ""; c.DecayMaxStep = -0.1 },
	}
	for name, mutate := range cases {
		c := DefaultMaintainConfig()
		mutate(&c)
		if err := c.Validate(); err == nil {
			t.Fatalf("%s: Validate accepted invalid config %+v", name, c)
		}
	}
	// Normalize fills an unset interval back to the daily default.
	if got := (MaintainConfig{}).normalized(); got.Interval != 24*time.Hour || got.CandidateTTLDays != 30 {
		t.Fatalf("normalized zero config = %+v", got)
	}
}

func TestSchedulerNextRun(t *testing.T) {
	loc := time.Local
	cfg := DefaultMaintainConfig()
	cfg.At = "03:00"
	s := newScheduler(func(context.Context) (any, error) { return nil, nil }, cfg, func(string, ...any) {}, nil)

	early := time.Date(2026, 12, 30, 2, 0, 0, 0, loc)
	if got := s.NextRun(early); !got.Equal(time.Date(2026, 12, 30, 3, 0, 0, 0, loc)) {
		t.Fatalf("NextRun(02:00) = %v, want same day 03:00", got)
	}
	late := time.Date(2026, 12, 30, 4, 0, 0, 0, loc)
	if got := s.NextRun(late); !got.Equal(time.Date(2026, 12, 31, 3, 0, 0, 0, loc)) {
		t.Fatalf("NextRun(04:00) = %v, want next day 03:00", got)
	}
	exact := time.Date(2026, 12, 30, 3, 0, 0, 0, loc)
	if got := s.NextRun(exact); !got.Equal(time.Date(2026, 12, 31, 3, 0, 0, 0, loc)) {
		t.Fatalf("NextRun(03:00) = %v, want next day 03:00 (strictly after)", got)
	}

	cfg.At = ""
	cfg.Interval = 90 * time.Minute
	s = newScheduler(func(context.Context) (any, error) { return nil, nil }, cfg, func(string, ...any) {}, nil)
	if got := s.NextRun(early); !got.Equal(early.Add(90 * time.Minute)) {
		t.Fatalf("interval NextRun = %v, want +90m", got)
	}
}

func TestSchedulerFiresMaintainOnce(t *testing.T) {
	var runs atomic.Int32
	fired := make(chan struct{}, 4)
	cfg := DefaultMaintainConfig()
	cfg.Interval = 100 * time.Millisecond
	cfg.Timeout = time.Second

	var logs lockedBuffer
	s := newScheduler(func(ctx context.Context) (any, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("maintain run must carry a deadline")
		}
		if runs.Add(1) == 1 {
			fired <- struct{}{}
		}
		return map[string]any{"apply": false, "stale": map[string]any{"count": 0}}, nil
	}, cfg, logs.logf, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	select {
	case <-fired:
	case <-time.After(2 * time.Second):
		t.Fatal("scheduler did not fire within 2s")
	}
	cancel()
	time.Sleep(150 * time.Millisecond)
	if got := runs.Load(); got != 1 {
		t.Fatalf("runs = %d, want exactly 1", got)
	}
	st := s.Status()
	if st.Runs != 1 || st.LastRun == nil || st.LastError != "" || st.NextRun == nil {
		t.Fatalf("status = %+v", st)
	}
	if !strings.Contains(logs.String(), "scheduled run #1 ok") {
		t.Fatalf("logs missing ok line: %q", logs.String())
	}
}

func TestSchedulerRecoversPanicAndKeepsTicking(t *testing.T) {
	var runs atomic.Int32
	cfg := DefaultMaintainConfig()
	cfg.Interval = 20 * time.Millisecond
	cfg.Timeout = time.Second
	var logs lockedBuffer
	s := newScheduler(func(context.Context) (any, error) {
		runs.Add(1)
		panic("boom")
	}, cfg, logs.logf, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for runs.Load() < 2 {
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("scheduler stopped ticking after panic; runs=%d", runs.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	st := s.Status()
	if !strings.Contains(st.LastError, "boom") {
		t.Fatalf("LastError = %q, want panic message", st.LastError)
	}
	if !strings.Contains(logs.String(), "failed") {
		t.Fatalf("logs missing failure line: %q", logs.String())
	}
}

func TestSchedulerRejectsInvalidConfig(t *testing.T) {
	cfg := DefaultMaintainConfig()
	cfg.At = "99:99"
	var runs atomic.Int32
	s := newScheduler(func(context.Context) (any, error) {
		runs.Add(1)
		return nil, nil
	}, cfg, func(string, ...any) {}, nil)
	if err := s.Start(context.Background()); err == nil {
		t.Fatal("Start accepted invalid schedule")
	}
	time.Sleep(30 * time.Millisecond)
	if runs.Load() != 0 {
		t.Fatal("invalid scheduler must not run")
	}
}

func TestMaintainResultShape(t *testing.T) {
	o := parseMaintainOptions(nil)
	out := maintainResult(o, map[string]any{"count": 0}, map[string]any{"count": 0},
		map[string]any{"apply": false, "clusters": []clusterView{}},
		[]ItemView{}, []string{}, []string{},
		memory.DecayReport{Apply: false, RatePerDay: 0.005, Floor: 0.05, MaxStep: 0.2, Changes: []memory.DecayChange{}},
		memory.ComputeDistribution(nil))
	for _, key := range []string{"apply", "dry_run", "stale", "conflicts", "tidy", "expire", "decay", "importance"} {
		if _, ok := out[key]; !ok {
			t.Fatalf("result missing %q: %v", key, out)
		}
	}
	if out["dry_run"] != true {
		t.Fatalf("dry_run = %v", out["dry_run"])
	}
	expire, _ := out["expire"].(map[string]any)
	if expire["count"] != 0 || expire["candidate_ttl_days"] != 30 {
		t.Fatalf("expire view = %v", expire)
	}
	if items, ok := expire["items"].([]ItemView); !ok || len(items) != 0 {
		t.Fatalf("expire items = %#v, want empty slice", expire["items"])
	}
	decay, _ := out["decay"].(map[string]any)
	if decay["enabled"] != true || decay["changes"] == nil {
		t.Fatalf("decay view = %v", decay)
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *lockedBuffer) logf(format string, args ...any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, _ = fmt.Fprintf(&b.buf, format+"\n", args...)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
