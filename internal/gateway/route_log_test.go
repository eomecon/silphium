package gateway

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/router"
	"github.com/eomecon/silphium/internal/service"
	"github.com/eomecon/silphium/internal/store"
)

type fakeRouteEventStore struct {
	mu     sync.Mutex
	events []store.GatewayRouteEvent
	pruned []time.Time
}

func (f *fakeRouteEventStore) RecordGatewayRouteEvent(ctx context.Context, e store.GatewayRouteEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, e)
	return nil
}

func (f *fakeRouteEventStore) PruneGatewayRouteEvents(ctx context.Context, before time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pruned = append(f.pruned, before)
	return nil
}

func (f *fakeRouteEventStore) snapshot() []store.GatewayRouteEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]store.GatewayRouteEvent, len(f.events))
	copy(out, f.events)
	return out
}

func (f *fakeRouteEventStore) pruneCalls() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]time.Time, len(f.pruned))
	copy(out, f.pruned)
	return out
}

func routeDecision(provider, model, billing, class string, fallback bool) router.Decision {
	return router.Decision{
		Intent:          router.IntentChat,
		IntentReason:    "default_chat",
		Chosen:          router.Candidate{Provider: provider, Model: model, Billing: billing},
		Billing:         billing,
		BillingClass:    class,
		BillingFallback: fallback,
		Score:           1000,
		Breakdown:       []router.ScoreLine{{Factor: "billing:coding_plan", Points: 1000}},
		Rejected:        []router.Rejection{{Provider: "other", Model: "m", Reason: "billing_tier"}},
	}
}

func TestRouteRecorderSwitchKindsAndPersistence(t *testing.T) {
	rec := newRouteRecorder()
	fake := &fakeRouteEventStore{}
	rec.setStore(fake)

	code := service.BillingCodingPlan
	post := service.BillingPostpaid
	type step struct {
		decision        router.Decision
		wantKind        string
		wantSwitched    bool
		wantPrev        string
		wantPrevBilling string
	}
	steps := []step{
		{routeDecision("coding", "c1", code, code, false), "initial", false, "", ""},
		{routeDecision("coding", "c1", code, code, false), "none", false, "coding", code},
		{routeDecision("postpaid", "p1", post, post, true), "coding_plan_fallback", true, "coding", code},
		{routeDecision("postpaid", "p1", post, post, true), "none", false, "postpaid", post},
		{routeDecision("coding", "c1", code, code, false), "coding_plan_recovery", true, "postpaid", post},
		{routeDecision("coding", "c2", code, code, false), "model_switch", true, "coding", code},
		{routeDecision("postpaid", "p1", post, post, false), "billing_switch", true, "coding", code},
	}

	seenIDs := map[string]bool{}
	for i, st := range steps {
		ev := rec.begin("/v1/chat/completions", "silphium", st.decision)
		if ev == nil {
			t.Fatalf("step %d: event is nil", i)
		}
		if ev.SwitchKind != st.wantKind || ev.Switched != st.wantSwitched {
			t.Fatalf("step %d: switch = %q/%v, want %q/%v", i, ev.SwitchKind, ev.Switched, st.wantKind, st.wantSwitched)
		}
		if ev.PreviousProvider != st.wantPrev || ev.PreviousBillingClass != st.wantPrevBilling {
			t.Fatalf("step %d: previous = %q/%q, want %q/%q", i, ev.PreviousProvider, ev.PreviousBillingClass, st.wantPrev, st.wantPrevBilling)
		}
		if !strings.HasPrefix(ev.EventID, "re_") || len(ev.EventID) <= len("re_") {
			t.Fatalf("step %d: bad event id %q", i, ev.EventID)
		}
		if seenIDs[ev.EventID] {
			t.Fatalf("step %d: duplicate event id %q", i, ev.EventID)
		}
		seenIDs[ev.EventID] = true
		if ev.CreatedAt.IsZero() || ev.CreatedAt.Location() != time.UTC {
			t.Fatalf("step %d: created_at = %v, want UTC timestamp", i, ev.CreatedAt)
		}
		ev.Status = 200
		ev.LatencyMs = 12
		rec.publish(ev)
	}

	rows := fake.snapshot()
	if len(rows) != len(steps) {
		t.Fatalf("stored rows = %d, want %d", len(rows), len(steps))
	}
	for i, row := range rows {
		if row.EventID == "" || row.SwitchKind != steps[i].wantKind || row.Switched != steps[i].wantSwitched {
			t.Fatalf("row %d = %+v", i, row)
		}
		if row.BillingFallback != steps[i].decision.BillingFallback {
			t.Fatalf("row %d billing_fallback = %v, want %v", i, row.BillingFallback, steps[i].decision.BillingFallback)
		}
		if row.RequestedModel != "silphium" || row.Endpoint != "/v1/chat/completions" {
			t.Fatalf("row %d = %+v", i, row)
		}
		if !strings.Contains(row.BreakdownJSON, "billing:coding_plan") {
			t.Fatalf("row %d breakdown_json = %q", i, row.BreakdownJSON)
		}
		if !strings.Contains(row.RejectedJSON, "billing_tier") {
			t.Fatalf("row %d rejected_json = %q", i, row.RejectedJSON)
		}
		if row.CreatedAt.IsZero() || row.Status != 200 || row.LatencyMs != 12 {
			t.Fatalf("row %d = %+v", i, row)
		}
	}

	cutoff := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rec.prune(context.Background(), cutoff)
	if calls := fake.pruneCalls(); len(calls) != 1 || !calls[0].Equal(cutoff) {
		t.Fatalf("prune calls = %v, want [%v]", calls, cutoff)
	}
}

