package gateway

import (
	"net/http"
	"testing"
	"time"
)

func TestRouteHealthLatencyEWMAAndFailureThreshold(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	h := newRouteHealthTracker()
	h.now = func() time.Time { return now }

	h.Record("p", "m", http.StatusOK, 400*time.Millisecond, false, 0)
	if got := h.Snapshot("p", "m"); got.LatencyMs != 400 || got.Unavailable {
		t.Fatalf("snapshot after first success = %+v", got)
	}
	h.Record("p", "m", http.StatusOK, 200*time.Millisecond, false, 0)
	if got := h.Snapshot("p", "m").LatencyMs; got != 350 {
		t.Fatalf("ewma latency = %d, want 350", got)
	}

	// One generic failure is not enough to open the cooldown.
	h.Record("p", "m", http.StatusInternalServerError, 0, false, 0)
	if snap := h.Snapshot("p", "m"); snap.Unavailable {
		t.Fatalf("single failure should stay available: %+v", snap)
	}
	// The second consecutive failure opens a 20s cooldown.
	h.Record("p", "m", http.StatusBadGateway, 0, true, 0)
	if snap := h.Snapshot("p", "m"); !snap.Unavailable || snap.UnavailableReason != "cooldown" {
		t.Fatalf("second failure snapshot = %+v, want cooldown", snap)
	}
	if until := h.entries[routeHealthKey{"p", "m"}].cooldownUntil; !until.Equal(now.Add(20 * time.Second)) {
		t.Fatalf("cooldownUntil = %v, want %v", until, now.Add(20*time.Second))
	}

	// Cooldown expiry re-opens the candidate (half-open).
	now = now.Add(20 * time.Second)
	if snap := h.Snapshot("p", "m"); snap.Unavailable {
		t.Fatalf("expired cooldown still unavailable: %+v", snap)
	}
	// Success resets failure counters and cooldown.
	h.Record("p", "m", http.StatusOK, 100*time.Millisecond, false, 0)
	state := h.entries[routeHealthKey{"p", "m"}]
	if state.consecutiveFailures != 0 || !state.cooldownUntil.IsZero() {
		t.Fatalf("state after success = %+v, want reset failures/cooldown", state)
	}
	// A 400 is a request-level error, not a route failure.
	h.Record("p", "m", http.StatusInternalServerError, 0, false, 0)
	h.Record("p", "m", http.StatusBadRequest, 0, false, 0)
	h.Record("p", "m", http.StatusInternalServerError, 0, false, 0)
	if snap := h.Snapshot("p", "m"); snap.Unavailable {
		t.Fatalf("400 should reset consecutive failures: %+v", snap)
	}
}

func TestRouteHealthExponentialCooldownCapAndReset(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	h := newRouteHealthTracker()
	h.now = func() time.Time { return now }

	wantCooldowns := []time.Duration{
		0,
		20 * time.Second,
		40 * time.Second,
		80 * time.Second,
		160 * time.Second,
		300 * time.Second,
	}
	for i, want := range wantCooldowns {
		h.Record("p", "m", http.StatusInternalServerError, 0, false, 0)
		state := h.entries[routeHealthKey{"p", "m"}]
		if want == 0 {
			if !state.cooldownUntil.IsZero() {
				t.Fatalf("failure %d cooldown = %v, want none", i+1, state.cooldownUntil)
			}
			continue
		}
		if got := state.cooldownUntil.Sub(now); got != want {
			t.Fatalf("failure %d cooldown = %v, want %v", i+1, got, want)
		}
		now = state.cooldownUntil.Add(time.Second)
	}

	h.Reset()
	if snap := h.Snapshot("p", "m"); snap.Unavailable || snap.LatencyMs != 0 {
		t.Fatalf("snapshot after reset = %+v, want zero", snap)
	}
}

func TestRouteHealthStatusSpecificCooldowns(t *testing.T) {
	base := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name       string
		status     int
		retryAfter time.Duration
		want       time.Duration
	}{
		{name: "429 default", status: http.StatusTooManyRequests, want: 15 * time.Second},
		{name: "429 retry-after", status: http.StatusTooManyRequests, retryAfter: 45 * time.Second, want: 45 * time.Second},
		{name: "429 retry-after capped", status: http.StatusTooManyRequests, retryAfter: 10 * time.Minute, want: 5 * time.Minute},
		{name: "401", status: http.StatusUnauthorized, want: 2 * time.Minute},
		{name: "403", status: http.StatusForbidden, want: 2 * time.Minute},
		{name: "404", status: http.StatusNotFound, want: 2 * time.Minute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now := base
			h := newRouteHealthTracker()
			h.now = func() time.Time { return now }
			h.Record("p", "m", tc.status, 0, false, tc.retryAfter)
			until := h.entries[routeHealthKey{"p", "m"}].cooldownUntil
			if got := until.Sub(now); got != tc.want {
				t.Fatalf("cooldown = %v, want %v", got, tc.want)
			}
			now = until.Add(-time.Millisecond)
			if !h.Snapshot("p", "m").Unavailable {
				t.Fatal("expected unavailable before cooldown expiry")
			}
			now = until
			if h.Snapshot("p", "m").Unavailable {
				t.Fatal("expected available at cooldown expiry")
			}
		})
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		value string
		want  time.Duration
	}{
		{"30", 30 * time.Second},
		{"0", 0},
		{"-5", 0},
		{"", 0},
		{"garbage", 0},
		{now.Add(10 * time.Second).Format(http.TimeFormat), 10 * time.Second},
		{now.Add(-10 * time.Second).Format(http.TimeFormat), 0},
	}
	for _, tc := range cases {
		if got := parseRetryAfter(tc.value, now); got != tc.want {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", tc.value, got, tc.want)
		}
	}
}

func TestRouteHealthNilSafe(t *testing.T) {
	var h *routeHealthTracker
	h.Record("p", "m", 500, 0, false, 0)
	if snap := h.Snapshot("p", "m"); snap.Unavailable || snap.LatencyMs != 0 {
		t.Fatalf("nil tracker snapshot = %+v", snap)
	}
	h.Reset()
}
