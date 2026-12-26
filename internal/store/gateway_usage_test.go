package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// TestGatewayUsageRoundTripAndPrune is the integration contract for the
// gateway_usage history table and its 30-day retention queries.
//
//	SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test -run TestGatewayUsageRoundTripAndPrune ./internal/store
func TestGatewayUsageRoundTripAndPrune(t *testing.T) {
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

	tag := fmt.Sprintf("usage-test-%d", time.Now().UnixNano())
	oldVendor := tag + "-old"
	recentVendor := tag + "-recent"
	now := time.Now()

	if err := s.RecordGatewayUsage(ctx, GatewayUsage{
		CreatedAt: now.Add(-31 * 24 * time.Hour), Endpoint: "/v1/chat/completions",
		Vendor: oldVendor, Model: "m-old", PromptTokens: 11, CompletionTokens: 2, TotalTokens: 13, CachedTokens: 3,
	}); err != nil {
		t.Fatalf("RecordGatewayUsage(old): %v", err)
	}
	if err := s.RecordGatewayUsage(ctx, GatewayUsage{
		CreatedAt: now.Add(-time.Hour), Endpoint: "/v1/messages",
		Vendor: recentVendor, Model: "m-recent", PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120, CachedTokens: 60, CacheWriteTokens: 5,
	}); err != nil {
		t.Fatalf("RecordGatewayUsage(recent): %v", err)
	}
	// Zero CreatedAt should be stamped by the database.
	if err := s.RecordGatewayUsage(ctx, GatewayUsage{
		Endpoint: "/v1/chat/completions", Vendor: tag + "-now", Model: "m-now", PromptTokens: 7,
	}); err != nil {
		t.Fatalf("RecordGatewayUsage(now): %v", err)
	}

	sinceCutoff := now.Add(-GatewayUsageTTL)
	rows, err := s.GatewayUsageSince(ctx, sinceCutoff)
	if err != nil {
		t.Fatalf("GatewayUsageSince: %v", err)
	}
	var foundRecent, foundNow bool
	for _, row := range rows {
		switch row.Vendor {
		case oldVendor:
			t.Fatalf("expired row returned by GatewayUsageSince: %+v", row)
		case recentVendor:
			foundRecent = true
			if row.Endpoint != "/v1/messages" || row.Model != "m-recent" ||
				row.PromptTokens != 100 || row.CompletionTokens != 20 || row.TotalTokens != 120 ||
				row.CachedTokens != 60 || row.CacheWriteTokens != 5 {
				t.Fatalf("recent row = %+v", row)
			}
			if row.CreatedAt.IsZero() {
				t.Fatal("recent row has zero CreatedAt")
			}
		case tag + "-now":
			foundNow = true
			if row.CreatedAt.IsZero() || time.Since(row.CreatedAt) > time.Minute {
				t.Fatalf("default-stamped row CreatedAt = %v", row.CreatedAt)
			}
		}
	}
	if !foundRecent || !foundNow {
		t.Fatalf("missing rows: recent=%v now=%v", foundRecent, foundNow)
	}

	if err := s.PruneGatewayUsage(ctx, sinceCutoff); err != nil {
		t.Fatalf("PruneGatewayUsage: %v", err)
	}
	all, err := s.GatewayUsageSince(ctx, now.Add(-60*24*time.Hour))
	if err != nil {
		t.Fatalf("GatewayUsageSince after prune: %v", err)
	}
	for _, row := range all {
		if row.Vendor == oldVendor {
			t.Fatalf("expired row survived prune: %+v", row)
		}
	}
}
