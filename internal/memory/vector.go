package memory

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
)

const (
	// vectorScanLimit bounds how many adopted rows one recall compares in Go. A
	// single-user store sits far below this; the cap keeps a pathological table
	// from turning recall into a full export.
	vectorScanLimit = 2000
	// embedBatchSize bounds one backfill request, and vectorBackfillLimit
	// bounds how many missing rows one recall embeds: enabling an embedder on a
	// large history spreads the catch-up over recalls instead of turning the
	// first query into a thousand-row upload.
	embedBatchSize      = 64
	vectorBackfillLimit = 256

	// defaultMinVectorSimilarity filters loose neighbours. Cosine similarity is
	// not comparable across models, so the default is deliberately
	// conservative and can be tuned from the embedding config.
	defaultMinVectorSimilarity = 0.30
	// embedWriteTimeout bounds the inline embedding done when a memory is
	// written; failing or slow endpoints must not block the write for long.
	embedWriteTimeout = 10 * time.Second
	// embedFailCooldown is how long recall skips the vector route after an
	// embedder error, so a dead endpoint does not add a timeout to every query.
	embedFailCooldown = 30 * time.Second
)

var (
	errEmbedderDisabled = errors.New("embedder 未配置")
	errEmbedderCooling  = errors.New("embedding 端点暂时不可用")
)

// Option configures a Memory at construction.
type Option func(*Memory)

// WithEmbedder enables the semantic recall route. A nil embedder (or an empty
// Model) keeps memory on pure BM25.
func WithEmbedder(e Embedder) Option {
	return func(m *Memory) { m.embedder = e }
}

// WithVectorMinSimilarity overrides the cosine threshold below which a row is
// not considered a semantic hit.
func WithVectorMinSimilarity(v float64) Option {
	return func(m *Memory) { m.minVectorSimilarity = v }
}

// vectorHit is one semantic candidate: the row and its cosine similarity.
type vectorHit struct {
	Item  core.Item
	Score float64
}

func embeddingModelOf(model *string) string {
	if model == nil {
		return ""
	}
	return strings.TrimSpace(*model)
}

// vectorEnabled reports whether Recall will attempt the semantic route.
func (m *Memory) vectorEnabled() bool {
	return m != nil && m.embedder != nil && strings.TrimSpace(m.embedder.Model()) != ""
}

// embed calls the configured embedder, tripping a short circuit breaker on
// failure so the next recall degrades to BM25 immediately instead of waiting
// for the same timeout again.
func (m *Memory) embed(ctx context.Context, texts []string) ([][]float32, error) {
	if m == nil || m.embedder == nil || strings.TrimSpace(m.embedder.Model()) == "" {
		return nil, errEmbedderDisabled
	}
	m.embedMu.Lock()
	cooling := time.Now().Before(m.embedFailUntil)
	m.embedMu.Unlock()
	if cooling {
		return nil, errEmbedderCooling
	}
	vecs, err := m.embedder.Embed(ctx, texts)
	if err == nil && len(vecs) != len(texts) {
		err = fmt.Errorf("embedding 返回 %d 条，期望 %d 条", len(vecs), len(texts))
	}
	if err != nil {
		m.embedMu.Lock()
		m.embedFailUntil = time.Now().Add(embedFailCooldown)
		m.embedMu.Unlock()
		return nil, err
	}
	return vecs, nil
}

// storeEmbedding persists one derived vector. It deliberately leaves rev alone:
// rev guards governance edits, and the vector is a rebuildable cache.
func (m *Memory) storeEmbedding(ctx context.Context, id string, vec []float64, model string) {
	_, _ = store.QueryMany[row](ctx, m.store,
		`UPDATE type::record($id) SET embedding = $vec, embedding_model = $model;`,
		map[string]any{"id": recordRef(id), "vec": vec, "model": model})
}

