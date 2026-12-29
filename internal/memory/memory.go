// Package memory is the SurrealDB implementation of core.Memory: candidates in,
// human adoption, full-text recall with a way back to the turn it came from.
//
// Three rules from the plan are enforced here and nowhere else:
//
//  1. Memory is data, not instructions. Recall returns rows; labelling them as
//     background is the core's job when it builds the prompt.
//  2. Similar entries supersede, they do not accumulate. Adoption marks the old
//     row stale and points it at the new one; nothing is deleted.
//  3. Every row keeps its source turn, so a recalled memory can be traced back
//     to the conversation that produced it.
package memory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
)

// ErrNotFound is returned when a memory id does not exist.
var ErrNotFound = errors.New("记忆不存在")

// ErrNotAdoptable is returned when adoption is asked for a row that is already
// stale: a superseded row stays as audit, it cannot come back.
var ErrNotAdoptable = errors.New("这条记忆已作废，不能再入册")

// DefaultRecallLimit is the plan's top-N.
const DefaultRecallLimit = 5

// Memory is one connection's view of the memory table.
type Memory struct {
	store    *store.Store
	embedder Embedder
	// minVectorSimilarity is the cosine floor for the semantic route.
	minVectorSimilarity float64

	// embedMu guards embedFailUntil, the short circuit breaker that keeps a
	// dead embedding endpoint from adding a timeout to every recall.
	embedMu        sync.Mutex
	embedFailUntil time.Time
}

// New returns a Memory backed by an open store. Without WithEmbedder it stays
// on the pure BM25 route.
func New(s *store.Store, opts ...Option) *Memory {
	m := &Memory{store: s, minVectorSimilarity: defaultMinVectorSimilarity}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// row mirrors the memory table as it is selected. Record ids decode through the
// SDK's type, the same way store does it, so formatting stays identical.
type row struct {
	ID            *recordID  `json:"id"`
	Scope         string     `json:"scope"`
	Type          string     `json:"type"`
	Content       string     `json:"content"`
	Status        string     `json:"status"`
	SourceTurn    *recordID  `json:"source_turn"`
	SourceSession *recordID  `json:"source_session"`
	SourceSeq     int        `json:"source_seq"`
	SupersededBy  *recordID  `json:"superseded_by"`
	SourceTask    *recordID  `json:"source_task"`
	Pinned        bool       `json:"pinned"`
	Importance    float64    `json:"importance"`
	ValidFrom     *time.Time `json:"valid_from"`
	ValidUntil    *time.Time `json:"valid_until"`
	DeletedAt     *time.Time `json:"deleted_at"`
	UseCount      int        `json:"use_count"`
	LastUsedAt    *time.Time `json:"last_used_at"`
	Tags          []string   `json:"tags"`
	CreatedAt     time.Time  `json:"created_at"`
	Score         float64    `json:"score"`
	Origin        string     `json:"origin"`
	AdoptedBy     string     `json:"adopted_by"`
	Rev           int        `json:"rev"`
	InjectCount   int        `json:"inject_count"`
	FetchCount    int        `json:"fetch_count"`
	CiteCount     int        `json:"cite_count"`
	OKCount       int        `json:"ok_count"`
	FailCount     int        `json:"fail_count"`
	LastAccessed  *time.Time `json:"last_accessed_at"`
	// Embedding fields are only selected by the semantic recall queries; every
	// other read leaves them zero.
	Embedding      []float64 `json:"embedding"`
	EmbeddingModel *string   `json:"embedding_model"`
}

func (r row) item() core.Item {
	return core.Item{
		ID:             idString(r.ID),
		Scope:          r.Scope,
		Type:           r.Type,
		Content:        r.Content,
		Status:         r.Status,
		SourceTurn:     idString(r.SourceTurn),
		SourceSession:  idString(r.SourceSession),
		SourceSeq:      r.SourceSeq,
		SourceTask:     idString(r.SourceTask),
		Pinned:         r.Pinned,
		Importance:     r.Importance,
		ValidFrom:      r.ValidFrom,
		ValidUntil:     r.ValidUntil,
		DeletedAt:      r.DeletedAt,
		UseCount:       r.UseCount,
		LastUsedAt:     r.LastUsedAt,
		Tags:           r.Tags,
		CreatedAt:      r.CreatedAt,
		Origin:         r.Origin,
		AdoptedBy:      r.AdoptedBy,
		Rev:            r.Rev,
		InjectCount:    r.InjectCount,
		FetchCount:     r.FetchCount,
		CiteCount:      r.CiteCount,
		OKCount:        r.OKCount,
		FailCount:      r.FailCount,
		LastAccessedAt: r.LastAccessed,
	}
}

// selectFields is shared by every read so a row decodes the same way.
const selectFields = `id, scope, type, content, status, created_at, superseded_by,
	source_turn, source_turn.session AS source_session, source_turn.seq AS source_seq,
	source_task, pinned, importance, valid_from, valid_until, deleted_at,
	use_count, last_used_at, tags, origin, adopted_by, rev,
	inject_count, fetch_count, cite_count, ok_count, fail_count, last_accessed_at`

// normalizeTags trims, lowercases, drops empties and repeats, and keeps the
// order the caller wrote. A tag is a filter key, so the same label spelled two
// ways would split a query in two.
func normalizeTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	seen := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		tag = strings.ToLower(strings.TrimSpace(tag))
		if tag == "" {
			continue
		}
		if _, dup := seen[tag]; dup {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}
	return out
}

