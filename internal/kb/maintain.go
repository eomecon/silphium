package kb

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/memory"
)

// ---- scheduled maintenance ------------------------------------------------

// MaintainConfig configures the built-in periodic kb maintain task. The task
// is opt-in: the gateway only starts a Scheduler when Enabled is true, and
// Apply defaults to false so the first runs are dry-run reports.
type MaintainConfig struct {
	Enabled bool
	Apply   bool
	// Interval is the period between runs when At is empty.
	Interval time.Duration
	// At is an optional local wall-clock time "HH:MM". When set it wins over
	// Interval and the task runs once a day at that minute.
	At               string
	AgeDays          int
	CandidateTTLDays int
	Expire           bool
	Decay            bool
	DecayRatePerDay  float64
	DecayFloor       float64
	DecayMaxStep     float64
	// Timeout bounds one run so a stuck pass cannot hold the scheduler.
	Timeout time.Duration
}

// DefaultMaintainConfig returns the maintenance defaults: daily, dry-run,
// 30-day stale window and candidate TTL, bounded importance decay.
func DefaultMaintainConfig() MaintainConfig {
	return MaintainConfig{
		Interval:         24 * time.Hour,
		AgeDays:          defaultStaleAgeDays,
		CandidateTTLDays: memory.DefaultCandidateTTLDays,
		Expire:           true,
		Decay:            true,
		DecayRatePerDay:  memory.DefaultDecayRatePerDay,
		DecayFloor:       memory.DefaultDecayFloor,
		DecayMaxStep:     memory.DefaultDecayMaxStep,
		Timeout:          5 * time.Minute,
	}
}

func (c MaintainConfig) normalized() MaintainConfig {
	d := DefaultMaintainConfig()
	if c.Interval <= 0 {
		c.Interval = d.Interval
	}
	if c.AgeDays <= 0 {
		c.AgeDays = d.AgeDays
	}
	if c.AgeDays > 365 {
		c.AgeDays = 365
	}
	if c.CandidateTTLDays <= 0 {
		c.CandidateTTLDays = d.CandidateTTLDays
	}
	if c.CandidateTTLDays > 3650 {
		c.CandidateTTLDays = 3650
	}
	if c.DecayRatePerDay <= 0 {
		c.DecayRatePerDay = d.DecayRatePerDay
	}
	if c.DecayFloor <= 0 {
		c.DecayFloor = d.DecayFloor
	}
	if c.DecayMaxStep <= 0 {
		c.DecayMaxStep = d.DecayMaxStep
	}
	if c.Timeout <= 0 {
		c.Timeout = d.Timeout
	}
	c.At = strings.TrimSpace(c.At)
	return c
}

// Validate rejects a schedule or decay setting that cannot be honoured.
func (c MaintainConfig) Validate() error {
	if c.At != "" {
		if _, _, err := parseClock(c.At); err != nil {
			return err
		}
	} else if c.Interval <= 0 {
		return errors.New("kb.maintain.interval 必须大于 0")
	}
	if c.DecayRatePerDay > 1 {
		return errors.New("kb.maintain.decay_rate_per_day 不能超过 1")
	}
	if c.DecayFloor < 0 || c.DecayFloor >= 1 {
		return errors.New("kb.maintain.decay_floor 必须在 [0,1) 内")
	}
	if c.DecayMaxStep < 0 || c.DecayMaxStep > 1 {
		return errors.New("kb.maintain.decay_max_step 必须在 [0,1] 内")
	}
	return nil
}

// parseClock accepts "HH:MM" in 24-hour local time.
func parseClock(s string) (hour, minute int, err error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("时间格式应为 HH:MM，得到 %q", s)
	}
	hour, err = strconv.Atoi(parts[0])
	if err != nil || hour < 0 || hour > 23 {
		return 0, 0, fmt.Errorf("小时应在 00-23 之间，得到 %q", s)
	}
	minute, err = strconv.Atoi(parts[1])
	if err != nil || minute < 0 || minute > 59 {
		return 0, 0, fmt.Errorf("分钟应在 00-59 之间，得到 %q", s)
	}
	return hour, minute, nil
}

