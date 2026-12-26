package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/service"
)

func TestAutoRouteCooldownFallsBackToPostpaidAndRecoversWithLogs(t *testing.T) {
	var codingCalls atomic.Int32
	codingUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if codingCalls.Add(1) == 1 {
			w.Header().Set("Retry-After", "30")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate limited"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer codingUp.Close()

	var postpaidCalls atomic.Int32
	postpaidUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		postpaidCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer postpaidUp.Close()

	cfg := newProviderTestConfig(
		service.ProviderConfig{
			Name:    "coding",
			BaseURL: codingUp.URL + "/v1",
			Models:  []string{"coding-chat"},
			Billing: service.BillingCodingPlan,
			ModelMeta: map[string]service.ModelMetadata{
				"coding-chat": {Capabilities: []string{service.CapabilityChat}},
			},
		},
		service.ProviderConfig{
			Name:    "postpaid",
			BaseURL: postpaidUp.URL + "/v1",
			Models:  []string{"postpaid-chat"},
			Billing: service.BillingPostpaid,
			ModelMeta: map[string]service.ModelMetadata{
				"postpaid-chat": {Capabilities: []string{service.CapabilityChat}},
			},
		},
	)
	cfg.AutoRoute = true
	srv := NewServer(cfg)
	fakeStore := &fakeRouteEventStore{}
	if err := srv.SetRouteEventStore(context.Background(), fakeStore); err != nil {
		t.Fatalf("SetRouteEventStore: %v", err)
	}

	now := time.Now()
	srv.routeHealth.now = func() time.Time { return now }

	// 1. Coding plan is healthy: chosen and gets 429 with Retry-After 30s.
	if w := postChat(srv, "silphium"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("first status = %d, want 429; body=%s", w.Code, w.Body.String())
	}
	// 2. Coding plan is cooling down: fall back to postpaid.
	if w := postChat(srv, "silphium"); w.Code != http.StatusOK {
		t.Fatalf("fallback status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if got := codingCalls.Load(); got != 1 {
		t.Fatalf("coding calls while cooling down = %d, want 1", got)
	}
	if got := postpaidCalls.Load(); got != 1 {
		t.Fatalf("postpaid calls = %d, want 1", got)
	}
	// 3. Cooldown expires: coding plan recovers and is preferred again.
	now = now.Add(31 * time.Second)
	if w := postChat(srv, "silphium"); w.Code != http.StatusOK {
		t.Fatalf("recovery status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if got := codingCalls.Load(); got != 2 {
		t.Fatalf("coding calls after cooldown = %d, want 2", got)
	}
	if got := postpaidCalls.Load(); got != 1 {
		t.Fatalf("postpaid calls after recovery = %d, want 1", got)
	}

	rows := fakeStore.snapshot()
	if len(rows) != 3 {
		t.Fatalf("stored route events = %d, want 3", len(rows))
	}
	if rows[0].SwitchKind != "initial" || rows[0].Provider != "coding" || rows[0].Status != 429 {
		t.Fatalf("event[0] = %+v", rows[0])
	}
	if rows[1].SwitchKind != "coding_plan_fallback" || !rows[1].Switched ||
		rows[1].Provider != "postpaid" || !rows[1].BillingFallback ||
		rows[1].PreviousProvider != "coding" || rows[1].PreviousBillingClass != service.BillingCodingPlan ||
		rows[1].Status != 200 {
		t.Fatalf("event[1] = %+v", rows[1])
	}
	if rows[2].SwitchKind != "coding_plan_recovery" || !rows[2].Switched ||
		rows[2].Provider != "coding" || rows[2].BillingFallback ||
		rows[2].PreviousProvider != "postpaid" || rows[2].PreviousBillingClass != service.BillingPostpaid ||
		rows[2].Status != 200 {
		t.Fatalf("event[2] = %+v", rows[2])
	}
	if rows[0].EventID == "" || rows[0].EventID == rows[1].EventID || rows[1].EventID == rows[2].EventID {
		t.Fatalf("event ids are not unique/valid: %+v", rows)
	}
	for i, row := range rows {
		if row.CreatedAt.IsZero() {
			t.Fatalf("row %d missing created_at", i)
		}
		if row.RejectedJSON == "" {
			t.Fatalf("row %d missing rejected_json", i)
		}
	}
	if !strings.Contains(rows[1].RejectedJSON, "unavailable:cooldown") {
		t.Fatalf("fallback rejected_json = %q, want unavailable:cooldown", rows[1].RejectedJSON)
	}
}

func TestAutoRouteAllUnavailableReturns503WithoutDefaultFallback(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"bad key"}`))
	}))
	defer up.Close()

	cfg := newProviderTestConfig(service.ProviderConfig{
		Name:    "coding",
		BaseURL: up.URL + "/v1",
		Models:  []string{"coding-chat"},
		Billing: service.BillingCodingPlan,
		ModelMeta: map[string]service.ModelMetadata{
			"coding-chat": {Capabilities: []string{service.CapabilityChat}},
		},
	})
	cfg.AutoRoute = true
	cfg.DefaultModel = "coding-chat"
	srv := NewServer(cfg)

	if w := postChat(srv, "silphium"); w.Code != http.StatusUnauthorized {
		t.Fatalf("first status = %d, want 401; body=%s", w.Code, w.Body.String())
	}
	w := postChat(srv, "silphium")
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("second status = %d, want 503; body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "unavailable:cooldown") {
		t.Fatalf("503 body should explain cooldown: %s", w.Body.String())
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1 (no fallback to default_model)", got)
	}
}

func TestAutoRoutePrefersLowerLatencyCandidate(t *testing.T) {
	slowUp, gotSlow := captureUpstream()
	defer slowUp.Close()
	fastUp, gotFast := captureUpstream()
	defer fastUp.Close()

	cfg := newProviderTestConfig(
		service.ProviderConfig{
			Name:    "slow",
			BaseURL: slowUp.URL + "/v1",
			Models:  []string{"slow-chat"},
			Billing: service.BillingCodingPlan,
			ModelMeta: map[string]service.ModelMetadata{
				"slow-chat": {Capabilities: []string{service.CapabilityChat}, Quality: 3},
			},
		},
		service.ProviderConfig{
			Name:    "fast",
			BaseURL: fastUp.URL + "/v1",
			Models:  []string{"fast-chat"},
			Billing: service.BillingCodingPlan,
			ModelMeta: map[string]service.ModelMetadata{
				"fast-chat": {Capabilities: []string{service.CapabilityChat}, Quality: 3},
			},
		},
	)
	cfg.AutoRoute = true
	srv := NewServer(cfg)
	srv.routeHealth.Record("slow", "slow-chat", http.StatusOK, 2*time.Second, false, 0)
	srv.routeHealth.Record("fast", "fast-chat", http.StatusOK, 20*time.Millisecond, false, 0)

	if w := postChat(srv, "silphium"); w.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	if reqs := gotSlow(); len(reqs) != 0 {
		t.Fatalf("slow upstream got requests: %+v", reqs)
	}
	if reqs := gotFast(); len(reqs) != 1 {
		t.Fatalf("fast upstream requests = %d, want 1", len(reqs))
	}
}