// Propose writes a candidate and returns its id. The dedupe hash makes this
// idempotent: proposing the same content twice returns the existing row instead
// of creating a second one.
func (m *Memory) Propose(ctx context.Context, c core.Candidate) (string, error) {
	content := strings.TrimSpace(c.Content)
	if content == "" {
		return "", errors.New("记忆正文为空")
	}
	if c.Scope == "" || c.Type == "" {
		return "", errors.New("记忆缺少 scope 或 type")
	}

	dedupe := Dedupe(c.Scope, c.Type, content)
	if id, err := m.byDedupe(ctx, dedupe); err != nil {
		return "", err
	} else if id != "" {
		return id, nil
	}

	// A restatement of something still waiting for confirmation collapses into
	// the first candidate instead of filling the queue with paraphrases. Adopted
	// rows are deliberately not consulted: a restatement of a memory in force is
	// exactly what should be adoptable, because adopting it supersedes the old.
	if id, err := m.similarCandidate(ctx, c.Scope, c.Type, content); err != nil {
		return "", err
	} else if id != "" {
		return id, nil
	}

	// The extractor does not always agree with itself about scope and type: the
	// same sentence said twice can come back once as person/preference and once
	// as project/decision. That is one fact, not two, so the paraphrase check
	// falls back to content alone, with the containment-tolerant measure that
	// catches a qualifier added to the same sentence. It is deliberately a
	// fallback and not the first gate: same-scope matching stays the precise
	// one.
	if id, err := m.similarCandidateAnywhere(ctx, content); err != nil {
		return "", err
	} else if id != "" {
		return id, nil
	}

	vars := map[string]any{
		"scope":   c.Scope,
		"type":    c.Type,
		"content": content,
		"dedupe":  dedupe,
	}
	origin := strings.TrimSpace(c.Origin)
	if origin == "" {
		origin = "extractor"
	}
	vars["origin"] = origin
	create := `CREATE memory SET scope = $scope, type = $type, content = $content,
		status = 'candidate', dedupe = $dedupe, origin = $origin, created_at = time::now()`
	var sets []string
	if c.SourceTurn != "" {
		sets = append(sets, `source_turn = type::record($turn)`)
		vars["turn"] = c.SourceTurn
	}
	if c.CreatedByTurn != "" && c.CreatedByTurn != c.SourceTurn {
		sets = append(sets, `created_by_turn = type::record($created_turn)`)
		vars["created_turn"] = c.CreatedByTurn
	}
	if c.SourceTask != "" {
		sets = append(sets, `source_task = type::record($task)`)
		vars["task"] = c.SourceTask
	}
	if len(sets) > 0 {
		create = `CREATE memory SET scope = $scope, type = $type, content = $content,
			status = 'candidate', dedupe = $dedupe, origin = $origin, created_at = time::now(), ` +
			strings.Join(sets, ", ")
	}
	if tags := normalizeTags(c.Tags); len(tags) > 0 {
		vars["tags"] = tags
		create = strings.TrimSuffix(create, ";") + `, tags = $tags`
	}

	rows, err := store.QueryMany[row](ctx, m.store, create+` RETURN `+selectFields+`;`, vars)
	if err != nil {
		// The unique index on dedupe is the last word on a race: if another
		// writer won, report the row it created.
		if strings.Contains(err.Error(), "memory_dedupe") || strings.Contains(err.Error(), "already contains") {
			if id, lookupErr := m.byDedupe(ctx, dedupe); lookupErr == nil && id != "" {
				return id, nil
			}
		}
		return "", fmt.Errorf("写入候选失败: %w", err)
	}
	if len(rows) == 0 {
		return "", errors.New("写入候选没有返回记录")
	}
	id := idString(rows[0].ID)
	m.embedContent(ctx, id, rows[0].Content)
	return id, nil
}

// byDedupe returns the id of the row with this hash, or "".
func (m *Memory) byDedupe(ctx context.Context, dedupe string) (string, error) {
	rows, err := store.QueryMany[row](ctx, m.store,
		`SELECT id FROM memory WHERE dedupe = $dedupe LIMIT 1;`,
		map[string]any{"dedupe": dedupe})
	if err != nil {
		return "", fmt.Errorf("查询 dedupe 失败: %w", err)
	}
	if len(rows) == 0 {
		return "", nil
	}
	return idString(rows[0].ID), nil
}

// similarCandidateAnywhere returns the id of a pending candidate that says the
// same thing, ignoring scope and type. It exists because the extractor's labels
// drift between turns while the sentence does not.
//
// Only candidates are scanned, never adopted rows, and only the oldest 200: this
// is the last cheap gate before a duplicate enters the queue, not a search, and
// picking the oldest match keeps the returned id stable across turns.
func (m *Memory) similarCandidateAnywhere(ctx context.Context, content string) (string, error) {
	rows, err := store.QueryMany[row](ctx, m.store, `SELECT `+selectFields+` FROM memory
		WHERE status = 'candidate' ORDER BY created_at ASC LIMIT 200;`, nil)
	if err != nil {
		return "", fmt.Errorf("查询候选失败: %w", err)
	}
	for _, r := range rows {
		if Restated(r.Content, content) {
			return idString(r.ID), nil
		}
	}
	return "", nil
}

