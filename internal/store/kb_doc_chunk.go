package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/kbchunk"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

// KBDocChunkMatch is one doc_chunk row that matched a search query, together
// with its BM25 score. It is attached to the parent document as a hit.
type KBDocChunkMatch struct {
	ID      string
	Index   int
	Heading string
	Offset  int
	Text    string
	Score   float64
}

// KBDocHit is a document search result. Chunks holds the matching chunks (best
// first); a title-only match has no chunks and a positive TitleScore. Score is
// the reciprocal-rank-fusion score used to order documents across the title
// and chunk signals.
type KBDocHit struct {
	Doc        KBDoc
	Chunks     []KBDocChunkMatch
	TitleScore float64
	ChunkScore float64
	Score      float64
}

// ReplaceKBDocChunks re-chunks a body and swaps the document's doc_chunk rows
// inside one transaction. It sets doc.chunked = true even for an empty body so
// the lazy backfill does not revisit the document on every search.
func (s *Store) ReplaceKBDocChunks(ctx context.Context, docID, body string) error {
	id := docRef(docID)
	if id == "" {
		return errors.New("同步文档块缺少 id")
	}
	chunks := kbchunk.Split(body)
	rows := make([]map[string]any, 0, len(chunks))
	for _, c := range chunks {
		rows = append(rows, map[string]any{
			"idx": c.Index, "text": c.Text, "heading": c.Heading, "offset": c.Offset,
		})
	}
	vars := map[string]any{"id": id, "rows": rows}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION`, Vars: vars},
		{SQL: `DELETE doc_chunk WHERE doc = type::record($id)`, Vars: vars},
		{SQL: `FOR $r IN $rows { CREATE doc_chunk SET doc = type::record($id), idx = $r.idx, text = $r.text, heading = $r.heading, offset = $r.offset; }`, Vars: vars},
		{SQL: `UPDATE type::record($id) SET chunked = true`, Vars: vars},
		{SQL: `COMMIT TRANSACTION`, Vars: vars},
	}
	if err := QueryRaw(ctx, s, &queries); err != nil {
		return fmt.Errorf("写入文档块失败: %w", err)
	}
	if err := txFailure(queries); err != nil {
		return fmt.Errorf("写入文档块失败: %w", err)
	}
	return nil
}

// DeleteKBDocChunks removes a document's chunks and marks it unchunked. It is
// used when a document is forgotten; restoring rebuilds the chunks.
func (s *Store) DeleteKBDocChunks(ctx context.Context, docID string) error {
	id := docRef(docID)
	if id == "" {
		return errors.New("删除文档块缺少 id")
	}
	vars := map[string]any{"id": id}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION`, Vars: vars},
		{SQL: `DELETE doc_chunk WHERE doc = type::record($id)`, Vars: vars},
		{SQL: `UPDATE type::record($id) SET chunked = false`, Vars: vars},
		{SQL: `COMMIT TRANSACTION`, Vars: vars},
	}
	if err := QueryRaw(ctx, s, &queries); err != nil {
		return fmt.Errorf("删除文档块失败: %w", err)
	}
	if err := txFailure(queries); err != nil {
		return fmt.Errorf("删除文档块失败: %w", err)
	}
	return nil
}

