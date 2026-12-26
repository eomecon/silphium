package gateway

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	routeFailureThreshold  = 2
	routeBaseCooldown      = 20 * time.Second
	routeRateLimitCooldown = 15 * time.Second
	routeAuthCooldown      = 2 * time.Minute
	routeMaxCooldown       = 5 * time.Minute
	routeLatencyAlphaNum   = 3
	routeLatencyAlphaDen   = 4
)

type routeHealthKey struct {
	Provider string
	Model    string
}

type routeHealthState struct {
	latency             time.Duration
	requests            int64
	failures            int64
	consecutiveFailures int
	cooldownUntil       time.Time
}

type routeHealthSnapshot struct {
	LatencyMs         int
	Unavailable       bool
	UnavailableReason string
}

// routeHealthTracker keeps per provider/model availability and latency so
// auto-routing avoids cooling-down candidates and prefers faster ones.
type routeHealthTracker struct {
	mu      sync.Mutex
	now     func() time.Time
	entries map[routeHealthKey]*routeHealthState
}

func newRouteHealthTracker() *routeHealthTracker {
	return &routeHealthTracker{
		now:     time.Now,
		entries: map[routeHealthKey]*routeHealthState{},
	}
}

func (t *routeHealthTracker) clock() time.Time {
	if t != nil && t.now != nil {
		return t.now()
	}
	return time.Now()
}

func (t *routeHealthTracker) Snapshot(provider, model string) routeHealthSnapshot {
	if t == nil {
		return routeHealthSnapshot{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.entries[routeHealthKey{Provider: provider, Model: model}]
	if state == nil {
		return routeHealthSnapshot{}
	}
	snap := routeHealthSnapshot{LatencyMs: durationMillis(state.latency)}
	if state.cooldownUntil.After(t.clock()) {
		snap.Unavailable = true
		snap.UnavailableReason = "cooldown"
	}
	return snap
}

func (t *routeHealthTracker) Reset() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.entries = map[routeHealthKey]*routeHealthState{}
	t.mu.Unlock()
}

func (t *routeHealthTracker) Record(provider, model string, status int, latency time.Duration, upstreamErr bool, retryAfter time.Duration) {
	if t == nil || provider == "" || model == "" {
		return
	}
	switch {
	case upstreamErr || status >= http.StatusInternalServerError ||
		status == http.StatusTooManyRequests || status == http.StatusUnauthorized ||
		status == http.StatusForbidden || status == http.StatusNotFound:
		t.recordFailure(provider, model, status, retryAfter)
	case status >= 200 && status < 500:
		t.recordSuccess(provider, model, latency)
	}
}

func (t *routeHealthTracker) recordSuccess(provider, model string, latency time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.entryLocked(provider, model)
	state.requests++
	state.consecutiveFailures = 0
	state.cooldownUntil = time.Time{}
	if latency > 0 {
		if state.latency == 0 {
			state.latency = latency
		} else {
			state.latency = (state.latency*routeLatencyAlphaNum + latency) / routeLatencyAlphaDen
		}
	}
}

func (t *routeHealthTracker) recordFailure(provider, model string, status int, retryAfter time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.entryLocked(provider, model)
	state.requests++
	state.failures++
	state.consecutiveFailures++

	now := t.clock()
	var cooldown time.Duration
	switch {
	case status == http.StatusTooManyRequests:
		cooldown = retryAfter
		if cooldown <= 0 {
			cooldown = routeRateLimitCooldown
		}
	case status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusNotFound:
		cooldown = routeAuthCooldown
	case state.consecutiveFailures >= routeFailureThreshold:
		exp := state.consecutiveFailures - routeFailureThreshold
		cooldown = routeBaseCooldown << exp
		if retryAfter > cooldown {
			cooldown = retryAfter
		}
	}
	if cooldown <= 0 {
		return
	}
	if cooldown > routeMaxCooldown {
		cooldown = routeMaxCooldown
	}
	state.cooldownUntil = now.Add(cooldown)
}

func (t *routeHealthTracker) entryLocked(provider, model string) *routeHealthState {
	key := routeHealthKey{Provider: provider, Model: model}
	state := t.entries[key]
	if state == nil {
		state = &routeHealthState{}
		t.entries[key] = state
	}
	return state
}

func durationMillis(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int((d + time.Millisecond/2) / time.Millisecond)
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds <= 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil {
		if d := when.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

func routeUnavailableErrorf(format string, args ...any) error {
	return &routeUnavailableError{message: fmt.Sprintf(format, args...)}
}

type routeUnavailableError struct {
	message string
}

func (e *routeUnavailableError) Error() string {
	return e.message
}