// restatedThreshold is the share of the shorter text's bigrams that must appear
// in the longer one before the two count as one fact at different lengths.
// Higher than similarThreshold on purpose: the measure it guards is more
// permissive (it divides by the shorter text, not the union), so it needs a
// tighter bar to stay out of the way of genuinely different short notes.
const restatedThreshold = 0.6

// Restated reports whether two contents are the same fact stated at different
// lengths: "发版前要跑一遍 make test" and "CI 会跑 make test，但本地发版前仍需手动
// 跑一次" are one memory, the second only adding a qualifier.
//
// Similar() misses that pair because Jaccard divides by the union: the longer
// text's extra vocabulary dilutes the overlap even though every bigram of the
// shorter one is present. The overlap coefficient (intersection over the
// shorter set) is the measure that answers "does this shorter statement live
// inside that longer one".
//
// It is used only where a duplicate would otherwise enter the candidate queue;
// Adopt keeps using Similar(), because superseding a row in force is a different
// and more dangerous decision than refusing to queue a paraphrase.
func Restated(a, b string) bool {
	x, y := bigrams(Normalize(a)), bigrams(Normalize(b))
	switch {
	case len(x) == 0 || len(y) == 0:
		return len(x) == len(y)
	case len(x) > len(y):
		x, y = y, x
	}
	shared := 0
	for gram := range x {
		if _, ok := y[gram]; ok {
			shared++
		}
	}
	return float64(shared)/float64(len(x)) >= restatedThreshold
}

// similarCandidate returns the id of a pending candidate that says the same
// thing, or "". The scan is bounded: a scope+type rarely holds more than a
// screenful of pending proposals.
func (m *Memory) similarCandidate(ctx context.Context, scope, typ, content string) (string, error) {
	rows, err := store.QueryMany[row](ctx, m.store, `SELECT `+selectFields+` FROM memory
		WHERE scope = $scope AND type = $type AND status = 'candidate' LIMIT 200;`,
		map[string]any{"scope": scope, "type": typ})
	if err != nil {
		return "", fmt.Errorf("查询同类候选失败: %w", err)
	}
	for _, r := range rows {
		if Similar(r.Content, content) {
			return idString(r.ID), nil
		}
	}
	return "", nil
}

// Adopt promotes a candidate and supersedes the adopted rows it replaces.
//
// "Similar" is deliberately dumb: same scope and type, and either an identical
// dedupe or a high character-bigram overlap (see Similar). Vectors are out of
// scope for v1; this rule is cheap, explainable, and easy to loosen later.
func (m *Memory) Adopt(ctx context.Context, id string) error {
	return m.AdoptBy(ctx, id, "")
}

// AdoptBy is Adopt with an attribution stamp for who adopted the candidate.
func (m *Memory) AdoptBy(ctx context.Context, id, by string) error {
	target, err := m.Get(ctx, id)
	if err != nil {
		return err
	}
	switch target.Status {
	case "stale":
		return ErrNotAdoptable
	case "adopted":
		return nil // already where it should be; keep superseding idempotent
	}

	if _, err := store.QueryMany[row](ctx, m.store,
		`UPDATE type::record($id) SET status = 'adopted', adopted_by = $by, rev = rev + 1;`,
		map[string]any{"id": recordRef(id), "by": by}); err != nil {
		return fmt.Errorf("入册失败: %w", err)
	}
	m.ensureEmbedding(ctx, target.ID, target.Content)

	older, err := store.QueryMany[row](ctx, m.store, `SELECT `+selectFields+` FROM memory
		WHERE scope = $scope AND type = $type AND status = 'adopted' AND id != type::record($id);`,
		map[string]any{"scope": target.Scope, "type": target.Type, "id": id})
	if err != nil {
		return fmt.Errorf("查询相近记忆失败: %w", err)
	}
	for _, candidate := range older {
		if !Similar(candidate.Content, target.Content) {
			continue
		}
		if _, err := store.QueryMany[row](ctx, m.store,
			`UPDATE type::record($old) SET status = 'stale', superseded_by = type::record($new), rev = rev + 1;`,
			map[string]any{"old": idString(candidate.ID), "new": id}); err != nil {
			return fmt.Errorf("作废旧条目失败: %w", err)
		}
	}
	return nil
}

// Drop retires a candidate without adopting it. The row stays as stale: memory
// is never deleted, only superseded or retired.
func (m *Memory) Drop(ctx context.Context, id string) error {
	current, err := m.Get(ctx, id)
	if err != nil {
		return err
	}
	if current.Status == "stale" {
		return nil
	}
	if _, err := store.QueryMany[row](ctx, m.store,
		`UPDATE type::record($id) SET status = 'stale', rev = rev + 1;`, map[string]any{"id": recordRef(id)}); err != nil {
		return fmt.Errorf("作废失败: %w", err)
	}
	return nil
}

// Get loads one memory whatever its status.
func (m *Memory) Get(ctx context.Context, id string) (core.Item, error) {
	rows, err := store.QueryMany[row](ctx, m.store,
		`SELECT `+selectFields+` FROM type::record($id);`, map[string]any{"id": recordRef(id)})
	if err != nil {
		return core.Item{}, fmt.Errorf("查询记忆失败: %w", err)
	}
	if len(rows) == 0 {
		return core.Item{}, ErrNotFound
	}
	return rows[0].item(), nil
}

