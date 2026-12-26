package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// TestGatewayRouteEventRoundTripAndPrune is the integration contract for the
// gateway_route_event audit table and its 90-day retention queries.
//
//	SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test -run TestGatewayRouteEventRoundTripAndPrune ./internal/store
func TestGatewayRouteEventRoundTripAndPrune(t *testing.T) {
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

	tag := fmt.Sprintf("route-test-%d", time.Now().UnixNano())
	oldID := tag + "-old"
	recentID := tag + "-recent"
	nowID := tag + "-now"
	now := time.Now()

	if err := s.RecordGatewayRouteEvent(ctx, GatewayRouteEvent{
		CreatedAt: now.Add(-(GatewayRouteEventTTL + 24*time.Hour)),
		EventID:   oldID, Endpoint: "/v1/chat/completions", RequestedModel: "silphium",
		Intent: "code", IntentReason: "tools_present", Provider: "coding", Model: "m-old",
		Billing: "coding_plan", BillingClass: "coding_plan", SwitchKind: "initial",
	}); err != nil {
		t.Fatalf("RecordGatewayRouteEvent(old): %v", err)
	}
	if err := s.RecordGatewayRouteEvent(ctx, GatewayRouteEvent{
		CreatedAt: now.Add(-time.Hour), EventID: recentID, Endpoint: "/v1/messages",
		RequestedModel: "silphium", Intent: "chat", IntentReason: "default_chat",
		EstimatedTokens: 42, HasTools: true, Provider: "postpaid", Model: "m-recent",
		Billing: "postpaid", BillingClass: "postpaid", BillingFallback: true,
		Switched: true, SwitchKind: "coding_plan_fallback", PreviousProvider: "coding",
		PreviousModel: "m-coding", PreviousBillingClass: "coding_plan",
		Score: 1030, LatencyMs: 250, Status: 200, BreakdownJSON: `[{"factor":"billing:coding_plan"}]`,
		RejectedJSON: `[{"provider":"coding","reason":"unavailable:cooldown"}]`,
	}); err != nil {
		t.Fatalf("RecordGatewayRouteEvent(recent): %v", err)
	}
	// Zero CreatedAt should be stamped by the database.
	if err := s.RecordGatewayRouteEvent(ctx, GatewayRouteEvent{
		EventID: nowID, Endpoint: "/v1/responses", RequestedModel: "silphium",
		Intent: "chat", IntentReason: "default_chat", Provider: "postpaid", Model: "m-now",
		Billing: "postpaid", BillingClass: "postpaid", Switched: false,
		SwitchKind: "initial", Status: 500, UpstreamError: true,
	}); err != nil {
		t.Fatalf("RecordGatewayRouteEvent(now): %v", err)
	}

	sinceCutoff := now.Add(-GatewayRouteEventTTL)
	rows, err := s.GatewayRouteEventsSince(ctx, sinceCutoff)
	if err != nil {
		t.Fatalf("GatewayRouteEventsSince: %v", err)
	}
	var foundRecent, foundNow bool
	for _, row := range rows {
		switch row.EventID {
		case oldID:
			t.Fatalf("expired row returned by GatewayRouteEventsSince: %+v", row)
		case recentID:
			foundRecent = true
			if row.Endpoint != "/v1/messages" || row.Intent != "chat" || row.IntentReason != "default_chat" ||
				row.EstimatedTokens != 42 || !row.HasTools || row.Provider != "postpaid" || row.Model != "m-recent" ||
				row.BillingClass != "postpaid" || !row.BillingFallback || !row.Switched ||
				row.SwitchKind != "coding_plan_fallback" || row.PreviousProvider != "coding" ||
				row.PreviousModel != "m-coding" || row.PreviousBillingClass != "coding_plan" ||
				row.Score != 1030 || row.LatencyMs != 250 || row.Status != 200 ||
				row.BreakdownJSON == "" || row.RejectedJSON == "" {
				t.Fatalf("recent row = %+v", row)
			}
			if row.CreatedAt.IsZero() {
				t.Fatal("recent row has zero CreatedAt")
			}
		case nowID:
			foundNow = true
			if row.CreatedAt.IsZero() || time.Since(row.CreatedAt) > time.Minute {
				t.Fatalf("default-stamped row CreatedAt = %v", row.CreatedAt)
			}
			if row.Status != 500 || !row.UpstreamError {
				t.Fatalf("now row = %+v", row)
			}
		}
	}
	if !foundRecent || !foundNow {
		t.Fatalf("missing rows: recent=%v now=%v", foundRecent, foundNow)
	}

	if err := s.PruneGatewayRouteEvents(ctx, sinceCutoff); err != nil {
		t.Fatalf("PruneGatewayRouteEvents: %v", err)
	}
	all, err := s.GatewayRouteEventsSince(ctx, now.Add(-(GatewayRouteEventTTL + 7*24*time.Hour)))
	if err != nil {
		t.Fatalf("GatewayRouteEventsSince after prune: %v", err)
	}
	for _, row := range all {
		if row.EventID == oldID {
			t.Fatalf("expired row survived prune: %+v", row)
		}
	}
}
