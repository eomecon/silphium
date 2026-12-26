package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/protocol"
	"github.com/eomecon/silphium/internal/service"
	"github.com/eomecon/silphium/internal/store"
)

type fakeUsageStore struct {
	mu         sync.Mutex
	rows       []store.GatewayUsage
	pruneCalls []time.Time
	sinceCalls []time.Time
	recordErr  error
	pruneErr   error
	sinceErr   error
}

func (f *fakeUsageStore) RecordGatewayUsage(_ context.Context, u store.GatewayUsage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recordErr != nil {
		return f.recordErr
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = time.Now()
	}
	f.rows = append(f.rows, u)
	return nil
}

func (f *fakeUsageStore) GatewayUsageSince(_ context.Context, since time.Time) ([]store.GatewayUsage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sinceCalls = append(f.sinceCalls, since)
	if f.sinceErr != nil {
		return nil, f.sinceErr
	}
	var out []store.GatewayUsage
	for _, row := range f.rows {
		if !row.CreatedAt.Before(since) {
			out = append(out, row)
		}
	}
	return out, nil
}

func (f *fakeUsageStore) PruneGatewayUsage(_ context.Context, before time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pruneCalls = append(f.pruneCalls, before)
	if f.pruneErr != nil {
		return f.pruneErr
	}
	kept := f.rows[:0]
	for _, row := range f.rows {
		if !row.CreatedAt.Before(before) {
			kept = append(kept, row)
		}
	}
	f.rows = kept
	return nil
}

func (f *fakeUsageStore) snapshotRows() []store.GatewayUsage {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]store.GatewayUsage, len(f.rows))
	copy(out, f.rows)
	return out
}

func usageTestConfig() *service.GatewayConfig {
	return newProviderTestConfig(service.ProviderConfig{
		Name:    "provider",
		BaseURL: "https://api.example.com/v1",
		APIKey:  "test-key",
		APIType: "openai",
		Vendor:  "deepseek",
		Models:  []string{"deepseek-chat"},
	})
}

func TestSetUsageStorePrunesOldRowsAndSeedsMetrics(t *testing.T) {
	now := time.Now()
	us := &fakeUsageStore{rows: []store.GatewayUsage{
		{CreatedAt: now.Add(-31 * 24 * time.Hour), Vendor: "old", Model: "old-model", PromptTokens: 999},
		{CreatedAt: now.Add(-2 * 24 * time.Hour), Endpoint: "/v1/chat/completions", Vendor: "deepseek", Model: "deepseek-chat", PromptTokens: 100, CompletionTokens: 20, CachedTokens: 60},
		{CreatedAt: now.Add(-time.Hour), Endpoint: "/v1/messages", Vendor: "anthropic", Model: "claude-sonnet", PromptTokens: 50, CompletionTokens: 5, CachedTokens: 10, CacheWriteTokens: 4},
	}}
	srv := NewServer(usageTestConfig())
	if err := srv.SetUsageStore(context.Background(), us); err != nil {
		t.Fatalf("SetUsageStore: %v", err)
	}

	rows := us.snapshotRows()
	if len(rows) != 2 {
		t.Fatalf("rows after prune = %d, want 2: %+v", len(rows), rows)
	}
	if len(us.pruneCalls) != 1 || len(us.sinceCalls) != 1 {
		t.Fatalf("prune calls=%d since calls=%d, want 1/1", len(us.pruneCalls), len(us.sinceCalls))
	}
	cutoff := us.pruneCalls[0]
	wantCutoff := now.Add(-store.GatewayUsageTTL)
	if cutoff.Before(wantCutoff.Add(-time.Minute)) || cutoff.After(wantCutoff.Add(time.Minute)) {
		t.Fatalf("prune cutoff = %v, want ~%v", cutoff, wantCutoff)
	}
	if !us.sinceCalls[0].Equal(cutoff) {
		t.Fatalf("load cutoff = %v, want same as prune cutoff %v", us.sinceCalls[0], cutoff)
	}

	s := srv.metrics.Snapshot()
	if s.PromptTokens != 150 || s.CompletionTokens != 25 || s.CachedTokens != 70 || s.CacheWriteTokens != 4 {
		t.Fatalf("seeded totals = prompt:%d completion:%d cached:%d write:%d",
			s.PromptTokens, s.CompletionTokens, s.CachedTokens, s.CacheWriteTokens)
	}
	if s.CacheHitRate < 0.46 || s.CacheHitRate > 0.47 {
		t.Fatalf("seeded hit rate = %v, want 70/150", s.CacheHitRate)
	}
	if s.ByVendorModel["old/old-model"] != nil {
		t.Fatalf("expired row leaked into stats: %+v", s.ByVendorModel["old/old-model"])
	}
	ds := s.ByVendorModel["deepseek/deepseek-chat"]
	if ds == nil || ds.Requests != 1 || ds.PromptTokens != 100 || ds.CachedTokens != 60 {
		t.Fatalf("deepseek/deepseek-chat stats = %+v", ds)
	}
	claude := s.ByVendorModel["anthropic/claude-sonnet"]
	if claude == nil || claude.Requests != 1 || claude.PromptTokens != 50 || claude.CacheWriteTokens != 4 {
		t.Fatalf("anthropic/claude-sonnet stats = %+v", claude)
	}
}