// Recall implements core.Memory: full-text search over adopted rows, scoped,
// then ranked by reciprocal rank fusion (memory-redesign 3.4).
//
// The candidate set is the full-text hits, limit*4 of them, widened by the
// semantic (vector) route when an embedder is configured: rows with no lexical
// overlap can still be recalled by meaning. The rankings are computed in Go,
// because RRF only consumes ranks and BM25 scores do not share a unit with
// cosine similarity, importance or recency. A route whose values are all equal
// is dropped rather than voting for the tie order. When nothing is recalled at
// all, the query is recorded in kb_event so zero-hit questions can be reviewed.
func (m *Memory) Recall(ctx context.Context, q core.Query) ([]core.Item, error) {
	started := time.Now()
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultRecallLimit
	}
	scopes := q.Scopes
	if len(scopes) == 0 && q.Scope != "" {
		scopes = []string{q.Scope}
	}
	text := strings.TrimSpace(q.Text)
	if text == "" {
		return nil, nil
	}

	// A question is not a phrase. "我们中文文档该用什么标点" does not appear in
	// any row, and FULLTEXT ANDs the terms of one query string, so a whole
	// sentence matches nothing. Segment it with the index's own analyzer first,
	// then OR the terms: a row needs to share words with the question, not all
	// of them.
	terms, err := m.analyze(ctx, text)
	if err != nil {
		return nil, fmt.Errorf("分词失败: %w", err)
	}
	vars := map[string]any{"limit": limit * recallCandidateFactor}
	predicates := make([]string, 0, len(terms))
	for i, term := range terms {
		key := fmt.Sprintf("t%d", i)
		predicates = append(predicates, "content @@ $"+key)
		vars[key] = term
	}
	// Pinned rows are the always-on channel's business: they are already in the
	// prompt every turn, so letting them take recall slots would push relevant
	// rows out. The core dedupes as well, for callers that recall elsewhere.
	//
	// The scope filter is appended rather than tested in SQL: a nil slice
	// reaches the server as NULL, and array::len(NULL) is an error.
	where := `status = 'adopted' AND deleted_at IS NONE AND pinned = false AND (` +
		strings.Join(predicates, " OR ") + `)`
	if len(scopes) > 0 {
		where += ` AND scope IN $scopes`
		vars["scopes"] = scopes
	}
	query := `SELECT ` + selectFields + `, search::score(1) AS score FROM memory
		WHERE ` + where + `
		ORDER BY score DESC, created_at DESC LIMIT $limit;`
	rows, err := store.QueryMany[row](ctx, m.store, query, vars)
	if err != nil {
		return nil, fmt.Errorf("召回失败: %w", err)
	}

	candidates := make([]core.Item, 0, len(rows))
	for _, r := range rows {
		candidates = append(candidates, r.item())
	}
	// The semantic route runs alongside BM25; a missing or failing embedder
	// simply yields no hits and leaves the BM25-only behaviour untouched.
	vector := m.vectorRecall(ctx, text, scopes, limit*recallCandidateFactor)
	items := fuseHybrid(candidates, vector, limit)
	if len(items) == 0 {
		m.recordRecallMiss(ctx, q, scopes, limit, time.Since(started))
	}
	m.markUsedInBackground(ctx, items)
	return items, nil
}

// recallCandidateFactor widens the full-text hit list before fusion. RRF needs
// some depth to reorder: with exactly limit rows there is nothing to sort.
const recallCandidateFactor = 4

// markUsedInBackground writes back the injection counters of the rows this
// recall put in the prompt. Injection is exposure, not use: it must not inflate
// use_count, which only citations, fetches and explicit outcomes move. Detached
// on purpose so a failed write never costs the answer.
func (m *Memory) markUsedInBackground(ctx context.Context, items []core.Item) {
	if len(items) == 0 {
		return
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), markUsedTimeout)
		defer cancel()
		_ = m.BumpInject(ctx, ids)
	}()
}

// markUsedTimeout bounds one usage writeback. Local database, a handful of
// single-row updates: anything slower than this is stuck.
const markUsedTimeout = 5 * time.Second

// MarkUsed bumps use_count and last_used_at for the given ids. Kept for
// explicit callers; recall itself records injection instead.
func (m *Memory) MarkUsed(ctx context.Context, ids []string) error {
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, err := store.QueryMany[row](ctx, m.store,
			`UPDATE type::record($id) SET use_count = use_count + 1, last_used_at = time::now();`,
			map[string]any{"id": recordRef(id)}); err != nil {
			return fmt.Errorf("回写使用次数失败: %w", err)
		}
	}
	return nil
}

// BumpInject records that a memory row entered a prompt. It moves only the
// exposure counter and last_accessed_at; use_count stays reserved for citations,
// fetches and outcomes so stale detection is not silenced by noisy recall.
func (m *Memory) BumpInject(ctx context.Context, ids []string) error {
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, err := store.QueryMany[row](ctx, m.store,
			`UPDATE type::record($id) SET inject_count = inject_count + 1, last_accessed_at = time::now();`,
			map[string]any{"id": recordRef(id)}); err != nil {
			return fmt.Errorf("回写注入次数失败: %w", err)
		}
	}
	return nil
}

