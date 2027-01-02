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

// TestGatewayUsageRollupAndMonth is the integration contract for the
// permanent daily rollup and monthly attribution read: expired raw rows fold
// into gateway_usage_daily in absolute sums, rerunning is idempotent, and a
// day with rollup rows never double-counts leftover raw rows.
//
//	SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test -run TestGatewayUsageRollupAndMonth ./internal/store
func TestGatewayUsageRollupAndMonth(t *testing.T) {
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

	tag := fmt.Sprintf("rollup-test-%d", time.Now().UnixNano())
	local := time.Now().In(time.Local)
	today := time.Date(local.Year(), local.Month(), local.Day(), 12, 0, 0, 0, time.Local)
	d1 := today.AddDate(0, 0, -40)
	d2 := today.AddDate(0, 0, -39)
	record := func(at time.Time, model, caller, feature, account string, prompt, completion, total, cached int) {
		t.Helper()
		if err := s.RecordGatewayUsage(ctx, GatewayUsage{
			CreatedAt: at, Endpoint: "/v1/messages", Vendor: tag, Model: model,
			Provider: "provider-" + account, Account: account, Caller: caller, Feature: feature,
			PromptTokens: prompt, CompletionTokens: completion, TotalTokens: total, CachedTokens: cached,
		}); err != nil {
			t.Fatalf("RecordGatewayUsage: %v", err)
		}
	}
	record(d1, "m1", "家里 Mac", "chat", "personal", 100, 20, 120, 60)
	record(d1.Add(time.Hour), "m1", "家里 Mac", "chat", "personal", 200, 30, 230, 100)
	record(d1.Add(2*time.Hour), "m2", "local", "triage", "company", 300, 40, 340, 0)
	record(d2, "m1", "家里 Mac", "chat", "personal", 50, 5, 55, 10)
	record(today, "m1", "办公室 Mac", "report", "company", 70, 7, 77, 0)

	cutoff := time.Now().Add(-GatewayUsageTTL)
	days, err := s.RollupGatewayUsage(ctx, cutoff)
	if err != nil {
		t.Fatalf("RollupGatewayUsage: %v", err)
	}
	if days < 2 {
		t.Fatalf("rolled days = %d, want at least 2", days)
	}

	// Raw rows for the rolled days are gone; today's row stays.
	raw, err := s.GatewayUsageSince(ctx, time.Now().Add(-60*24*time.Hour))
	if err != nil {
		t.Fatalf("GatewayUsageSince: %v", err)
	}
	var rawToday int
	for _, row := range raw {
		if row.Vendor != tag {
			continue
		}
		day := row.CreatedAt.In(time.Local).Format("2006-01-02")
		if day == d1.In(time.Local).Format("2006-01-02") || day == d2.In(time.Local).Format("2006-01-02") {
			t.Fatalf("expired raw row survived rollup: %+v", row)
		}
		rawToday++
		if row.Caller != "办公室 Mac" || row.Feature != "report" || row.Account != "company" || row.Provider != "provider-company" {
			t.Fatalf("recent row attribution lost: %+v", row)
		}
	}
	if rawToday != 1 {
		t.Fatalf("raw rows kept for tag = %d, want 1", rawToday)
	}

	// The rollup is idempotent: a second run (even after new old rows appear) keeps exact sums.
	monthStart := time.Date(d1.Year(), d1.Month(), d1.Day(), 0, 0, 0, 0, time.Local)
	monthEnd := monthStart.AddDate(0, 1, 0)
	sumFor := func(model, caller, feature string) (GatewayUsageAggregate, bool) {
		aggs, err := s.GatewayUsageMonth(ctx, monthStart, monthEnd)
		if err != nil {
			t.Fatalf("GatewayUsageMonth: %v", err)
		}
		for _, agg := range aggs {
			if agg.Vendor == tag && agg.Model == model && agg.Caller == caller && agg.Feature == feature {
				return agg, true
			}
		}
		return GatewayUsageAggregate{}, false
	}
	agg, ok := sumFor("m1", "家里 Mac", "chat")
	if !ok {
		t.Fatal("rolled-up day 1 group missing from month")
	}
	if agg.Requests != 2 || agg.PromptTokens != 300 || agg.CompletionTokens != 50 || agg.TotalTokens != 350 || agg.CachedTokens != 160 {
		t.Fatalf("day 1 group = %+v", agg)
	}
	if agg.Account != "personal" || agg.Provider != "provider-personal" {
		t.Fatalf("day 1 attribution = %+v", agg)
	}
	if _, ok := sumFor("m2", "local", "triage"); !ok {
		t.Fatal("day 1 company triage group missing from month")
	}
	if _, err := s.RollupGatewayUsage(ctx, cutoff); err != nil {
		t.Fatalf("second RollupGatewayUsage: %v", err)
	}
	agg2, _ := sumFor("m1", "家里 Mac", "chat")
	if agg2 != agg {
		t.Fatalf("rollup not idempotent: %+v then %+v", agg, agg2)
	}

	// A leftover raw row on a rolled-up day is ignored (crash window).
	record(d1.Add(3*time.Hour), "m-leftover", "家里 Mac", "chat", "personal", 999, 9, 1008, 0)
	if _, ok := sumFor("m-leftover", "家里 Mac", "chat"); ok {
		t.Fatal("raw row on a rolled-up day was double-counted")
	}

	// Recent month view serves today's raw row with attribution.
	todayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.Local)
	todayAggs, err := s.GatewayUsageMonth(ctx, todayStart, todayStart.AddDate(0, 0, 1))
	if err != nil {
		t.Fatalf("GatewayUsageMonth today: %v", err)
	}
	foundToday := false
	for _, agg := range todayAggs {
		if agg.Vendor == tag && agg.Model == "m1" && agg.Caller == "办公室 Mac" {
			foundToday = true
			if agg.Requests != 1 || agg.TotalTokens != 77 || agg.Feature != "report" || agg.Account != "company" {
				t.Fatalf("today group = %+v", agg)
			}
		}
	}
	if !foundToday {
		t.Fatal("today's raw row missing from month view")
	}
}
