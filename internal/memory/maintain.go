package memory

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
)

// Maintenance rules live here and nowhere else:
//
//  1. Candidate TTL only retires rows nobody ever touched (no adopt, no
//     citation/outcome/fetch/inject). Retirement flips status to stale and
//     stamps expired_at; the row is never deleted and Restore puts it back in
//     the candidate pool.
//  2. Importance decay is incremental and idempotent. The idle clock starts at
//     the latest of creation, last decay and last access, so a pass only
//     charges the time since the previous pass and a second pass with the same
//     clock changes nothing.
//  3. Decay never breaks through the floor and never drops more than MaxStep
//     in one pass, so a long-idle but important memory loses a bounded amount.

const (
	// DefaultCandidateTTLDays is how old an untouched candidate must be before
	// the sweep retires it.
	DefaultCandidateTTLDays = 30
	// DefaultDecayRatePerDay is the importance lost per idle day.
	DefaultDecayRatePerDay = 0.005
	// DefaultDecayFloor is the lowest importance decay may reach. It matches
	// the floor RecordOutcome already uses for failed outcomes.
	DefaultDecayFloor = 0.05
	// DefaultDecayMaxStep caps how much one pass may subtract from one row.
	DefaultDecayMaxStep = 0.2
	// DefaultMaintainLimit bounds how many rows one maintenance pass touches.
	DefaultMaintainLimit = 500

	importancePrecision = 10000 // 4 decimal places
)

func roundImportance(v float64) float64 {
	return math.Round(v*importancePrecision) / importancePrecision
}

// CandidateDue reports whether a candidate row is old enough for the TTL sweep
// and has never been referenced. The boundary is strict: a row created exactly
// ttl ago is not due yet ("超过 N 天").
func CandidateDue(item core.Item, now time.Time, ttl time.Duration) bool {
	if item.Status != "candidate" || item.Pinned || item.DeletedAt != nil {
		return false
	}
	if item.UseCount > 0 || item.InjectCount > 0 || item.FetchCount > 0 ||
		item.CiteCount > 0 || item.OKCount > 0 || item.FailCount > 0 {
		return false
	}
	if ttl <= 0 {
		ttl = DefaultCandidateTTLDays * 24 * time.Hour
	}
	if item.CreatedAt.IsZero() {
		return false
	}
	return item.CreatedAt.Before(now.Add(-ttl))
}

// DueCandidates lists candidates that the TTL sweep would retire at now.
func (m *Memory) DueCandidates(ctx context.Context, ttlDays int, now time.Time, limit int) ([]core.Item, error) {
	if ttlDays <= 0 {
		ttlDays = DefaultCandidateTTLDays
	}
	if now.IsZero() {
		now = time.Now()
	}
	if limit <= 0 || limit > DefaultMaintainLimit {
		limit = DefaultMaintainLimit
	}
	cutoff := now.Add(-time.Duration(ttlDays) * 24 * time.Hour)
	rows, err := store.QueryMany[row](ctx, m.store,
		`SELECT `+selectFields+` FROM memory
		 WHERE status = 'candidate' AND deleted_at IS NONE AND pinned = false
		   AND use_count = 0 AND inject_count = 0 AND fetch_count = 0
		   AND cite_count = 0 AND ok_count = 0 AND fail_count = 0
		   AND created_at < $cutoff
		 ORDER BY created_at ASC LIMIT $limit;`,
		map[string]any{"cutoff": cutoff, "limit": limit})
	if err != nil {
		return nil, fmt.Errorf("查询过期候选失败: %w", err)
	}
	items := make([]core.Item, 0, len(rows))
	for _, r := range rows {
		items = append(items, r.item())
	}
	return items, nil
}

// ExpireCandidate retires one candidate without deleting it. It reports
// whether the row actually changed; rows that are no longer candidates are
// left alone.
func (m *Memory) ExpireCandidate(ctx context.Context, id string, now time.Time) (bool, error) {
	if now.IsZero() {
		now = time.Now()
	}
	current, err := m.Get(ctx, id)
	if err != nil {
		return false, err
	}
	if current.Status != "candidate" {
		return false, nil
	}
	updated, err := store.QueryMany[row](ctx, m.store,
		`UPDATE type::record($id) SET status = 'stale', expired_at = $now, rev = rev + 1
		 WHERE status = 'candidate' RETURN AFTER;`,
		map[string]any{"id": recordRef(id), "now": now})
	if err != nil {
		return false, fmt.Errorf("过期候选失败: %w", err)
	}
	return len(updated) > 0, nil
}

// expiredAt reads the expiry stamp of one row. A stale row with a stamp came
// from the TTL sweep and can be restored; a stale row without one was merged
// or dropped by hand and stays retired.
func (m *Memory) expiredAt(ctx context.Context, id string) (*time.Time, error) {
	rows, err := store.QueryMany[struct {
		ExpiredAt *time.Time `json:"expired_at"`
	}](ctx, m.store, `SELECT expired_at FROM type::record($id);`, map[string]any{"id": recordRef(id)})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return rows[0].ExpiredAt, nil
}