// Pinned returns the always-on channel: adopted, pinned, not deleted rows,
// most important first, packed into limitChars.
//
// The rows that do not fit are returned as overflow instead of being dropped,
// because a pinned rule that leaves the prompt without a word is exactly the
// failure this channel is meant to fix. limitChars <= 0 means no budget.
//
// Budget is charged in content runes: the id and the one-line prefix are part
// of the rendered prompt but not of the rule, and a long id must not eat a
// quota that was sized for prose.
func (m *Memory) Pinned(ctx context.Context, limitChars int) (kept, overflow []core.Item, err error) {
	rows, err := store.QueryMany[row](ctx, m.store,
		`SELECT `+selectFields+` FROM memory
		 WHERE status = 'adopted' AND pinned = true AND deleted_at IS NONE
		 ORDER BY importance DESC, created_at DESC;`, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("查询常驻记忆失败: %w", err)
	}

	used := 0
	for _, r := range rows {
		item := r.item()
		cost := len([]rune(item.Content))
		if limitChars > 0 && used+cost > limitChars {
			overflow = append(overflow, item)
			continue
		}
		used += cost
		kept = append(kept, item)
	}
	return kept, overflow, nil
}

// StaleSuggest lists adopted memories that were never recalled since they were
// adopted and are older than age. It only lists: forgetting is the human's call
// (memory-redesign 3.4), and a memory that never matched a query may still be
// the one that settles an argument.
func (m *Memory) StaleSuggest(ctx context.Context, age time.Duration) ([]core.Item, error) {
	if age <= 0 {
		age = staleSuggestAge
	}
	cutoff := time.Now().Add(-age)
	rows, err := store.QueryMany[row](ctx, m.store,
		`SELECT `+selectFields+` FROM memory
		 WHERE status = 'adopted' AND deleted_at IS NONE AND use_count = 0
		   AND cite_count = 0 AND fetch_count = 0 AND ok_count = 0 AND fail_count = 0
		   AND created_at < $cutoff
		 ORDER BY created_at ASC LIMIT 50;`,
		map[string]any{"cutoff": cutoff})
	if err != nil {
		return nil, fmt.Errorf("查询未使用的记忆失败: %w", err)
	}
	items := make([]core.Item, 0, len(rows))
	for _, r := range rows {
		items = append(items, r.item())
	}
	return items, nil
}

// staleSuggestAge is the plan's 30 days: long enough that a fresh convention is
// not nagged about, short enough that a misspelled rule is noticed.
const staleSuggestAge = 30 * 24 * time.Hour

// analyze splits a question with the analyzer the FULLTEXT index uses, so the
// terms handed back to the search are the terms that were indexed. Single-rune
// fragments ("该", "用") carry no signal on their own and are dropped; if
// nothing usable is left the caller searches the raw text instead.
func (m *Memory) analyze(ctx context.Context, text string) ([]string, error) {
	tokens, err := store.QueryMany[string](ctx, m.store,
		`RETURN search::analyze('zh', $text);`, map[string]any{"text": text})
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(tokens))
	terms := make([]string, 0, maxTerms)
	for _, token := range tokens {
		token = strings.TrimSpace(token)
		if len([]rune(token)) < 2 {
			continue
		}
		if _, dup := seen[token]; dup {
			continue
		}
		seen[token] = struct{}{}
		terms = append(terms, token)
		if len(terms) == maxTerms {
			break
		}
	}
	if len(terms) == 0 {
		return []string{text}, nil
	}
	return terms, nil
}

// maxTerms bounds one recall query; a long question otherwise turns into dozens
// of OR'd predicates for no extra precision.
const maxTerms = 8

// Candidates lists proposed but unconfirmed memories, newest first.
func (m *Memory) Candidates(ctx context.Context, limit int) ([]core.Item, error) {
	return m.listByStatus(ctx, "candidate", limit)
}

// Adopted lists the memories currently in force.
func (m *Memory) Adopted(ctx context.Context, limit int) ([]core.Item, error) {
	return m.listByStatus(ctx, "adopted", limit)
}

func (m *Memory) listByStatus(ctx context.Context, status string, limit int) ([]core.Item, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := store.QueryMany[row](ctx, m.store,
		`SELECT `+selectFields+` FROM memory WHERE status = $status
		 ORDER BY created_at DESC LIMIT $limit;`,
		map[string]any{"status": status, "limit": limit})
	if err != nil {
		return nil, fmt.Errorf("列出记忆失败: %w", err)
	}
	items := make([]core.Item, 0, len(rows))
	for _, r := range rows {
		items = append(items, r.item())
	}
	return items, nil
}

// Edit replaces the content of an adopted memory. The old row is marked stale
// with valid_until=now, and a new row is created with the new content. The new
// row's superseded_by points to the old row, so the chain is preserved.
func (m *Memory) Edit(ctx context.Context, id, newContent string) (string, error) {
	return m.EditBy(ctx, id, newContent, "")
}

