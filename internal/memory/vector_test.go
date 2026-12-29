package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
)

// fakeEmbedder is the injectable embedder for tests: vec maps a text to a
// deterministic vector, err forces the endpoint to fail, and calls counts
// invocations so cooldown behaviour is observable.
type fakeEmbedder struct {
	model string
	vec   func(string) []float32
	err   error

	mu    sync.Mutex
	calls int
}

func (f *fakeEmbedder) Model() string { return f.model }

func (f *fakeEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := make([][]float32, len(texts))
	for i, text := range texts {
		if f.vec != nil {
			out[i] = f.vec(text)
		} else {
			out[i] = []float32{0}
		}
	}
	return out, nil
}

func (f *fakeEmbedder) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// lettersOf encodes a number as letters so the zh analyzer tokenises it as
// part of the surrounding word instead of splitting off a shared numeric token.
func lettersOf(n int64, salt int) string {
	digits := fmt.Sprintf("%d%d", n, salt)
	var b strings.Builder
	for _, r := range digits {
		b.WriteRune('a' + (r - '0'))
	}
	return b.String()
}

// tagEmbedder maps texts carrying either tag to one shared concept vector and
// everything else to the zero vector. The two tags differ lexically, so a
// content row tagged alpha and a query tagged beta have no shared words while
// still landing on the same embedding.
func tagEmbedder(model, alpha, beta string) *fakeEmbedder {
	return &fakeEmbedder{
		model: model,
		vec: func(text string) []float32 {
			if strings.Contains(text, alpha) || strings.Contains(text, beta) {
				return []float32{1, 0, 0}
			}
			return []float32{0, 0, 0}
		},
	}
}

// ---- pure fusion / embedder unit tests -----------------------------------

func TestFuseHybridVectorOnlyCandidateEntersRRF(t *testing.T) {
	bm25 := []core.Item{{ID: "A", Importance: 0.5}, {ID: "B", Importance: 0.5}}
	vector := []vectorHit{{Item: core.Item{ID: "C", Importance: 0.5}, Score: 0.9}}
	got := ids(fuseHybrid(bm25, vector, 3))
	// C has no BM25 rank, only the vector vote (1/61), which ties A's BM25
	// first place; the stable tie-break keeps A ahead of C, and C beats B.
	if want := []string{"A", "C", "B"}; !equal(got, want) {
		t.Fatalf("fused = %v, want %v", got, want)
	}
}

func TestFuseHybridVectorPromotesSemanticHit(t *testing.T) {
	bm25 := []core.Item{{ID: "A", Importance: 0.5}, {ID: "B", Importance: 0.5}, {ID: "C", Importance: 0.5}}
	vector := []vectorHit{
		{Item: core.Item{ID: "C", Importance: 0.5}, Score: 0.9},
		{Item: core.Item{ID: "A", Importance: 0.5}, Score: 0.5},
	}
	got := ids(fuseHybrid(bm25, vector, 3))
	// A: 1/61 (BM25) + 1/62 (vector) > C: 1/63 (BM25) + 1/61 (vector) > B: 1/62.
	if want := []string{"A", "C", "B"}; !equal(got, want) {
		t.Fatalf("fused = %v, want %v", got, want)
	}
}

func TestFuseHybridDropsFlatVectorRoute(t *testing.T) {
	bm25 := []core.Item{{ID: "A", Importance: 0.5}, {ID: "B", Importance: 0.5}}
	vector := []vectorHit{
		{Item: core.Item{ID: "C", Importance: 0.5}, Score: 0.5},
		{Item: core.Item{ID: "D", Importance: 0.5}, Score: 0.5},
	}
	got := ids(fuseHybrid(bm25, vector, 4))
	// All similarities equal: the route cannot rank, so C/D get no vote and
	// stay behind the BM25 hits in their incoming (vector) order.
	if want := []string{"A", "B", "C", "D"}; !equal(got, want) {
		t.Fatalf("fused = %v, want %v", got, want)
	}
}

