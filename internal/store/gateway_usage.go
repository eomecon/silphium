package store

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/surrealdb/surrealdb.go/v2"
)

// GatewayUsageTTL is how long gateway token/cache usage rows are retained.
// Rows older than this are folded into the permanent gateway_usage_daily table
// before they are deleted.
const GatewayUsageTTL = 30 * 24 * time.Hour

// GatewayUsage is one persisted gateway request's token and cache accounting,
// with the source attribution recorded at request time: who called (Caller),
// for which feature, through which provider and which billing Account.
type GatewayUsage struct {
	CreatedAt        time.Time
	Endpoint         string
	Vendor           string
	Model            string
	Provider         string
	Account          string
	Caller           string
	Feature          string
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	CachedTokens     int
	CacheWriteTokens int
}

type gatewayUsageRow struct {
	CreatedAt        time.Time `json:"created_at"`
	Endpoint         string    `json:"endpoint"`
	Vendor           string    `json:"vendor"`
	Model            string    `json:"model"`
	Provider         string    `json:"provider"`
	Account          string    `json:"account"`
	Caller           string    `json:"caller"`
	Feature          string    `json:"feature"`
	PromptTokens     int       `json:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens"`
	TotalTokens      int       `json:"total_tokens"`
	CachedTokens     int       `json:"cached_tokens"`
	CacheWriteTokens int       `json:"cache_write_tokens"`
}