// EditBy is Edit with an attribution stamp for who made the edit.
func (m *Memory) EditBy(ctx context.Context, id, newContent, by string) (string, error) {
	target, err := m.Get(ctx, id)
	if err != nil {
		return "", err
	}
	if target.Status != "adopted" {
		return "", errors.New("只能编辑已入册的记忆")
	}
	newContent = strings.TrimSpace(newContent)
	if newContent == "" {
		return "", errors.New("新正文为空")
	}
	if by == "" {
		by = target.AdoptedBy
	}

	// Mark the old row stale with valid_until=now.
	if _, err := store.QueryMany[row](ctx, m.store,
		`UPDATE type::record($id) SET status = 'stale', valid_until = time::now(), rev = rev + 1;`,
		map[string]any{"id": recordRef(id)}); err != nil {
		return "", fmt.Errorf("作废旧记忆失败: %w", err)
	}

	// Create a new row with the new content, inheriting scope/type/pinned/importance.
	vars := map[string]any{
		"scope":      target.Scope,
		"type":       target.Type,
		"content":    newContent,
		"dedupe":     Dedupe(target.Scope, target.Type, newContent),
		"pinned":     target.Pinned,
		"importance": target.Importance,
		"adopted_by": by,
		"origin":     target.Origin,
	}
	create := `CREATE memory SET scope = $scope, type = $type, content = $content,
		status = 'adopted', dedupe = $dedupe, pinned = $pinned, importance = $importance,
		adopted_by = $adopted_by, origin = $origin, created_at = time::now()`
	if target.SourceTurn != "" {
		create += `, source_turn = type::record($turn)`
		vars["turn"] = target.SourceTurn
	}

	rows, err := store.QueryMany[row](ctx, m.store, create+` RETURN `+selectFields+`;`, vars)
	if err != nil {
		return "", fmt.Errorf("创建新记忆失败: %w", err)
	}
	if len(rows) == 0 {
		return "", errors.New("创建新记忆没有返回记录")
	}
	newID := idString(rows[0].ID)
	m.embedContent(ctx, newID, newContent)

	// Point the old row's superseded_by to the new row.
	if _, err := store.QueryMany[row](ctx, m.store,
		`UPDATE type::record($old) SET superseded_by = type::record($new), rev = rev + 1;`,
		map[string]any{"old": id, "new": newID}); err != nil {
		return "", fmt.Errorf("链接新旧记忆失败: %w", err)
	}

	return newID, nil
}

// Merge combines multiple adopted memories into one. The old rows are marked
// stale with valid_until=now, and a new row is created with the merged content.
// The caller is responsible for generating the merged content (typically via a
// small model rewrite).
func (m *Memory) Merge(ctx context.Context, ids []string, mergedContent string) (string, error) {
	return m.MergeBy(ctx, ids, mergedContent, "")
}

// MergeBy is Merge with an attribution stamp for who made the merge.
func (m *Memory) MergeBy(ctx context.Context, ids []string, mergedContent, by string) (string, error) {
	if len(ids) < 2 {
		return "", errors.New("至少需要两条记忆才能合并")
	}
	mergedContent = strings.TrimSpace(mergedContent)
	if mergedContent == "" {
		return "", errors.New("合并后的正文为空")
	}

	// Load all the rows to merge.
	targets := make([]core.Item, 0, len(ids))
	for _, id := range ids {
		target, err := m.Get(ctx, id)
		if err != nil {
			return "", err
		}
		if target.Status != "adopted" {
			return "", fmt.Errorf("记忆 %s 未入册，不能合并", id)
		}
		targets = append(targets, target)
	}

	// Use the first row's scope/type/pinned/importance as the template.
	template := targets[0]
	if by == "" {
		by = template.AdoptedBy
	}

	// Mark all old rows stale with valid_until=now.
	for _, target := range targets {
		if _, err := store.QueryMany[row](ctx, m.store,
			`UPDATE type::record($id) SET status = 'stale', valid_until = time::now(), rev = rev + 1;`,
			map[string]any{"id": target.ID}); err != nil {
			return "", fmt.Errorf("作废旧记忆 %s 失败: %w", target.ID, err)
		}
	}

	// Create the new merged row.
	vars := map[string]any{
		"scope":      template.Scope,
		"type":       template.Type,
		"content":    mergedContent,
		"dedupe":     Dedupe(template.Scope, template.Type, mergedContent),
		"pinned":     template.Pinned,
		"importance": template.Importance,
		"adopted_by": by,
		"origin":     template.Origin,
	}
	create := `CREATE memory SET scope = $scope, type = $type, content = $content,
		status = 'adopted', dedupe = $dedupe, pinned = $pinned, importance = $importance,
		adopted_by = $adopted_by, origin = $origin, created_at = time::now()`
	if template.SourceTurn != "" {
		create += `, source_turn = type::record($turn)`
		vars["turn"] = template.SourceTurn
	}

	rows, err := store.QueryMany[row](ctx, m.store, create+` RETURN `+selectFields+`;`, vars)
	if err != nil {
		return "", fmt.Errorf("创建合并记忆失败: %w", err)
	}
	if len(rows) == 0 {
		return "", errors.New("创建合并记忆没有返回记录")
	}
	newID := idString(rows[0].ID)
	m.embedContent(ctx, newID, mergedContent)

	// Point all old rows' superseded_by to the new row.
	for _, target := range targets {
		if _, err := store.QueryMany[row](ctx, m.store,
			`UPDATE type::record($old) SET superseded_by = type::record($new), rev = rev + 1;`,
			map[string]any{"old": target.ID, "new": newID}); err != nil {
			return "", fmt.Errorf("链接旧记忆 %s 失败: %w", target.ID, err)
		}
	}

	return newID, nil
}

// Forget soft-deletes a memory: deleted_at=now, status=deleted, valid_until=now.
// The row stays in the database for audit, but is excluded from recall.
func (m *Memory) Forget(ctx context.Context, id string) error {
	target, err := m.Get(ctx, id)
	if err != nil {
		return err
	}
	if target.Status == "deleted" {
		return nil // already forgotten
	}
	if _, err := store.QueryMany[row](ctx, m.store,
		`UPDATE type::record($id) SET status = 'deleted', deleted_at = time::now(), valid_until = time::now(), rev = rev + 1;`,
		map[string]any{"id": recordRef(id)}); err != nil {
		return fmt.Errorf("软删失败: %w", err)
	}
	return nil
}