// SchedulerStatus is the last known state of the periodic maintain task.
type SchedulerStatus struct {
	Runs      int        `json:"runs"`
	LastRun   *time.Time `json:"last_run,omitempty"`
	LastError string     `json:"last_error,omitempty"`
	NextRun   *time.Time `json:"next_run,omitempty"`
}

// Scheduler runs kb maintain on a timer inside the gateway process. It is
// deliberately boring: one goroutine, a bounded per-run timeout, panic
// recovery, and a log line per run; a failed pass never stops the timer.
type Scheduler struct {
	run  func(context.Context) (any, error)
	cfg  MaintainConfig
	now  func() time.Time
	logf func(string, ...any)

	mu      sync.Mutex
	runs    int
	lastRun time.Time
	lastErr string
	nextRun time.Time
}

// NewScheduler builds a Scheduler bound to the KB service.
func NewScheduler(svc *Service, cfg MaintainConfig) *Scheduler {
	cfg = cfg.normalized()
	run := func(ctx context.Context) (any, error) {
		return svc.Maintain(ctx, driver.Actor{}, map[string]any{
			"apply":              cfg.Apply,
			"age_days":           cfg.AgeDays,
			"candidate_ttl_days": cfg.CandidateTTLDays,
			"expire":             cfg.Expire,
			"decay":              cfg.Decay,
			"decay_rate_per_day": cfg.DecayRatePerDay,
			"decay_floor":        cfg.DecayFloor,
			"decay_max_step":     cfg.DecayMaxStep,
			"reason":             "silphium kb maintain (scheduled)",
		})
	}
	return newScheduler(run, cfg, log.Printf, time.Now)
}

func newScheduler(run func(context.Context) (any, error), cfg MaintainConfig, logf func(string, ...any), now func() time.Time) *Scheduler {
	if logf == nil {
		logf = log.Printf
	}
	if now == nil {
		now = time.Now
	}
	return &Scheduler{run: run, cfg: cfg.normalized(), now: now, logf: logf}
}

// NextRun returns the first scheduled time strictly after from.
func (s *Scheduler) NextRun(from time.Time) time.Time {
	if s.cfg.At != "" {
		if hour, minute, err := parseClock(s.cfg.At); err == nil {
			next := time.Date(from.Year(), from.Month(), from.Day(), hour, minute, 0, 0, from.Location())
			if !next.After(from) {
				next = next.Add(24 * time.Hour)
			}
			return next
		}
	}
	interval := s.cfg.Interval
	if interval <= 0 {
		interval = 24 * time.Hour
	}
	return from.Add(interval)
}

// Start validates the config and launches the loop. It returns immediately;
// the caller stops it by cancelling ctx.
func (s *Scheduler) Start(ctx context.Context) error {
	if err := s.cfg.Validate(); err != nil {
		return err
	}
	next := s.NextRun(s.now())
	s.mu.Lock()
	s.nextRun = next
	s.mu.Unlock()
	s.logf("kb maintain: scheduled next run at %s (apply=%v, interval=%s, at=%q)",
		next.Format(time.RFC3339), s.cfg.Apply, s.cfg.Interval, s.cfg.At)
	go s.loop(ctx, next)
	return nil
}

func (s *Scheduler) loop(ctx context.Context, next time.Time) {
	delay := next.Sub(s.now())
	if delay < 0 {
		delay = 0
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.fire(ctx)
			if ctx.Err() != nil {
				return
			}
			next = s.NextRun(s.now())
			s.mu.Lock()
			s.nextRun = next
			s.mu.Unlock()
			delay = next.Sub(s.now())
			if delay <= 0 {
				delay = time.Millisecond
			}
			timer.Reset(delay)
		}
	}
}