// GatewayUsageAggregate is one (Day × attribution dimensions) group of
// gateway usage summed over its requests. Day is a local-time YYYY-MM-DD.
type GatewayUsageAggregate struct {
	Day              string `json:"day,omitempty"`
	Account          string `json:"account"`
	Provider         string `json:"provider"`
	Vendor           string `json:"vendor"`
	Model            string `json:"model"`
	Caller           string `json:"caller"`
	Feature          string `json:"feature"`
	Requests         int    `json:"requests"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	TotalTokens      int    `json:"total_tokens"`
	CachedTokens     int    `json:"cached_tokens"`
	CacheWriteTokens int    `json:"cache_write_tokens"`
}

// RecordGatewayUsage appends one usage row. A zero CreatedAt lets the database
// stamp time::now().
func (s *Store) RecordGatewayUsage(ctx context.Context, u GatewayUsage) error {
	query := `CREATE gateway_usage SET endpoint = $endpoint, vendor = $vendor, model = $model,
		provider = $provider, account = $account, caller = $caller, feature = $feature,
		prompt_tokens = $promptTokens, completion_tokens = $completionTokens,
		total_tokens = $totalTokens, cached_tokens = $cachedTokens,
		cache_write_tokens = $cacheWriteTokens`
	vars := map[string]any{
		"endpoint":         u.Endpoint,
		"vendor":           u.Vendor,
		"model":            u.Model,
		"provider":         u.Provider,
		"account":          u.Account,
		"caller":           u.Caller,
		"feature":          u.Feature,
		"promptTokens":     u.PromptTokens,
		"completionTokens": u.CompletionTokens,
		"totalTokens":      u.TotalTokens,
		"cachedTokens":     u.CachedTokens,
		"cacheWriteTokens": u.CacheWriteTokens,
	}
	if u.CreatedAt.IsZero() {
		query += ", created_at = time::now();"
	} else {
		query += ", created_at = $createdAt;"
		vars["createdAt"] = u.CreatedAt
	}
	if _, err := list[gatewayUsageRow](ctx, s.db, query, vars); err != nil {
		return fmt.Errorf("写入 gateway_usage 失败: %w", err)
	}
	return nil
}

// GatewayUsageSince returns usage rows at or after since in chronological order.
func (s *Store) GatewayUsageSince(ctx context.Context, since time.Time) ([]GatewayUsage, error) {
	rows, err := list[gatewayUsageRow](ctx, s.db, `
		SELECT created_at, endpoint, vendor, model, provider, account, caller, feature,
		       prompt_tokens, completion_tokens, total_tokens, cached_tokens, cache_write_tokens
		FROM gateway_usage WHERE created_at >= $since ORDER BY created_at ASC;`,
		map[string]any{"since": since})
	if err != nil {
		return nil, fmt.Errorf("读取 gateway_usage 失败: %w", err)
	}
	out := make([]GatewayUsage, 0, len(rows))
	for _, row := range rows {
		out = append(out, GatewayUsage(row))
	}
	return out, nil
}

// PruneGatewayUsage deletes rows created before before.
func (s *Store) PruneGatewayUsage(ctx context.Context, before time.Time) error {
	if _, err := list[gatewayUsageRow](ctx, s.db, `
		DELETE gateway_usage WHERE created_at < $before;`,
		map[string]any{"before": before}); err != nil {
		return fmt.Errorf("清理 gateway_usage 失败: %w", err)
	}
	return nil
}

// usageDayKey formats t as a local-time YYYY-MM-DD day key.
func usageDayKey(t time.Time) string {
	return t.In(time.Local).Format("2006-01-02")
}

// usageDayBounds returns the [start, end) instants of a local-time day key.
func usageDayBounds(day string) (time.Time, time.Time, error) {
	start, err := time.ParseInLocation("2006-01-02", day, time.Local)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("日期 %q 无效: %w", day, err)
	}
	return start, start.AddDate(0, 0, 1), nil
}

type usageAggKey struct {
	account, provider, vendor, model, caller, feature string
}

func addGatewayUsage(agg *GatewayUsageAggregate, row gatewayUsageRow) {
	agg.Requests++
	agg.PromptTokens += row.PromptTokens
	agg.CompletionTokens += row.CompletionTokens
	agg.TotalTokens += row.TotalTokens
	agg.CachedTokens += row.CachedTokens
	agg.CacheWriteTokens += row.CacheWriteTokens
}

// RollupGatewayUsage folds raw gateway_usage rows older than the local day
// that contains cutoff into the permanent gateway_usage_daily table, one day
// at a time: replace that day's rollup rows with absolute sums, then delete
// that day's raw rows — all in one transaction. Rewriting absolute sums makes
// a rerun after an interrupted pass idempotent. Returns the number of days
// rolled up.
func (s *Store) RollupGatewayUsage(ctx context.Context, cutoff time.Time) (int, error) {
	local := cutoff.In(time.Local)
	before := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.Local)
	rows, err := list[gatewayUsageRow](ctx, s.db, `
		SELECT created_at, endpoint, vendor, model, provider, account, caller, feature,
		       prompt_tokens, completion_tokens, total_tokens, cached_tokens, cache_write_tokens
		FROM gateway_usage WHERE created_at < $cutoff;`,
		map[string]any{"cutoff": before})
	if err != nil {
		return 0, fmt.Errorf("读取待汇总 gateway_usage 失败: %w", err)
	}
	byDay := map[string]map[usageAggKey]*GatewayUsageAggregate{}
	for _, row := range rows {
		day := usageDayKey(row.CreatedAt)
		groups := byDay[day]
		if groups == nil {
			groups = map[usageAggKey]*GatewayUsageAggregate{}
			byDay[day] = groups
		}
		key := usageAggKey{row.Account, row.Provider, row.Vendor, row.Model, row.Caller, row.Feature}
		agg := groups[key]
		if agg == nil {
			agg = &GatewayUsageAggregate{
				Day: day, Account: row.Account, Provider: row.Provider, Vendor: row.Vendor,
				Model: row.Model, Caller: row.Caller, Feature: row.Feature,
			}
			groups[key] = agg
		}
		addGatewayUsage(agg, row)
	}
	days := make([]string, 0, len(byDay))
	for day := range byDay {
		days = append(days, day)
	}
	sort.Strings(days)
	for _, day := range days {
		start, end, err := usageDayBounds(day)
		if err != nil {
			return 0, err
		}
		groups := byDay[day]
		aggRows := make([]map[string]any, 0, len(groups))
		for _, agg := range groups {
			aggRows = append(aggRows, map[string]any{
				"account": agg.Account, "provider": agg.Provider, "vendor": agg.Vendor,
				"model": agg.Model, "caller": agg.Caller, "feature": agg.Feature,
				"requests": agg.Requests, "prompt_tokens": agg.PromptTokens,
				"completion_tokens": agg.CompletionTokens, "total_tokens": agg.TotalTokens,
				"cached_tokens": agg.CachedTokens, "cache_write_tokens": agg.CacheWriteTokens,
			})
		}
		vars := map[string]any{"day": day, "start": start, "end": end, "rows": aggRows}
		queries := []surrealdb.QueryStmt{
			{SQL: `BEGIN TRANSACTION`, Vars: vars},
			{SQL: `DELETE gateway_usage_daily WHERE day = $day;`, Vars: vars},
			{SQL: `FOR $r IN $rows { CREATE gateway_usage_daily SET day = $day, account = $r.account, provider = $r.provider, vendor = $r.vendor, model = $r.model, caller = $r.caller, feature = $r.feature, requests = $r.requests, prompt_tokens = $r.prompt_tokens, completion_tokens = $r.completion_tokens, total_tokens = $r.total_tokens, cached_tokens = $r.cached_tokens, cache_write_tokens = $r.cache_write_tokens, updated_at = time::now(); }`, Vars: vars},
			{SQL: `DELETE gateway_usage WHERE created_at >= $start AND created_at < $end;`, Vars: vars},
			{SQL: `COMMIT TRANSACTION`, Vars: vars},
		}
		if err := QueryRaw(ctx, s, &queries); err != nil {
			return 0, fmt.Errorf("汇总 %s 的 gateway_usage 失败: %w", day, err)
		}
		if err := txFailure(queries); err != nil {
			return 0, fmt.Errorf("汇总 %s 的 gateway_usage 失败: %w", day, err)
		}
	}
	return len(days), nil
}

// GatewayUsageMonth returns usage for [start, end) grouped by local day and
// attribution dimensions. A day that already has rollup rows in
// gateway_usage_daily is taken from the rollup only; raw rows for that day are
// ignored, so a day is never counted twice.
func (s *Store) GatewayUsageMonth(ctx context.Context, start, end time.Time) ([]GatewayUsageAggregate, error) {
	fromDay := usageDayKey(start)
	toDay := usageDayKey(end)
	daily, err := list[gatewayUsageAggregateRow](ctx, s.db, `
		SELECT day, account, provider, vendor, model, caller, feature, requests,
		       prompt_tokens, completion_tokens, total_tokens, cached_tokens, cache_write_tokens
		FROM gateway_usage_daily WHERE day >= $fromDay AND day < $toDay;`,
		map[string]any{"fromDay": fromDay, "toDay": toDay})
	if err != nil {
		return nil, fmt.Errorf("读取 gateway_usage_daily 失败: %w", err)
	}
	covered := make(map[string]bool, len(daily))
	out := make([]GatewayUsageAggregate, 0, len(daily))
	for _, row := range daily {
		covered[row.Day] = true
		out = append(out, GatewayUsageAggregate(row))
	}

	raw, err := list[gatewayUsageRow](ctx, s.db, `
		SELECT created_at, endpoint, vendor, model, provider, account, caller, feature,
		       prompt_tokens, completion_tokens, total_tokens, cached_tokens, cache_write_tokens
		FROM gateway_usage WHERE created_at >= $start AND created_at < $end;`,
		map[string]any{"start": start, "end": end})
	if err != nil {
		return nil, fmt.Errorf("读取 gateway_usage 失败: %w", err)
	}
	groups := map[usageAggKey]*GatewayUsageAggregate{}
	order := make([]usageAggKey, 0)
	for _, row := range raw {
		day := usageDayKey(row.CreatedAt)
		if covered[day] {
			continue
		}
		key := usageAggKey{row.Account, row.Provider, row.Vendor, row.Model, row.Caller, row.Feature}
		agg := groups[key]
		if agg == nil {
			agg = &GatewayUsageAggregate{
				Account: row.Account, Provider: row.Provider, Vendor: row.Vendor,
				Model: row.Model, Caller: row.Caller, Feature: row.Feature,
			}
			groups[key] = agg
			order = append(order, key)
		}
		addGatewayUsage(agg, row)
	}
	for _, key := range order {
		out = append(out, *groups[key])
	}
	return out, nil
}

type gatewayUsageAggregateRow struct {
	Day              string `json:"day"`
	Account          string `json:"account"`
	Provider         string `json:"provider"`
	Vendor           string `json:"vendor"`
	Model            string `json:"model"`
	Caller           string `json:"caller"`
	Feature          string `json:"feature"`
	Requests         int    `json:"requests"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	TotalTokens      int    `json:"total_tokens"`
	CachedTokens     int    `json:"cached_tokens"`
	CacheWriteTokens int    `json:"cache_write_tokens"`
}