// DecayOptions parameterises one importance decay pass.
type DecayOptions struct {
	RatePerDay float64
	Floor      float64
	MaxStep    float64
	Now        time.Time
	Limit      int
	Apply      bool
}

func (o DecayOptions) normalized() DecayOptions {
	if o.RatePerDay <= 0 {
		o.RatePerDay = DefaultDecayRatePerDay
	}
	if o.RatePerDay > 1 {
		o.RatePerDay = 1
	}
	if o.Floor <= 0 {
		o.Floor = DefaultDecayFloor
	}
	if o.Floor > 1 {
		o.Floor = 1
	}
	if o.MaxStep <= 0 {
		o.MaxStep = DefaultDecayMaxStep
	}
	if o.MaxStep > 1 {
		o.MaxStep = 1
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	if o.Limit <= 0 || o.Limit > DefaultMaintainLimit {
		o.Limit = DefaultMaintainLimit
	}
	return o
}

// DecayChange is one row whose importance moved (or would move, in a dry run).
type DecayChange struct {
	ID       string  `json:"id"`
	Before   float64 `json:"before"`
	After    float64 `json:"after"`
	Delta    float64 `json:"delta"`
	IdleDays float64 `json:"idle_days"`
	Capped   bool    `json:"capped,omitempty"`
	FloorHit bool    `json:"floor_hit,omitempty"`
}

// DecayReport is the outcome of one decay pass.
type DecayReport struct {
	Apply      bool          `json:"apply"`
	RatePerDay float64       `json:"rate_per_day"`
	Floor      float64       `json:"floor"`
	MaxStep    float64       `json:"max_step"`
	Scanned    int           `json:"scanned"`
	Changed    int           `json:"changed"`
	Skipped    int           `json:"skipped"`
	Changes    []DecayChange `json:"changes"`
}

// DecayBaseline is the start of the idle clock: the latest of creation, last
// decay and last use/access. A memory touched since the last pass starts a
// fresh idle period instead of being charged for time it was in use.
func DecayBaseline(createdAt time.Time, lastUsed, lastAccessed, lastDecay *time.Time) time.Time {
	base := createdAt
	later := func(t *time.Time) {
		if t != nil && t.After(base) {
			base = *t
		}
	}
	later(lastUsed)
	later(lastAccessed)
	later(lastDecay)
	return base
}

// DecayStep computes the decayed importance for one row. It is pure so the
// floor, cap and idempotence rules can be tested without a database.
func DecayStep(importance float64, base, now time.Time, ratePerDay, floor, maxStep float64) (after, delta, idleDays float64, capped, floorHit, changed bool) {
	opts := DecayOptions{RatePerDay: ratePerDay, Floor: floor, MaxStep: maxStep, Now: now}.normalized()
	if importance <= opts.Floor {
		return importance, 0, 0, false, false, false
	}
	idle := now.Sub(base)
	if idle <= 0 {
		return importance, 0, 0, false, false, false
	}
	idleDays = idle.Hours() / 24
	delta = idleDays * opts.RatePerDay
	if delta > opts.MaxStep {
		delta = opts.MaxStep
		capped = true
	}
	after = roundImportance(importance - delta)
	if after < opts.Floor {
		after = roundImportance(opts.Floor)
		if after < opts.Floor {
			after = opts.Floor
		}
		floorHit = true
	}
	delta = roundImportance(importance - after)
	if delta <= 0 {
		return importance, 0, idleDays, capped, floorHit, false
	}
	return after, delta, idleDays, capped, floorHit, true
}

type decayRow struct {
	ID           *recordID  `json:"id"`
	Status       string     `json:"status"`
	Pinned       bool       `json:"pinned"`
	Importance   float64    `json:"importance"`
	CreatedAt    time.Time  `json:"created_at"`
	LastUsedAt   *time.Time `json:"last_used_at"`
	LastAccessed *time.Time `json:"last_accessed_at"`
	LastDecayAt  *time.Time `json:"last_decay_at"`
	DeletedAt    *time.Time `json:"deleted_at"`
	Rev          int        `json:"rev"`
}

// Decay applies the time decay to adopted, unpinned memories. With Apply
// false it only reports what would change. last_decay_at is written with the
// new importance under the row's rev guard, so a concurrent update is skipped
// rather than overwritten and a repeated pass with the same Now is a no-op.
func (m *Memory) Decay(ctx context.Context, o DecayOptions) (DecayReport, error) {
	o = o.normalized()
	report := DecayReport{
		Apply:      o.Apply,
		RatePerDay: o.RatePerDay,
		Floor:      o.Floor,
		MaxStep:    o.MaxStep,
		Changes:    []DecayChange{},
	}
	rows, err := store.QueryMany[decayRow](ctx, m.store,
		`SELECT id, status, pinned, importance, created_at, last_used_at,
		        last_accessed_at, last_decay_at, deleted_at, rev
		 FROM memory
		 WHERE status = 'adopted' AND deleted_at IS NONE AND pinned = false
		 ORDER BY created_at ASC LIMIT $limit;`,
		map[string]any{"limit": o.Limit})
	if err != nil {
		return report, fmt.Errorf("查询可衰减记忆失败: %w", err)
	}
	report.Scanned = len(rows)
	for _, r := range rows {
		id := idString(r.ID)
		base := DecayBaseline(r.CreatedAt, r.LastUsedAt, r.LastAccessed, r.LastDecayAt)
		after, delta, idleDays, capped, floorHit, changed := DecayStep(r.Importance, base, o.Now, o.RatePerDay, o.Floor, o.MaxStep)
		if !changed {
			report.Skipped++
			continue
		}
		if o.Apply {
			updated, err := store.QueryMany[decayRow](ctx, m.store,
				`UPDATE type::record($id) SET importance = $importance, last_decay_at = $now, rev = rev + 1
				 WHERE rev = $rev AND status = 'adopted' AND deleted_at IS NONE RETURN AFTER;`,
				map[string]any{"id": recordRef(id), "importance": after, "now": o.Now, "rev": r.Rev})
			if err != nil {
				return report, fmt.Errorf("衰减 %s 失败: %w", id, err)
			}
			if len(updated) == 0 {
				report.Skipped++
				continue
			}
		}
		report.Changes = append(report.Changes, DecayChange{
			ID:       id,
			Before:   roundImportance(r.Importance),
			After:    after,
			Delta:    delta,
			IdleDays: math.Round(idleDays*100) / 100,
			Capped:   capped,
			FloorHit: floorHit,
		})
		report.Changed++
	}
	return report, nil
}

// ImportanceBucket is one histogram bin of the importance distribution.
type ImportanceBucket struct {
	Label string  `json:"label"`
	Min   float64 `json:"min"`
	Max   float64 `json:"max"`
	Count int     `json:"count"`
}

// ImportanceDistribution summarises the importance values of live memories.
type ImportanceDistribution struct {
	Count   int                `json:"count"`
	Min     float64            `json:"min"`
	Max     float64            `json:"max"`
	Avg     float64            `json:"avg"`
	Buckets []ImportanceBucket `json:"buckets"`
}

// ImportanceBuckets returns the fixed histogram bins: five equal steps over
// the [0, 1] importance range.
func ImportanceBuckets() []ImportanceBucket {
	return []ImportanceBucket{
		{Label: "[0,0.2)", Min: 0, Max: 0.2},
		{Label: "[0.2,0.4)", Min: 0.2, Max: 0.4},
		{Label: "[0.4,0.6)", Min: 0.4, Max: 0.6},
		{Label: "[0.6,0.8)", Min: 0.6, Max: 0.8},
		{Label: "[0.8,1.0]", Min: 0.8, Max: 1},
	}
}

// ComputeDistribution bins a slice of importance values. It is pure so the
// report shape can be tested without a database.
func ComputeDistribution(values []float64) ImportanceDistribution {
	d := ImportanceDistribution{Count: len(values), Buckets: ImportanceBuckets()}
	if len(values) == 0 {
		return d
	}
	d.Min, d.Max = values[0], values[0]
	sum := 0.0
	for _, v := range values {
		if v < d.Min {
			d.Min = v
		}
		if v > d.Max {
			d.Max = v
		}
		sum += v
		for i := range d.Buckets {
			b := &d.Buckets[i]
			last := i == len(d.Buckets)-1
			if v >= b.Min && (v < b.Max || (last && v <= b.Max)) {
				b.Count++
				break
			}
			if last && v > b.Max {
				b.Count++
				break
			}
		}
	}
	d.Min = roundImportance(d.Min)
	d.Max = roundImportance(d.Max)
	d.Avg = roundImportance(sum / float64(len(values)))
	return d
}

// ImportanceDistribution reads the importance of every live memory row.
func (m *Memory) ImportanceDistribution(ctx context.Context) (ImportanceDistribution, error) {
	rows, err := store.QueryMany[struct {
		Importance float64 `json:"importance"`
	}](ctx, m.store, `SELECT importance FROM memory WHERE deleted_at IS NONE;`, nil)
	if err != nil {
		return ImportanceDistribution{}, fmt.Errorf("统计 importance 分布失败: %w", err)
	}
	values := make([]float64, 0, len(rows))
	for _, r := range rows {
		values = append(values, r.Importance)
	}
	return ComputeDistribution(values), nil
}