// Restore undoes a soft-delete (deleted_at=null, status=adopted,
// valid_until=null) or puts a TTL-expired candidate back in the candidate
// pool. Stale rows retired by merge/drop stay retired.
func (m *Memory) Restore(ctx context.Context, id string) error {
	target, err := m.Get(ctx, id)
	if err != nil {
		return err
	}
	if target.Status == "stale" {
		expiredAt, err := m.expiredAt(ctx, id)
		if err != nil {
			return fmt.Errorf("查询过期标记失败: %w", err)
		}
		if expiredAt != nil {
			if _, err := store.QueryMany[row](ctx, m.store,
				`UPDATE type::record($id) SET status = 'candidate', expired_at = NONE, rev = rev + 1;`,
				map[string]any{"id": recordRef(id)}); err != nil {
				return fmt.Errorf("恢复过期候选失败: %w", err)
			}
			return nil
		}
	}
	if target.Status != "deleted" {
		return errors.New("只能恢复已软删或已过期作废的记忆")
	}
	if _, err := store.QueryMany[row](ctx, m.store,
		`UPDATE type::record($id) SET status = 'adopted', deleted_at = NONE, valid_until = NONE, rev = rev + 1;`,
		map[string]any{"id": recordRef(id)}); err != nil {
		return fmt.Errorf("恢复失败: %w", err)
	}
	return nil
}

// Pin marks a memory as pinned (always injected, regardless of recall).
func (m *Memory) Pin(ctx context.Context, id string) error {
	target, err := m.Get(ctx, id)
	if err != nil {
		return err
	}
	if target.Status != "adopted" {
		return errors.New("只能 pin 已入册的记忆")
	}
	if _, err := store.QueryMany[row](ctx, m.store,
		`UPDATE type::record($id) SET pinned = true, rev = rev + 1;`,
		map[string]any{"id": recordRef(id)}); err != nil {
		return fmt.Errorf("pin 失败: %w", err)
	}
	return nil
}

// Unpin removes the pinned flag.
func (m *Memory) Unpin(ctx context.Context, id string) error {
	target, err := m.Get(ctx, id)
	if err != nil {
		return err
	}
	if target.Status != "adopted" {
		return errors.New("只能 unpin 已入册的记忆")
	}
	if _, err := store.QueryMany[row](ctx, m.store,
		`UPDATE type::record($id) SET pinned = false, rev = rev + 1;`,
		map[string]any{"id": recordRef(id)}); err != nil {
		return fmt.Errorf("unpin 失败: %w", err)
	}
	return nil
}

// ListFilter narrows ListItems; empty fields mean no filter.
type ListFilter struct {
	Status string
	Scope  string
	Type   string
	Limit  int
	Offset int
}