func TestRouteRecorderSkipsEmptyDetails(t *testing.T) {
	rec := newRouteRecorder()
	fake := &fakeRouteEventStore{}
	rec.setStore(fake)

	decision := router.Decision{
		Intent:       router.IntentCode,
		IntentReason: "tools_present",
		Chosen:       router.Candidate{Provider: "p", Model: "m", Billing: service.BillingPostpaid},
		Billing:      service.BillingPostpaid,
		BillingClass: service.BillingPostpaid,
	}
	ev := rec.begin("/v1/messages", "silphium", decision)
	if ev == nil {
		t.Fatal("event is nil")
	}
	ev.Status = 502
	ev.UpstreamError = true
	rec.publish(ev)

	rows := fake.snapshot()
	if len(rows) != 1 {
		t.Fatalf("stored rows = %d, want 1", len(rows))
	}
	if rows[0].BreakdownJSON != "" || rows[0].RejectedJSON != "" {
		t.Fatalf("empty details = %q/%q, want empty", rows[0].BreakdownJSON, rows[0].RejectedJSON)
	}
	if rows[0].Endpoint != "/v1/messages" || rows[0].Status != 502 || !rows[0].UpstreamError {
		t.Fatalf("row = %+v", rows[0])
	}
}

func TestSetRouteEventStorePrunesAndWiresRecorder(t *testing.T) {
	srv := &Server{routeLog: newRouteRecorder()}
	fake := &fakeRouteEventStore{}
	before := time.Now()
	if err := srv.SetRouteEventStore(context.Background(), fake); err != nil {
		t.Fatalf("SetRouteEventStore: %v", err)
	}
	calls := fake.pruneCalls()
	if len(calls) != 1 {
		t.Fatalf("prune calls = %d, want 1", len(calls))
	}
	wantBefore := before.Add(-store.GatewayRouteEventTTL)
	if d := calls[0].Sub(wantBefore); d < -time.Second || d > time.Second {
		t.Fatalf("pruned before = %v, want about %v", calls[0], wantBefore)
	}
	if srv.currentRouteEventStore() != fake {
		t.Fatal("currentRouteEventStore did not return attached store")
	}
	if err := srv.SetRouteEventStore(context.Background(), nil); err != nil {
		t.Fatalf("nil store: %v", err)
	}
	if srv.currentRouteEventStore() != fake {
		t.Fatal("nil SetRouteEventStore must keep existing store")
	}
	srv.pruneRouteEventHistory(context.Background())
	if calls := fake.pruneCalls(); len(calls) != 2 {
		t.Fatalf("prune calls after history prune = %d, want 2", len(calls))
	}

	noRecorder := &Server{}
	if err := noRecorder.SetRouteEventStore(context.Background(), fake); err == nil {
		t.Fatal("expected error when recorder is not initialized")
	}
}
