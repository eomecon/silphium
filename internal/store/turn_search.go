package store

import (
	"context"
	"fmt"
	"strings"

	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

// TurnHit is one turn matched by a full-text search over the conversation.
//
// A hit is a row of the turn table, never a reconstructed summary: compaction
// changes what is sent to the model, not what the database holds, so the raw
// text of a folded-away turn is still here and searchable.
type TurnHit struct {
	SessionID string
	Seq       int
	Role      string
	Content   string
	Score     float64
}

// turnHitRow mirrors the selected columns, including the BM25 score.
type turnHitRow struct {
	ID      *models.RecordID `json:"id,omitempty"`
	Session *models.RecordID `json:"session"`
	Seq     int              `json:"seq"`
	Role    string           `json:"role"`
	Content string           `json:"content"`
	Score   float64          `json:"score"`
}

// SearchTurns runs a full-text search over the turn table, reusing the zh
// analyzer index (turn_content_ft, schema/0001). It is the read path behind the
// search_turns tool: the way the model gets back raw text that compaction folded
// away.
//
// A whole question is not a phrase, and FULLTEXT ANDs the terms of one query
// string, so the text is segmented with the index's own analyzer and the terms
// are OR'd — the same approach Recall uses for memories. Filters are optional:
// sessionID narrows to one conversation, fromSeq/toSeq to a turn range, role to
// user or assistant. An empty sessionID searches every session, which only a
// tool that wants a cross-session lookup would ask for.
func (s *Store) SearchTurns(ctx context.Context, sessionID, query string, fromSeq, toSeq int, role string, limit int) ([]TurnHit, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 5
	}

	terms, err := s.analyzeText(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("分词失败: %w", err)
	}

	vars := map[string]any{"limit": limit}
	predicates := make([]string, 0, len(terms))
	for i, term := range terms {
		key := fmt.Sprintf("t%d", i)
		predicates = append(predicates, "content @@ $"+key)
		vars[key] = term
	}
	where := []string{"(" + strings.Join(predicates, " OR ") + ")"}
	if sessionID != "" {
		where = append(where, "session = type::record($sid)")
		vars["sid"] = sessionID
	}
	if fromSeq > 0 {
		where = append(where, "seq >= $from")
		vars["from"] = fromSeq
	}
	if toSeq > 0 {
		where = append(where, "seq <= $to")
		vars["to"] = toSeq
	}
	if role != "" {
		where = append(where, "role = $role")
		vars["role"] = role
	}

	sql := `SELECT id, session, seq, role, content, search::score(1) AS score FROM turn
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY score DESC, seq ASC LIMIT $limit;`
	rows, err := list[turnHitRow](ctx, s.db, sql, vars)
	if err != nil {
		return nil, fmt.Errorf("检索对话失败: %w", err)
	}

	hits := make([]TurnHit, 0, len(rows))
	for _, row := range rows {
		hits = append(hits, TurnHit{
			SessionID: recordID(row.Session),
			Seq:       row.Seq,
			Role:      row.Role,
			Content:   row.Content,
			Score:     row.Score,
		})
	}
	return hits, nil
}

// analyzeText splits a query with the analyzer the FULLTEXT index uses, so the
// terms handed to the search are the terms that were indexed. Single-rune
// fragments carry no signal and are dropped; if nothing usable is left the raw
// text is searched instead. Mirrors memory's analyzer because it is the same
// index and the same failure mode.
func (s *Store) analyzeText(ctx context.Context, text string) ([]string, error) {
	tokens, err := QueryMany[string](ctx, s, `RETURN search::analyze('zh', $text);`, map[string]any{"text": text})
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(tokens))
	const maxTerms = 8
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
