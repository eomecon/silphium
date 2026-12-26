package store

import (
	"context"
	"fmt"
	"time"
)

// GatewayUsageTTL is how long gateway token/cache usage rows are retained.
const GatewayUsageTTL = 30 * 24 * time.Hour

// GatewayUsage is one persisted gateway request's token and cache accounting.
type GatewayUsage struct {
	CreatedAt        time.Time
	Endpoint         string
	Vendor           string
	Model            string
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
	PromptTokens     int       `json:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens"`
	TotalTokens      int       `json:"total_tokens"`
	CachedTokens     int       `json:"cached_tokens"`
	CacheWriteTokens int       `json:"cache_write_tokens"`
}

// RecordGatewayUsage appends one usage row. A zero CreatedAt lets the database
// stamp time::now().
func (s *Store) RecordGatewayUsage(ctx context.Context, u GatewayUsage) error {
	query := `CREATE gateway_usage SET endpoint = $endpoint, vendor = $vendor, model = $model,
		prompt_tokens = $promptTokens, completion_tokens = $completionTokens,
		total_tokens = $totalTokens, cached_tokens = $cachedTokens,
		cache_write_tokens = $cacheWriteTokens`
	vars := map[string]any{
		"endpoint":         u.Endpoint,
		"vendor":           u.Vendor,
		"model":            u.Model,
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
		SELECT created_at, endpoint, vendor, model, prompt_tokens, completion_tokens,
		       total_tokens, cached_tokens, cache_write_tokens
		FROM gateway_usage WHERE created_at >= $since ORDER BY created_at ASC;`,
		map[string]any{"since": since})
	if err != nil {
		return nil, fmt.Errorf("读取 gateway_usage 失败: %w", err)
	}
	out := make([]GatewayUsage, 0, len(rows))
	for _, row := range rows {
		out = append(out, GatewayUsage{
			CreatedAt:        row.CreatedAt,
			Endpoint:         row.Endpoint,
			Vendor:           row.Vendor,
			Model:            row.Model,
			PromptTokens:     row.PromptTokens,
			CompletionTokens: row.CompletionTokens,
			TotalTokens:      row.TotalTokens,
			CachedTokens:     row.CachedTokens,
			CacheWriteTokens: row.CacheWriteTokens,
		})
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