// ensureKBDocChunks lazily chunks documents that predate doc_chunk (or were
// written without chunking). Old databases therefore become searchable by
// chunk without a data migration.
func (s *Store) ensureKBDocChunks(ctx context.Context) error {
	type row struct {
		ID   *models.RecordID `json:"id"`
		Body string           `json:"body"`
	}
	for {
		rows, err := list[row](ctx, s.db,
			`SELECT id, body FROM doc WHERE chunked = false AND status != 'deleted' LIMIT 100;`, nil)
		if err != nil {
			return fmt.Errorf("查找未分块文档失败: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		for _, r := range rows {
			if err := s.ReplaceKBDocChunks(ctx, recordID(r.ID), r.Body); err != nil {
				return err
			}
		}
	}
}

// SearchKBDocHits searches document titles and document chunks. Title matches
// use doc_title_ft; body matches use doc_chunk_text_ft so the returned hit
// names the matching chunk (parent doc id, chunk index, heading, rune offset,
// text). The two signals are fused with reciprocal rank fusion.
func (s *Store) SearchKBDocHits(ctx context.Context, query string, f KBDocFilter) ([]KBDocHit, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("搜索关键词不能为空")
	}
	if err := s.ensureKBDocChunks(ctx); err != nil {
		return nil, err
	}
	terms, err := s.analyzeText(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("分析文档检索词失败: %w", err)
	}
	limit, offset := f.bounds()
	candidate := offset + limit

	// --- title matches ------------------------------------------------------
	titleConds, titleVars := f.conditions()
	titlePreds := fulltextPredicates("title", terms, titleVars)
	conds := make([]string, 0, len(titleConds)+1)
	conds = append(conds, `(`+strings.Join(titlePreds, " OR ")+`)`)
	conds = append(conds, titleConds...)
	titleVars["limit"] = candidate
	titleRows, err := list[kbDocRow](ctx, s.db,
		`SELECT `+kbDocFields+`, search::score(1) AS score FROM doc WHERE `+
			strings.Join(conds, " AND ")+
			` ORDER BY score DESC, created_at DESC LIMIT $limit;`, titleVars)
	if err != nil {
		return nil, fmt.Errorf("检索文档失败: %w", err)
	}

	// --- chunk matches ------------------------------------------------------
	chunkConds, chunkVars := chunkFilterConditions(f)
	chunkPreds := fulltextPredicates("text", terms, chunkVars)
	cconds := make([]string, 0, len(chunkConds)+1)
	cconds = append(cconds, `(`+strings.Join(chunkPreds, " OR ")+`)`)
	cconds = append(cconds, chunkConds...)
	chunkLimit := candidate * 3
	if chunkLimit < 20 {
		chunkLimit = 20
	}
	if chunkLimit > maxListLimit {
		chunkLimit = maxListLimit
	}
	chunkVars["limit"] = chunkLimit
	chunkRows, err := list[kbDocChunkHitRow](ctx, s.db,
		`SELECT id, doc, idx, heading, offset, text, search::score(1) AS score FROM doc_chunk WHERE `+
			strings.Join(cconds, " AND ")+` ORDER BY score DESC LIMIT $limit;`, chunkVars)
	if err != nil {
		return nil, fmt.Errorf("检索文档块失败: %w", err)
	}

	// Fetch parents that were not part of the title results.
	docMap := make(map[string]KBDoc, len(titleRows)+len(chunkRows))
	for _, r := range titleRows {
		d := r.doc()
		docMap[d.ID] = d
	}
	missing := make([]string, 0)
	seen := make(map[string]bool, len(chunkRows))
	for _, r := range chunkRows {
		did := recordID(r.Doc)
		if did == "" || seen[did] {
			continue
		}
		seen[did] = true
		if _, ok := docMap[did]; !ok {
			missing = append(missing, did)
		}
	}
	if len(missing) > 0 {
		parents, err := s.getKBDocsByIDs(ctx, missing)
		if err != nil {
			return nil, err
		}
		for id, d := range parents {
			docMap[id] = d
		}
	}

	// --- fuse ---------------------------------------------------------------
	type builder struct {
		hit        KBDocHit
		chunkRank  int
		titleRank  int
		chunkOrder int
	}
	const maxChunksPerDoc = 3
	builders := make(map[string]*builder)
	var order []string
	chunkRank, titleRank := 0, 0
	for _, r := range chunkRows {
		did := recordID(r.Doc)
		doc, ok := docMap[did]
		if !ok {
			continue // parent vanished between the two queries
		}
		b := builders[did]
		if b == nil {
			b = &builder{hit: KBDocHit{Doc: doc}, chunkRank: chunkRank, titleRank: -1, chunkOrder: len(order)}
			chunkRank++
			builders[did] = b
			order = append(order, did)
		}
		if len(b.hit.Chunks) < maxChunksPerDoc {
			b.hit.Chunks = append(b.hit.Chunks, KBDocChunkMatch{
				ID: recordID(r.ID), Index: r.Index, Heading: r.Heading,
				Offset: r.Offset, Text: r.Text, Score: r.Score,
			})
		}
		if r.Score > b.hit.ChunkScore {
			b.hit.ChunkScore = r.Score
		}
	}
	for _, r := range titleRows {
		did := recordID(r.ID)
		if did == "" {
			continue
		}
		if _, ok := docMap[did]; !ok {
			docMap[did] = r.doc()
		}
		b := builders[did]
		if b == nil {
			b = &builder{hit: KBDocHit{Doc: docMap[did]}, chunkRank: -1, titleRank: titleRank, chunkOrder: len(order)}
			titleRank++
			builders[did] = b
			order = append(order, did)
		} else if b.titleRank < 0 {
			b.titleRank = titleRank
			titleRank++
		}
		b.hit.TitleScore = r.Score
	}

	const rrfK = 60.0
	for _, b := range builders {
		if b.chunkRank >= 0 {
			b.hit.Score += 1.0 / (rrfK + float64(b.chunkRank))
		}
		if b.titleRank >= 0 {
			b.hit.Score += 1.0 / (rrfK + float64(b.titleRank))
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := builders[order[i]].hit, builders[order[j]].hit
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.ChunkScore != b.ChunkScore {
			return a.ChunkScore > b.ChunkScore
		}
		if a.TitleScore != b.TitleScore {
			return a.TitleScore > b.TitleScore
		}
		if !a.Doc.CreatedAt.Equal(b.Doc.CreatedAt) {
			return a.Doc.CreatedAt.After(b.Doc.CreatedAt)
		}
		return a.Doc.ID < b.Doc.ID
	})

	if offset >= len(order) {
		return []KBDocHit{}, nil
	}
	end := offset + limit
	if end > len(order) {
		end = len(order)
	}
	page := order[offset:end]
	out := make([]KBDocHit, 0, len(page))
	for _, did := range page {
		out = append(out, builders[did].hit)
	}
	return out, nil
}