// embedContent computes and stores the vector for one memory. Best-effort: a
// failed embedding never fails the memory write, and recall backfills later.
func (m *Memory) embedContent(ctx context.Context, id, content string) {
	if m == nil || id == "" {
		return
	}
	embedCtx, cancel := context.WithTimeout(ctx, embedWriteTimeout)
	defer cancel()
	vecs, err := m.embed(embedCtx, []string{truncateEmbedInput(content)})
	if err != nil || len(vecs) != 1 || len(vecs[0]) == 0 {
		return
	}
	m.storeEmbedding(embedCtx, id, toFloat64(vecs[0]), strings.TrimSpace(m.embedder.Model()))
}

// ensureEmbedding computes the vector only when the row has none for the
// current model. Adopt uses it so a candidate proposed before the embedder was
// configured still becomes searchable by vector the moment it enters service.
func (m *Memory) ensureEmbedding(ctx context.Context, id, content string) {
	if m == nil || m.embedder == nil || strings.TrimSpace(m.embedder.Model()) == "" {
		return
	}
	rows, err := store.QueryMany[row](ctx, m.store,
		`SELECT embedding, embedding_model FROM memory WHERE id = $id LIMIT 1;`,
		map[string]any{"id": recordRef(id)})
	if err == nil && len(rows) > 0 && len(rows[0].Embedding) > 0 &&
		embeddingModelOf(rows[0].EmbeddingModel) == strings.TrimSpace(m.embedder.Model()) {
		return
	}
	m.embedContent(ctx, id, content)
}

// vectorRecall is the semantic route into RRF. It returns adopted rows above
// the similarity threshold, ordered by cosine similarity, or nil when no
// embedder is configured or the endpoint fails (BM25-only degradation).
//
// Rows written before the embedder existed, or embedded by another model, are
// lazily backfilled in one batch and written back, so history becomes
// searchable without a migration job.
func (m *Memory) vectorRecall(ctx context.Context, text string, scopes []string, limit int) []vectorHit {
	if !m.vectorEnabled() {
		return nil
	}
	queryVecs, err := m.embed(ctx, []string{truncateEmbedInput(text)})
	if err != nil || len(queryVecs) != 1 || len(queryVecs[0]) == 0 {
		return nil
	}
	query := toFloat64(queryVecs[0])
	model := strings.TrimSpace(m.embedder.Model())

	sql := `SELECT ` + selectFields + `, embedding, embedding_model FROM memory
		WHERE status = 'adopted' AND deleted_at IS NONE AND pinned = false`
	vars := map[string]any{"limit": vectorScanLimit}
	if len(scopes) > 0 {
		sql += ` AND scope IN $scopes`
		vars["scopes"] = scopes
	}
	sql += ` ORDER BY created_at DESC LIMIT $limit;`
	rows, err := store.QueryMany[row](ctx, m.store, sql, vars)
	if err != nil {
		return nil
	}

	valid := make([]bool, len(rows))
	var missing []int
	var inputs []string
	for i := range rows {
		valid[i] = len(rows[i].Embedding) > 0 && embeddingModelOf(rows[i].EmbeddingModel) == model
		if !valid[i] {
			missing = append(missing, i)
			inputs = append(inputs, truncateEmbedInput(rows[i].Content))
		}
	}
	if len(inputs) > 0 {
		if len(inputs) > vectorBackfillLimit {
			missing = missing[:vectorBackfillLimit]
			inputs = inputs[:vectorBackfillLimit]
		}
		for start := 0; start < len(inputs); start += embedBatchSize {
			end := min(start+embedBatchSize, len(inputs))
			vecs, err := m.embed(ctx, inputs[start:end])
			if err != nil {
				break // degrade: rows already valid still score below
			}
			for k := start; k < end; k++ {
				vecsForRow := vecs[k-start]
				if len(vecsForRow) == 0 {
					continue
				}
				idx := missing[k]
				vec := toFloat64(vecsForRow)
				rows[idx].Embedding = vec
				valid[idx] = true
				m.storeEmbedding(ctx, idString(rows[idx].ID), vec, model)
			}
		}
	}

	hits := make([]vectorHit, 0, len(rows))
	for i := range rows {
		if !valid[i] {
			continue
		}
		score := cosine(query, rows[i].Embedding)
		if score < m.minVectorSimilarity {
			continue
		}
		hits = append(hits, vectorHit{Item: rows[i].item(), Score: score})
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}