func TestSetUsageStoreFailureDisablesPersistence(t *testing.T) {
	cases := []struct {
		name string
		us   *fakeUsageStore
	}{
		{name: "prune error", us: &fakeUsageStore{pruneErr: errors.New("prune failed")}},
		{name: "load error", us: &fakeUsageStore{sinceErr: errors.New("load failed")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := NewServer(usageTestConfig())
			if err := srv.SetUsageStore(context.Background(), tc.us); err == nil {
				t.Fatal("SetUsageStore succeeded, want error")
			}
			if srv.currentUsageStore() != nil {
				t.Fatal("usage store should stay disabled after error")
			}
			srv.persistUsage(RequestRecord{
				Endpoint: "/v1/chat/completions",
				Vendor:   "deepseek",
				Model:    "deepseek-chat",
				Usage:    protocolUsage(10, 2, 4),
			})
			if rows := tc.us.snapshotRows(); len(rows) != 0 {
				t.Fatalf("persisted rows = %+v, want none", rows)
			}
		})
	}
}

func protocolUsage(prompt, completion, cached int) protocol.Usage {
	return protocol.Usage{PromptTokens: prompt, CompletionTokens: completion, TotalTokens: prompt + completion, CachedTokens: cached}
}

func TestProxyPersistsUsageAndRestoresAfterRestart(t *testing.T) {
	us := &fakeUsageStore{}
	cfg := usageTestConfig()
	srv := NewServer(cfg)
	if err := srv.SetUsageStore(context.Background(), us); err != nil {
		t.Fatalf("SetUsageStore: %v", err)
	}
	srv.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		h := make(http.Header)
		h.Set("Content-Type", "application/json")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     h,
			Body:       io.NopCloser(strings.NewReader(`{"id":"x","object":"chat.completion","created":1,"model":"deepseek-chat","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"prompt_tokens_details":{"cached_tokens":60}}}`)),
			Request:    r,
		}, nil
	})}
	w := httptest.NewRecorder()
	srv.handleChatCompletions(w, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"deepseek-chat","messages":[{"role":"user","content":"hi"}]}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}

	rows := us.snapshotRows()
	if len(rows) != 1 {
		t.Fatalf("persisted rows = %d, want 1: %+v", len(rows), rows)
	}
	got := rows[0]
	if got.Endpoint != "/v1/chat/completions" || got.Vendor != "deepseek" || got.Model != "deepseek-chat" ||
		got.PromptTokens != 100 || got.CompletionTokens != 20 || got.TotalTokens != 120 || got.CachedTokens != 60 {
		t.Fatalf("persisted row = %+v", got)
	}
	if got.CreatedAt.IsZero() {
		t.Fatal("persisted row has zero CreatedAt")
	}

	// A fresh server rehydrates history from the same store.
	restarted := NewServer(cfg)
	if err := restarted.SetUsageStore(context.Background(), us); err != nil {
		t.Fatalf("SetUsageStore after restart: %v", err)
	}
	s := restarted.metrics.Snapshot()
	if s.PromptTokens != 100 || s.CompletionTokens != 20 || s.CachedTokens != 60 || s.CacheHitRate != 0.6 {
		t.Fatalf("restored totals = %+v", s)
	}
	if route := s.ByVendorModel["deepseek/deepseek-chat"]; route == nil || route.Requests != 1 || route.PromptTokens != 100 || route.CachedTokens != 60 {
		t.Fatalf("restored vendor/model = %+v", route)
	}
}

func TestPruneUsageHistoryUsesRetentionCutoff(t *testing.T) {
	us := &fakeUsageStore{}
	srv := NewServer(usageTestConfig())
	if err := srv.SetUsageStore(context.Background(), us); err != nil {
		t.Fatalf("SetUsageStore: %v", err)
	}
	before := time.Now()
	srv.pruneUsageHistory(context.Background())
	if len(us.pruneCalls) != 2 {
		t.Fatalf("prune calls = %d, want 2 (attach + manual)", len(us.pruneCalls))
	}
	cutoff := us.pruneCalls[1]
	want := before.Add(-store.GatewayUsageTTL)
	if cutoff.Before(want.Add(-time.Second)) || cutoff.After(want.Add(time.Second)) {
		t.Fatalf("prune cutoff = %v, want ~%v", cutoff, want)
	}
}

func TestPersistUsageSkipsRequestsWithoutUsage(t *testing.T) {
	us := &fakeUsageStore{}
	srv := NewServer(usageTestConfig())
	if err := srv.SetUsageStore(context.Background(), us); err != nil {
		t.Fatalf("SetUsageStore: %v", err)
	}
	srv.persistUsage(RequestRecord{Endpoint: "/v1/chat/completions", Vendor: "deepseek", Model: "deepseek-chat"})
	if rows := us.snapshotRows(); len(rows) != 0 {
		t.Fatalf("persisted rows = %+v, want none", rows)
	}
}