type kbDocChunkHitRow struct {
	ID      *models.RecordID `json:"id"`
	Doc     *models.RecordID `json:"doc"`
	Index   int              `json:"idx"`
	Heading string           `json:"heading"`
	Offset  int              `json:"offset"`
	Text    string           `json:"text"`
	Score   float64          `json:"score"`
}

func fulltextPredicates(field string, terms []string, vars map[string]any) []string {
	out := make([]string, 0, len(terms))
	for i, term := range terms {
		key := fmt.Sprintf("t%d", i)
		vars[key] = term
		out = append(out, field+" @@ $"+key)
	}
	return out
}

// chunkFilterConditions mirrors KBDocFilter.conditions for a query whose rows
// are doc_chunk records linked to their parent doc.
func chunkFilterConditions(f KBDocFilter) ([]string, map[string]any) {
	var conds []string
	vars := map[string]any{}
	switch f.Status {
	case "all":
		// no status filter
	case "":
		conds = append(conds, `doc.status != 'deleted'`)
	default:
		conds = append(conds, `doc.status = $status`)
		vars["status"] = f.Status
	}
	if f.Scope != "" {
		conds = append(conds, `doc.scope = $scope`)
		vars["scope"] = f.Scope
	}
	if f.ProjectID != "" {
		conds = append(conds, `doc.project = type::record($project)`)
		vars["project"] = f.ProjectID
	}
	return conds, vars
}

func (s *Store) getKBDocsByIDs(ctx context.Context, ids []string) (map[string]KBDoc, error) {
	out := make(map[string]KBDoc, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	vars := map[string]any{}
	refs := make([]string, 0, len(ids))
	for i, id := range ids {
		key := fmt.Sprintf("d%d", i)
		vars[key] = docRef(id)
		refs = append(refs, "type::record($"+key+")")
	}
	rows, err := list[kbDocRow](ctx, s.db,
		`SELECT `+kbDocFields+` FROM doc WHERE id IN [`+strings.Join(refs, ", ")+`];`, vars)
	if err != nil {
		return nil, fmt.Errorf("读取命中块所属文档失败: %w", err)
	}
	for _, r := range rows {
		d := r.doc()
		out[d.ID] = d
	}
	return out, nil
}

// KBDocChunk is a stored chunk row, for inspection and tests.
type KBDocChunk struct {
	ID        string
	DocID     string
	Index     int
	Text      string
	Heading   string
	Offset    int
	CreatedAt time.Time
}

const kbDocChunkFields = `id, doc, idx, text, heading, offset, created_at`

type kbDocChunkRow struct {
	ID        *models.RecordID `json:"id"`
	Doc       *models.RecordID `json:"doc"`
	Index     int              `json:"idx"`
	Text      string           `json:"text"`
	Heading   string           `json:"heading"`
	Offset    int              `json:"offset"`
	CreatedAt time.Time        `json:"created_at"`
}

func (r kbDocChunkRow) chunk() KBDocChunk {
	return KBDocChunk{
		ID: recordID(r.ID), DocID: recordID(r.Doc), Index: r.Index,
		Text: r.Text, Heading: r.Heading, Offset: r.Offset, CreatedAt: r.CreatedAt,
	}
}

// ListKBDocChunks returns a document's chunks ordered by index.
func (s *Store) ListKBDocChunks(ctx context.Context, docID string) ([]KBDocChunk, error) {
	rows, err := list[kbDocChunkRow](ctx, s.db,
		`SELECT `+kbDocChunkFields+` FROM doc_chunk WHERE doc = type::record($doc) ORDER BY idx ASC;`,
		map[string]any{"doc": docRef(docID)})
	if err != nil {
		return nil, fmt.Errorf("列出文档块失败: %w", err)
	}
	out := make([]KBDocChunk, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.chunk())
	}
	return out, nil
}
