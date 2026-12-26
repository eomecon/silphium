package gateway

import (
	"context"
	"fmt"
	"time"

	"github.com/eomecon/silphium/internal/protocol"
	"github.com/eomecon/silphium/internal/store"
)

const (
	usagePersistTimeout = 2 * time.Second
	usagePruneInterval  = time.Hour
	usagePruneTimeout   = 5 * time.Second
)

// UsageStore persists per-request token usage. *store.Store implements it; the
// interface keeps the proxy testable without a live database.
type UsageStore interface {
	RecordGatewayUsage(ctx context.Context, u store.GatewayUsage) error
	GatewayUsageSince(ctx context.Context, since time.Time) ([]store.GatewayUsage, error)
	PruneGatewayUsage(ctx context.Context, before time.Time) error
}

// SetUsageStore enables 30-day usage history: old rows are pruned, recent rows
// seed the in-memory token totals, and new requests are persisted.
func (s *Server) SetUsageStore(ctx context.Context, us UsageStore) error {
	if us == nil {
		return nil
	}
	cutoff := time.Now().Add(-store.GatewayUsageTTL)
	if err := us.PruneGatewayUsage(ctx, cutoff); err != nil {
		return err
	}
	rows, err := us.GatewayUsageSince(ctx, cutoff)
	if err != nil {
		return err
	}
	for _, row := range rows {
		s.metrics.AddUsage(row.Vendor, row.Model, protocol.Usage{
			PromptTokens:     row.PromptTokens,
			CompletionTokens: row.CompletionTokens,
			TotalTokens:      row.TotalTokens,
			CachedTokens:     row.CachedTokens,
			CacheWriteTokens: row.CacheWriteTokens,
		})
	}
	s.usageMu.Lock()
	s.usageStore = us
	s.usageMu.Unlock()
	return nil
}

func (s *Server) currentUsageStore() UsageStore {
	s.usageMu.RLock()
	defer s.usageMu.RUnlock()
	return s.usageStore
}

func (s *Server) persistUsage(rec RequestRecord) {
	us := s.currentUsageStore()
	if us == nil || !hasUsage(rec.Usage) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), usagePersistTimeout)
	defer cancel()
	err := us.RecordGatewayUsage(ctx, store.GatewayUsage{
		Endpoint:         rec.Endpoint,
		Vendor:           rec.Vendor,
		Model:            rec.Model,
		PromptTokens:     rec.Usage.PromptTokens,
		CompletionTokens: rec.Usage.CompletionTokens,
		TotalTokens:      rec.Usage.TotalTokens,
		CachedTokens:     rec.Usage.CachedTokens,
		CacheWriteTokens: rec.Usage.CacheWriteTokens,
	})
	if err != nil {
		fmt.Printf("gateway: persist usage: %v\n", err)
	}
}

func (s *Server) pruneUsageHistory(ctx context.Context) {
	us := s.currentUsageStore()
	if us == nil {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, usagePruneTimeout)
	defer cancel()
	if err := us.PruneGatewayUsage(pctx, time.Now().Add(-store.GatewayUsageTTL)); err != nil {
		fmt.Printf("gateway: prune usage history: %v\n", err)
	}
}

func (s *Server) usageRetentionLoop(ctx context.Context) {
	ticker := time.NewTicker(usagePruneInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.pruneUsageHistory(ctx)
			s.pruneRouteEventHistory(ctx)
			s.pruneDebugHistory(ctx)
		}
	}
}