func TestCosine(t *testing.T) {
	if got := cosine([]float64{1, 0}, []float64{2, 0}); got < 0.9999 || got > 1.0001 {
		t.Fatalf("parallel cosine = %v, want 1", got)
	}
	if got := cosine([]float64{1, 0}, []float64{0, 1}); got != 0 {
		t.Fatalf("orthogonal cosine = %v, want 0", got)
	}
	if got := cosine([]float64{1, 0}, []float64{-1, 0}); got > -0.9999 {
		t.Fatalf("opposite cosine = %v, want -1", got)
	}
	if got := cosine([]float64{0, 0}, []float64{1, 0}); got != 0 {
		t.Fatalf("zero vector cosine = %v, want 0", got)
	}
	if got := cosine([]float64{1, 0}, []float64{1, 0, 0}); got != 0 {
		t.Fatalf("mismatched dimension cosine = %v, want 0", got)
	}
}

func TestSanitizeQueryRedactsAndTruncates(t *testing.T) {
	got := sanitizeQuery("  my   api_key=sk-abcdef123456  and Bearer abcdefghijkl123  ", 200) // gitleaks:allow
	if strings.Contains(got, "sk-abcdef123456") || strings.Contains(got, "abcdefghijkl123") {
		t.Fatalf("secret survived sanitisation: %q", got)
	}
	if !strings.Contains(got, "[redacted]") {
		t.Fatalf("expected redaction marker, got %q", got)
	}
	if strings.Contains(got, "  ") {
		t.Fatalf("whitespace was not collapsed: %q", got)
	}

	long := strings.Repeat("问", 300)
	cut := sanitizeQuery(long, 200)
	if n := len([]rune(cut)); n != 201 || !strings.HasSuffix(cut, "…") {
		t.Fatalf("truncated query has %d runes (suffix ok=%v)", n, strings.HasSuffix(cut, "…"))
	}
}

func TestHTTPEmbedderRequestAndResponse(t *testing.T) {
	var (
		gotPath  string
		gotAuth  string
		gotModel string
		gotInput []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		var req struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotModel, gotInput = req.Model, req.Input
		// Return the two vectors out of order on purpose.
		_, _ = w.Write([]byte(`{"data":[{"index":1,"embedding":[0.5,0.5]},{"index":0,"embedding":[1,0]}]}`))
	}))
	defer srv.Close()

	e := NewHTTPEmbedder(srv.URL+"/v1/", "secret-key", "embed-1")
	if e.Model() != "embed-1" {
		t.Fatalf("Model = %q", e.Model())
	}
	vecs, err := e.Embed(context.Background(), []string{"first", "second"})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if gotPath != "/v1/embeddings" {
		t.Fatalf("path = %q, want /v1/embeddings", gotPath)
	}
	if gotAuth != "Bearer secret-key" {
		t.Fatalf("authorization = %q", gotAuth)
	}
	if gotModel != "embed-1" || len(gotInput) != 2 || gotInput[0] != "first" || gotInput[1] != "second" {
		t.Fatalf("request = model %q input %v", gotModel, gotInput)
	}
	if len(vecs) != 2 || vecs[0][0] != 1 || vecs[1][0] != 0.5 {
		t.Fatalf("vectors not reordered by index: %v", vecs)
	}
}

func TestHTTPEmbedderErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"upstream exploded"}}`))
	}))
	defer srv.Close()
	if _, err := NewHTTPEmbedder(srv.URL, "", "m").Embed(context.Background(), []string{"x"}); err == nil {
		t.Fatal("expected an error for a 500 response")
	}
	if _, err := NewHTTPEmbedder("", "", "m").Embed(context.Background(), []string{"x"}); err == nil {
		t.Fatal("expected an error when the endpoint is not configured")
	}
}

// ---- integration: real SurrealDB ------------------------------------------

// dropEvent removes one kb_event row created by a test.
func dropEvent(t *testing.T, s *store.Store, id string) {
	t.Helper()
	if _, err := store.QueryMany[map[string]any](context.Background(), s,
		`DELETE type::record($id);`, map[string]any{"id": id}); err != nil {
		t.Logf("清理事件 %s 失败: %v", id, err)
	}
}

type storedVector struct {
	Embedding      []float64 `json:"embedding"`
	EmbeddingModel *string   `json:"embedding_model"`
}

func readStoredVector(t *testing.T, s *store.Store, id string) storedVector {
	t.Helper()
	rows, err := store.QueryMany[storedVector](context.Background(), s,
		`SELECT embedding, embedding_model FROM type::record($id);`,
		map[string]any{"id": recordRef(id)})
	if err != nil {
		t.Fatalf("读取向量失败: %v", err)
	}
	if len(rows) == 0 {
		t.Fatalf("memory %s 不存在", id)
	}
	return rows[0]
}

func hasID(items []core.Item, id string) bool {
	for _, it := range items {
		if it.ID == id {
			return true
		}
	}
	return false
}

func TestRecallVectorRouteCrossLanguageAndParaphrase(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}

	cases := []struct {
		name    string
		content string
		query   string
	}{
		{
			name:    "cross-language",
			content: "我偏好使用 silphium 作为日常助手",
			query:   "What is my preferred model?",
		},
		{
			name:    "paraphrase",
			content: "中文文档统一使用全角标点",
			query:   "punctuation for Chinese documents",
		},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tag := lettersOf(time.Now().UnixNano(), i)
			alpha, beta := "alpha"+tag, "betatag"+tag
			content := tc.content + " " + alpha
			query := tc.query + " " + beta
			emb := tagEmbedder("fake-embed", alpha, beta)
			m := New(s, WithEmbedder(emb))

			id, err := m.Propose(ctx, core.Candidate{Scope: "person", Type: "preference", Content: content})
			if err != nil {
				t.Fatalf("Propose: %v", err)
			}
			t.Cleanup(func() { dropMemories(t, s, id) })
			if err := m.Adopt(ctx, id); err != nil {
				t.Fatalf("Adopt: %v", err)
			}

			// Sanity: BM25 alone cannot see this row — the query shares no term
			// with the content.
			plain, err := New(s).Recall(ctx, core.Query{Text: query, Scopes: []string{"person"}, Limit: 10})
			if err != nil {
				t.Fatalf("BM25 Recall: %v", err)
			}
			if hasID(plain, id) {
				t.Fatalf("BM25-only recall already matched %s; the test proves nothing", id)
			}

			// With the embedder, the semantic route puts it into RRF.
			hits, err := m.Recall(ctx, core.Query{Text: query, Scopes: []string{"person"}, Limit: 10})
			if err != nil {
				t.Fatalf("hybrid Recall: %v", err)
			}
			if !hasID(hits, id) {
				t.Fatalf("hybrid recall missed %s (hits=%d)", id, len(hits))
			}
		})
	}
}

func TestRecallVectorWritePathAndLazyBackfill(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	tag := lettersOf(time.Now().UnixNano(), 7)
	alpha, beta := "alpha"+tag, "betatag"+tag
	emb := tagEmbedder("fake-embed", alpha, beta)
	m := New(s, WithEmbedder(emb))

	// Write path: Propose computes the vector immediately.
	content := "模型偏好记录 " + alpha
	id, err := m.Propose(ctx, core.Candidate{Scope: "person", Type: "preference", Content: content})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	t.Cleanup(func() { dropMemories(t, s, id) })
	if got := readStoredVector(t, s, id); len(got.Embedding) == 0 || embeddingModelOf(got.EmbeddingModel) != "fake-embed" {
		t.Fatalf("Propose did not store an embedding: %+v", got)
	}

	// Edit path: the replacement row gets its own vector.
	if err := m.Adopt(ctx, id); err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	newID, err := m.Edit(ctx, id, "修订后的模型偏好 "+alpha)
	if err != nil {
		t.Fatalf("Edit: %v", err)
	}
	t.Cleanup(func() { dropMemories(t, s, newID) })
	if got := readStoredVector(t, s, newID); len(got.Embedding) == 0 {
		t.Fatalf("Edit did not store an embedding: %+v", got)
	}

	// Lazy backfill: a row created while no embedder was configured is
	// adopted without a vector, then made searchable by the next recall.
	plain := New(s)
	oldContent := "历史偏好记录 " + alpha
	oldID, err := plain.Propose(ctx, core.Candidate{Scope: "project", Type: "fact", Content: oldContent})
	if err != nil {
		t.Fatalf("plain Propose: %v", err)
	}
	t.Cleanup(func() { dropMemories(t, s, oldID) })
	if err := plain.Adopt(ctx, oldID); err != nil {
		t.Fatalf("plain Adopt: %v", err)
	}
	if got := readStoredVector(t, s, oldID); len(got.Embedding) != 0 {
		t.Fatalf("unexpected embedding without embedder: %+v", got)
	}
	hits, err := m.Recall(ctx, core.Query{Text: "semantic query " + beta, Scopes: []string{"project"}, Limit: 10})
	if err != nil {
		t.Fatalf("Recall with backfill: %v", err)
	}
	if !hasID(hits, oldID) {
		t.Fatalf("lazy backfill did not make %s recallable", oldID)
	}
	if got := readStoredVector(t, s, oldID); len(got.Embedding) == 0 || embeddingModelOf(got.EmbeddingModel) != "fake-embed" {
		t.Fatalf("lazy backfill did not persist vector: %+v", got)
	}

	// Adopt with an embedder computes the vector for a candidate proposed
	// without one.
	adoptID, err := plain.Propose(ctx, core.Candidate{Scope: "person", Type: "preference", Content: "待入册偏好 " + alpha})
	if err != nil {
		t.Fatalf("plain Propose: %v", err)
	}
	t.Cleanup(func() { dropMemories(t, s, adoptID) })
	if err := m.Adopt(ctx, adoptID); err != nil {
		t.Fatalf("embedded Adopt: %v", err)
	}
	if got := readStoredVector(t, s, adoptID); len(got.Embedding) == 0 {
		t.Fatalf("Adopt did not compute an embedding: %+v", got)
	}
}

func TestRecallDegradesToBM25WhenEmbedderFails(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	plain := New(s)
	content := unique("中文文档统一使用全角标点，便于阅读")
	id, err := plain.Propose(ctx, core.Candidate{Scope: "person", Type: "preference", Content: content})
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	t.Cleanup(func() { dropMemories(t, s, id) })
	if err := plain.Adopt(ctx, id); err != nil {
		t.Fatalf("Adopt: %v", err)
	}

	emb := &fakeEmbedder{model: "broken", err: errors.New("embedding endpoint down")}
	m := New(s, WithEmbedder(emb))
	// BM25 still answers despite the failing embedder.
	hits, err := m.Recall(ctx, core.Query{Text: "中文文档", Scopes: []string{"person"}, Limit: 10})
	if err != nil {
		t.Fatalf("Recall: %v", err)
	}
	if !hasID(hits, id) {
		t.Fatalf("BM25 hit lost when the embedder failed (hits=%d)", len(hits))
	}
	if emb.callCount() != 1 {
		t.Fatalf("embedder called %d times, want 1", emb.callCount())
	}
	// The breaker keeps the next recall off the dead endpoint.
	if _, err := m.Recall(ctx, core.Query{Text: "中文文档", Scopes: []string{"person"}, Limit: 10}); err != nil {
		t.Fatalf("second Recall: %v", err)
	}
	if emb.callCount() != 1 {
		t.Fatalf("embedder retried during cooldown: calls=%d", emb.callCount())
	}
}

func TestRecallZeroHitRecordsSanitizedEvent(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	m := New(s)
	token := fmt.Sprintf("zzmiss%d", time.Now().UnixNano())
	query := token + " api_key=sk-abcdef1234567890 这条问题不应该命中任何记忆" // gitleaks:allow

	hits, err := m.Recall(ctx, core.Query{
		Text:   query,
		Scopes: []string{"person"},
		Limit:  3,
		Source: "unit_test",
	})
	if err != nil {
		t.Fatalf("Recall: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("expected a zero-hit recall, got %d hits", len(hits))
	}

	events, err := s.ListKBEvents(ctx, store.KBEventFilter{Kind: RecallMissKind, Origin: "unit_test", Limit: 50})
	if err != nil {
		t.Fatalf("ListKBEvents: %v", err)
	}
	var found *store.KBEvent
	for i := range events {
		if strings.Contains(events[i].Query, token) {
			found = &events[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("no recall_miss event for %s (events=%d)", token, len(events))
	}
	t.Cleanup(func() { dropEvent(t, s, found.ID) })
	if found.Kind != RecallMissKind || found.Tool != "recall" || found.Outcome != "miss" {
		t.Fatalf("unexpected event shape: %+v", found)
	}
	if strings.Contains(found.Query, "sk-abcdef1234567890") {
		t.Fatalf("secret leaked into event query: %q", found.Query)
	}
	if !strings.Contains(found.Query, "[redacted]") {
		t.Fatalf("expected redaction marker in event query: %q", found.Query)
	}
	if found.TS.IsZero() {
		t.Fatal("event has no timestamp")
	}
	if v, ok := found.Payload["vector"].(bool); !ok || v {
		t.Fatalf("payload.vector = %v, want false", found.Payload["vector"])
	}
}
