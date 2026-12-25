package store

import (
	"context"
	"fmt"
	"time"

	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

// CompressionCacheEntry is one compression_cache row (M2). The table is built
// by 0013 in M1 but no M1 code reads or writes it; the struct and methods are
// the signature reserve so M2 can wire them without another migration.
type CompressionCacheEntry struct {
	Key           string
	Scheme        string
	Kind          string
	Content       string
	Model         string
	PromptVersion string
	LimitRunes    int
	Focus         string
	PrevHash      string
	InputHash     string
	FilesCount    int
	TokensAfter   int
	Hits          int
	LastHitAt     *time.Time
	CreatedAt     time.Time
}

type compressionCacheRow struct {
	Key           string           `json:"key"`
	Scheme        string           `json:"scheme"`
	Kind          string           `json:"kind"`
	Content       string           `json:"content"`
	Model         string           `json:"model"`
	PromptVersion string           `json:"prompt_version"`
	LimitRunes    int              `json:"limit_runes"`
	Focus         *string          `json:"focus"`
	PrevHash      *string          `json:"prev_hash"`
	InputHash     string           `json:"input_hash"`
	FilesCount    int              `json:"files_count"`
	TokensAfter   int              `json:"tokens_after"`
	Hits          int              `json:"hits"`
	LastHitAt     *time.Time       `json:"last_hit_at"`
	CreatedAt     *time.Time       `json:"created_at"`
	ID            *models.RecordID `json:"id,omitempty"`
}

func (r compressionCacheRow) entry() CompressionCacheEntry {
	out := CompressionCacheEntry{
		Key:           r.Key,
		Scheme:        r.Scheme,
		Kind:          r.Kind,
		Content:       r.Content,
		Model:         r.Model,
		PromptVersion: r.PromptVersion,
		LimitRunes:    r.LimitRunes,
		InputHash:     r.InputHash,
		FilesCount:    r.FilesCount,
		TokensAfter:   r.TokensAfter,
		Hits:          r.Hits,
		LastHitAt:     r.LastHitAt,
	}
	if r.Focus != nil {
		out.Focus = *r.Focus
	}
	if r.PrevHash != nil {
		out.PrevHash = *r.PrevHash
	}
	if r.CreatedAt != nil {
		out.CreatedAt = *r.CreatedAt
	}
	return out
}

// GetCompressionCache looks up one entry by key. found=false is a normal miss.
// M2 only; no M1 caller.
func (s *Store) GetCompressionCache(ctx context.Context, key string) (CompressionCacheEntry, bool, error) {
	rows, err := list[compressionCacheRow](ctx, s.db, `
		SELECT id, key, scheme, kind, content, model, prompt_version, limit_runes, focus, prev_hash,
		       input_hash, files_count, tokens_after, hits, last_hit_at, created_at
		FROM compression_cache WHERE key = $key LIMIT 1;`,
		map[string]any{"key": key})
	if err != nil {
		return CompressionCacheEntry{}, false, fmt.Errorf("读取压缩缓存失败: %w", err)
	}
	if len(rows) == 0 {
		return CompressionCacheEntry{}, false, nil
	}
	return rows[0].entry(), true, nil
}

// PutCompressionCache stores one entry; a duplicate key keeps the existing
// row (the key is content-addressed, so the value is already identical).
// M2 only; no M1 caller.
func (s *Store) PutCompressionCache(ctx context.Context, e CompressionCacheEntry) error {
	query := `CREATE compression_cache SET key = $key, scheme = $scheme, kind = $kind, content = $content,
			model = $model, prompt_version = $promptVersion, limit_runes = $limitRunes,
			input_hash = $inputHash, files_count = $filesCount, tokens_after = $tokensAfter,
			created_at = time::now()`
	vars := map[string]any{
		"key": e.Key, "scheme": e.Scheme, "kind": e.Kind, "content": e.Content,
		"model": e.Model, "promptVersion": e.PromptVersion, "limitRunes": e.LimitRunes,
		"inputHash": e.InputHash, "filesCount": e.FilesCount, "tokensAfter": e.TokensAfter,
	}
	if e.Focus != "" {
		query += ", focus = $focus"
		vars["focus"] = e.Focus
	}
	if e.PrevHash != "" {
		query += ", prev_hash = $prevHash"
		vars["prevHash"] = e.PrevHash
	}
	query += ";"
	_, err := list[compressionCacheRow](ctx, s.db, query, vars)
	if err != nil {
		return fmt.Errorf("写入压缩缓存失败: %w", err)
	}
	return nil
}

// RecordCompressionCacheHit bumps hits and last_hit_at for a key. M2 only.
func (s *Store) RecordCompressionCacheHit(ctx context.Context, key string) error {
	_, err := list[compressionCacheRow](ctx, s.db, `
		UPDATE compression_cache SET hits += 1, last_hit_at = time::now() WHERE key = $key;`,
		map[string]any{"key": key})
	if err != nil {
		return fmt.Errorf("更新压缩缓存命中失败: %w", err)
	}
	return nil
}