// fire executes one bounded pass. Panics are recovered and reported as a
// failed run so the timer keeps going and the gateway stays up.
func (s *Scheduler) fire(ctx context.Context) {
	timeout := s.cfg.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var res any
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("panic: %v", r)
			}
		}()
		res, err = s.run(rctx)
	}()

	s.mu.Lock()
	s.runs++
	s.lastRun = s.now()
	if err != nil {
		s.lastErr = err.Error()
	} else {
		s.lastErr = ""
	}
	runs := s.runs
	s.mu.Unlock()

	if err != nil {
		if ctx.Err() == nil {
			s.logf("kb maintain: scheduled run #%d failed: %v", runs, err)
		}
		return
	}
	s.logf("kb maintain: scheduled run #%d ok (%s)", runs, summarizeMaintain(res))
}

// Status reports the last run for observability and tests.
func (s *Scheduler) Status() SchedulerStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := SchedulerStatus{Runs: s.runs, LastError: s.lastErr}
	if !s.lastRun.IsZero() {
		t := s.lastRun
		st.LastRun = &t
	}
	if !s.nextRun.IsZero() {
		t := s.nextRun
		st.NextRun = &t
	}
	return st
}

func summarizeMaintain(res any) string {
	m, ok := res.(map[string]any)
	if !ok {
		return "done"
	}
	parts := []string{fmt.Sprintf("apply=%v", m["apply"])}
	if stale, ok := m["stale"].(map[string]any); ok {
		parts = append(parts, fmt.Sprintf("stale=%v", stale["count"]))
	}
	if expire, ok := m["expire"].(map[string]any); ok {
		parts = append(parts, fmt.Sprintf("expire=%v", expire["count"]))
		if expired, ok := expire["expired"].([]string); ok {
			parts = append(parts, fmt.Sprintf("expired=%d", len(expired)))
		}
	}
	if decay, ok := m["decay"].(map[string]any); ok {
		parts = append(parts, fmt.Sprintf("decay_changed=%v", decay["changed"]))
	}
	return strings.Join(parts, " ")
}

// ---- kb_maintain ----------------------------------------------------------

type maintainOptions struct {
	Apply            bool
	AgeDays          int
	CandidateTTLDays int
	ExpireEnabled    bool
	DecayEnabled     bool
	DecayRatePerDay  float64
	DecayFloor       float64
	DecayMaxStep     float64
	Limit            int
	Now              time.Time
}

func parseMaintainOptions(args map[string]any) maintainOptions {
	o := maintainOptions{
		Apply:            boolArg(args, "apply"),
		AgeDays:          intArg(args, "age_days"),
		CandidateTTLDays: intArg(args, "candidate_ttl_days"),
		ExpireEnabled:    boolArgDefault(args, "expire", true),
		DecayEnabled:     boolArgDefault(args, "decay", true),
		DecayRatePerDay:  floatArg(args, "decay_rate_per_day"),
		DecayFloor:       floatArg(args, "decay_floor"),
		DecayMaxStep:     floatArg(args, "decay_max_step"),
		Limit:            intArg(args, "limit"),
		Now:              time.Now(),
	}
	if o.AgeDays <= 0 {
		o.AgeDays = defaultStaleAgeDays
	}
	if o.AgeDays > 365 {
		o.AgeDays = 365
	}
	if o.CandidateTTLDays <= 0 {
		o.CandidateTTLDays = memory.DefaultCandidateTTLDays
	}
	if o.CandidateTTLDays > 3650 {
		o.CandidateTTLDays = 3650
	}
	if o.DecayRatePerDay <= 0 {
		o.DecayRatePerDay = memory.DefaultDecayRatePerDay
	}
	if o.DecayRatePerDay > 1 {
		o.DecayRatePerDay = 1
	}
	if o.DecayFloor <= 0 {
		o.DecayFloor = memory.DefaultDecayFloor
	}
	if o.DecayFloor > 1 {
		o.DecayFloor = 1
	}
	if o.DecayMaxStep <= 0 {
		o.DecayMaxStep = memory.DefaultDecayMaxStep
	}
	if o.DecayMaxStep > 1 {
		o.DecayMaxStep = 1
	}
	if o.Limit <= 0 || o.Limit > memory.DefaultMaintainLimit {
		o.Limit = memory.DefaultMaintainLimit
	}
	return o
}