// ListItems lists memories with optional status/scope/type filters, newest
// first. An empty status lists everything except deleted rows.
func (m *Memory) ListItems(ctx context.Context, f ListFilter) ([]core.Item, error) {
	conds := []string{"true"}
	vars := map[string]any{}
	if f.Status != "" {
		conds = append(conds, "status = $status")
		vars["status"] = f.Status
	} else {
		conds = append(conds, "status != 'deleted'")
	}
	if f.Scope != "" {
		conds = append(conds, "scope = $scope")
		vars["scope"] = f.Scope
	}
	if f.Type != "" {
		conds = append(conds, "type = $type")
		vars["type"] = f.Type
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	vars["limit"] = limit
	vars["offset"] = offset
	rows, err := store.QueryMany[row](ctx, m.store,
		`SELECT `+selectFields+` FROM memory WHERE `+strings.Join(conds, " AND ")+
			` ORDER BY created_at DESC LIMIT $limit START $offset;`, vars)
	if err != nil {
		return nil, fmt.Errorf("列出记忆失败: %w", err)
	}
	items := make([]core.Item, 0, len(rows))
	for _, r := range rows {
		items = append(items, r.item())
	}
	return items, nil
}

// BumpFetch records that a memory row was fetched whole.
func (m *Memory) BumpFetch(ctx context.Context, id string) error {
	if _, err := store.QueryMany[row](ctx, m.store,
		`UPDATE type::record($id) SET fetch_count = fetch_count + 1, use_count = use_count + 1,
			last_used_at = time::now(), last_accessed_at = time::now(),
			importance = IF importance + 0.01 > 1 THEN 1 ELSE importance + 0.01 END;`,
		map[string]any{"id": recordRef(id)}); err != nil {
		return fmt.Errorf("回写读取次数失败: %w", err)
	}
	return nil
}

// BumpCite records that a reply cited the row as [kb:<id>]. It reports whether
// the row exists so callers can skip events for stale or fabricated ids.
func (m *Memory) BumpCite(ctx context.Context, id string) (bool, error) {
	rows, err := store.QueryMany[row](ctx, m.store,
		`UPDATE type::record($id) SET cite_count = cite_count + 1, use_count = use_count + 1,
			last_used_at = time::now(), last_accessed_at = time::now(),
			importance = IF importance + 0.02 > 1 THEN 1 ELSE importance + 0.02 END RETURN AFTER;`,
		map[string]any{"id": recordRef(id)})
	if err != nil {
		// A cited id that cannot parse as a record is simply not a row.
		if strings.Contains(err.Error(), "Could not cast") {
			return false, nil
		}
		return false, fmt.Errorf("回写引用次数失败: %w", err)
	}
	return len(rows) > 0, nil
}

// RecordOutcome records whether using a memory helped the task at hand.
func (m *Memory) RecordOutcome(ctx context.Context, id string, ok bool) error {
	stmt := `UPDATE type::record($id) SET fail_count = fail_count + 1, last_accessed_at = time::now(),
		importance = IF importance - 0.08 < 0.05 THEN 0.05 ELSE importance - 0.08 END;`
	if ok {
		stmt = `UPDATE type::record($id) SET ok_count = ok_count + 1, last_accessed_at = time::now(),
			importance = IF importance + 0.05 > 1 THEN 1 ELSE importance + 0.05 END;`
	}
	if _, err := store.QueryMany[row](ctx, m.store, stmt,
		map[string]any{"id": recordRef(id)}); err != nil {
		return fmt.Errorf("回写效果失败: %w", err)
	}
	return nil
}

// GovernanceStats aggregates the per-row governance counters for dashboards.
type GovernanceStats struct {
	Total    int            `json:"total"`
	ByStatus map[string]int `json:"by_status"`
	ByOrigin map[string]int `json:"by_origin"`
	Pinned   int            `json:"pinned"`
	UseCount int            `json:"use_count"`
	Inject   int            `json:"inject_count"`
	Fetch    int            `json:"fetch_count"`
	Cite     int            `json:"cite_count"`
	OK       int            `json:"ok_count"`
	Fail     int            `json:"fail_count"`
}

type governanceRow struct {
	Status      string `json:"status"`
	Origin      string `json:"origin"`
	Pinned      bool   `json:"pinned"`
	UseCount    int    `json:"use_count"`
	InjectCount int    `json:"inject_count"`
	FetchCount  int    `json:"fetch_count"`
	CiteCount   int    `json:"cite_count"`
	OKCount     int    `json:"ok_count"`
	FailCount   int    `json:"fail_count"`
}

// GovernanceStats sums the governance columns across every memory row.
func (m *Memory) GovernanceStats(ctx context.Context) (GovernanceStats, error) {
	rows, err := store.QueryMany[governanceRow](ctx, m.store,
		`SELECT status, origin, pinned, use_count, inject_count, fetch_count,
			cite_count, ok_count, fail_count FROM memory;`, nil)
	if err != nil {
		return GovernanceStats{}, fmt.Errorf("统计记忆失败: %w", err)
	}
	stats := GovernanceStats{ByStatus: map[string]int{}, ByOrigin: map[string]int{}}
	for _, r := range rows {
		stats.Total++
		stats.ByStatus[r.Status]++
		origin := r.Origin
		if origin == "" {
			origin = "human"
		}
		stats.ByOrigin[origin]++
		if r.Pinned {
			stats.Pinned++
		}
		stats.UseCount += r.UseCount
		stats.Inject += r.InjectCount
		stats.Fetch += r.FetchCount
		stats.Cite += r.CiteCount
		stats.OK += r.OKCount
		stats.Fail += r.FailCount
	}
	return stats, nil
}

// Normalize is the canonical form used for hashing and similarity: whitespace
// collapsed (CJK ideographic space included), edges trimmed, lowercased.
// Punctuation is kept on purpose: a rule about "中文标点" and one about "英文标点"
// are different memories.
func Normalize(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsSpace(r) || r == '\u3000' {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteRune(' ')
		}
		space = false
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// Similar reports whether two contents say the same thing closely enough for one
// to supersede the other: identical text, one contained in the other, or a
// character-bigram Jaccard overlap of at least similarThreshold.
//
// Character bigrams are what make this work for Chinese: word tokenizers are
// unavailable offline, but overlapping two-character windows track rewritten
// sentences well enough to catch a restatement.
//
// The error is asymmetric on purpose and the threshold is set towards merging:
// a false merge retires a row into stale, where it stays readable and can be
// adopted again; a missed merge leaves two contradictory rows in every recall,
// which is the failure the plan actually forbids.
func Similar(a, b string) bool {
	x, y := Normalize(a), Normalize(b)
	switch {
	case x == "" || y == "":
		return x == y
	case x == y:
		return true
	}
	// Containment: a short note repeated inside a longer one.
	if strings.Contains(x, y) || strings.Contains(y, x) {
		shorter, longer := len([]rune(x)), len([]rune(y))
		if shorter > longer {
			shorter, longer = longer, shorter
		}
		if float64(shorter)/float64(longer) >= 0.5 {
			return true
		}
	}
	return jaccard(bigrams(x), bigrams(y)) >= similarThreshold
}

// similarThreshold is the bigram overlap at which two notes count as the same
// fact restated. Half the bigrams in common is a restatement or an update of the
// same rule; unrelated rules share almost none.
const similarThreshold = 0.5

func bigrams(s string) map[string]struct{} {
	runes := []rune(s)
	set := make(map[string]struct{}, len(runes))
	if len(runes) < 2 {
		if len(runes) == 1 {
			set[string(runes)] = struct{}{}
		}
		return set
	}
	for i := 0; i+1 < len(runes); i++ {
		set[string(runes[i:i+2])] = struct{}{}
	}
	return set
}

func jaccard(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}