// Maintain is the one-call knowledge-base maintenance pass: stale list,
// conflicts, near-duplicate clusters, candidate TTL sweep, importance decay
// and the importance distribution. Without apply it only reports (dry-run) and
// writes no memory rows; with apply every mutation is gated by one audit event
// naming the reason and, for expired candidates, the undo call.
func (s *Service) Maintain(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	o := parseMaintainOptions(args)
	ev := s.baseEvent(actor, "maintain")
	reason := strings.TrimSpace(strArg(args, "reason"))
	if o.Apply {
		var err error
		reason, err = requireReason(args)
		if err != nil {
			return nil, err
		}
	}

	staleRes, err := s.stale(ctx, actor, map[string]any{"age_days": o.AgeDays})
	if err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	conflictsRes, err := s.conflicts(ctx, actor, nil)
	if err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}

	clusters, err := s.loadForTidy(ctx)
	if err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	clusterViews := make([]clusterView, 0, len(clusters))
	clusterIDs := make([]string, 0)
	for _, c := range clusters {
		clusterViews = append(clusterViews, clusterView{Status: c.Status, Scope: c.Scope, Type: c.Type, IDs: c.Ids(), Runes: c.Runes()})
		clusterIDs = append(clusterIDs, c.Ids()...)
	}

	due := []core.Item{}
	if o.ExpireEnabled {
		due, err = s.mem.DueCandidates(ctx, o.CandidateTTLDays, o.Now, o.Limit)
		if err != nil {
			s.logError(ctx, ev, args, reason, err)
			return nil, err
		}
	}
	expireViews := itemViews(due)
	expireIDs := make([]string, 0, len(due))
	for _, it := range due {
		expireIDs = append(expireIDs, it.ID)
	}

	decayPreview := memory.DecayReport{}
	if o.DecayEnabled {
		decayPreview, err = s.mem.Decay(ctx, memory.DecayOptions{
			RatePerDay: o.DecayRatePerDay, Floor: o.DecayFloor, MaxStep: o.DecayMaxStep,
			Now: o.Now, Limit: o.Limit, Apply: false,
		})
		if err != nil {
			s.logError(ctx, ev, args, reason, err)
			return nil, err
		}
	}

	dist, err := s.mem.ImportanceDistribution(ctx)
	if err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}

	expired := []string{}
	if !o.Apply {
		tidyRes := map[string]any{"apply": false, "clusters": clusterViews}
		ev.HitIDs = expireIDs
		ev.TargetIDs = expireIDs
		ev.Payload = map[string]any{
			"apply":              false,
			"dry_run":            true,
			"args":               auditArgs(args),
			"age_days":           o.AgeDays,
			"candidate_ttl_days": o.CandidateTTLDays,
			"cluster_count":      len(clusterViews),
			"expire_count":       len(due),
			"expire_ids":         expireIDs,
			"decay_changed":      decayPreview.Changed,
			"decay_changes":      decayPreview.Changes,
		}
		s.logRead(ctx, ev, start)
		return maintainResult(o, staleRes, conflictsRes, tidyRes, expireViews, expireIDs, expired, decayPreview, dist), nil
	}

	if err := s.checkMutationCap(ctx, actor); err != nil {
		return nil, err
	}
	undo := make([]map[string]any, 0, len(expireIDs))
	for _, id := range expireIDs {
		undo = append(undo, map[string]any{"tool": "kb_restore", "args": map[string]any{"id": id}})
	}
	ev.TargetIDs = append(append([]string{}, clusterIDs...), expireIDs...)
	ev.Payload = map[string]any{
		"apply":              true,
		"args":               auditArgs(args),
		"reason":             truncateRunes(reason, 500),
		"age_days":           o.AgeDays,
		"candidate_ttl_days": o.CandidateTTLDays,
		"cluster_ids":        clusterIDs,
		"expire_ids":         expireIDs,
		"decay_changes":      decayPreview.Changes,
		"undo":               map[string]any{"expire": undo},
	}
	if err := s.gate(ctx, ev); err != nil {
		return nil, err
	}

	tidyRes, err := s.tidy(ctx, actor, map[string]any{"apply": true, "reason": reason})
	if err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}

	for _, it := range due {
		changed, err := s.mem.ExpireCandidate(ctx, it.ID, o.Now)
		if err != nil {
			s.logError(ctx, ev, args, reason, err)
			return nil, fmt.Errorf("过期候选 %s 失败: %w", it.ID, err)
		}
		if changed {
			expired = append(expired, it.ID)
		}
	}

	decayApplied := decayPreview
	if o.DecayEnabled {
		decayApplied, err = s.mem.Decay(ctx, memory.DecayOptions{
			RatePerDay: o.DecayRatePerDay, Floor: o.DecayFloor, MaxStep: o.DecayMaxStep,
			Now: o.Now, Limit: o.Limit, Apply: true,
		})
		if err != nil {
			s.logError(ctx, ev, args, reason, err)
			return nil, err
		}
	}

	return maintainResult(o, staleRes, conflictsRes, tidyRes, expireViews, expireIDs, expired, decayApplied, dist), nil
}

func maintainResult(o maintainOptions, staleRes, conflictsRes, tidyRes any, expireViews []ItemView, expireIDs, expired []string, decay memory.DecayReport, dist memory.ImportanceDistribution) map[string]any {
	if expireViews == nil {
		expireViews = []ItemView{}
	}
	if expireIDs == nil {
		expireIDs = []string{}
	}
	if expired == nil {
		expired = []string{}
	}
	return map[string]any{
		"apply":      o.Apply,
		"dry_run":    !o.Apply,
		"age_days":   o.AgeDays,
		"stale":      staleRes,
		"conflicts":  conflictsRes,
		"tidy":       tidyRes,
		"importance": dist,
		"expire": map[string]any{
			"enabled":            o.ExpireEnabled,
			"candidate_ttl_days": o.CandidateTTLDays,
			"cutoff":             o.Now.Add(-time.Duration(o.CandidateTTLDays) * 24 * time.Hour).Format(time.RFC3339),
			"count":              len(expireViews),
			"items":              expireViews,
			"ids":                expireIDs,
			"expired":            expired,
		},
		"decay": decayResult(o.DecayEnabled, decay, !o.Apply),
	}
}

func decayResult(enabled bool, r memory.DecayReport, dryRun bool) map[string]any {
	out := map[string]any{"enabled": enabled, "dry_run": dryRun}
	if !enabled {
		return out
	}
	changes := r.Changes
	if changes == nil {
		changes = []memory.DecayChange{}
	}
	out["apply"] = r.Apply
	out["rate_per_day"] = r.RatePerDay
	out["floor"] = r.Floor
	out["max_step"] = r.MaxStep
	out["scanned"] = r.Scanned
	out["changed"] = r.Changed
	out["skipped"] = r.Skipped
	out["changes"] = changes
	return out
}

// ---- extra argument helpers ----------------------------------------------

func boolArgDefault(args map[string]any, key string, def bool) bool {
	if args == nil {
		return def
	}
	if _, ok := args[key]; !ok {
		return def
	}
	if args[key] == nil {
		return def
	}
	return boolArg(args, key)
}

func floatArg(args map[string]any, key string) float64 {
	if args == nil {
		return 0
	}
	v, ok := args[key]
	if !ok || v == nil {
		return 0
	}
	switch t := v.(type) {
	case float64:
		return t
	case float32:
		return float64(t)
	case int:
		return float64(t)
	case int64:
		return float64(t)
	default:
		return 0
	}
}
