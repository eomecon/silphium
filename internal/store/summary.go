package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

// Summary is one conversation_summary row: a structured digest of the turns it
// supersedes. Rows are only ever appended; the chain is linked by Supersedes,
// and the original turns stay in the turn table untouched. Compaction changes
// what is sent to the model, never what is stored.
type Summary struct {
	ID         string
	SessionID  string
	FromSeq    int
	ToSeq      int
	Content    string
	Turns      int
	Focus      string
	Model      string
	Supersedes string
	CreatedAt  time.Time
}

// summaryRow mirrors the conversation_summary table as it is selected.
type summaryRow struct {
	ID         *models.RecordID `json:"id,omitempty"`
	Session    *models.RecordID `json:"session"`
	FromSeq    int              `json:"from_seq"`
	ToSeq      int              `json:"to_seq"`
	Content    string           `json:"content"`
	Turns      int              `json:"turns"`
	Focus      *string          `json:"focus"`
	Model      string           `json:"model"`
	Supersedes *models.RecordID `json:"supersedes"`
	CreatedAt  time.Time        `json:"created_at"`
}

func (r summaryRow) summary() Summary {
	out := Summary{
		ID:        recordID(r.ID),
		SessionID: recordID(r.Session),
		FromSeq:   r.FromSeq,
		ToSeq:     r.ToSeq,
		Content:   r.Content,
		Turns:     r.Turns,
		Model:     r.Model,
		CreatedAt: r.CreatedAt,
	}
	if r.Focus != nil {
		out.Focus = *r.Focus
	}
	if r.Supersedes != nil {
		out.Supersedes = recordID(r.Supersedes)
	}
	return out
}

// LatestSummary returns the newest summary of a session. found is false when
// the session has never been compacted, which is not an error.
func (s *Store) LatestSummary(ctx context.Context, sessionID string) (Summary, bool, error) {
	rows, err := list[summaryRow](ctx, s.db, `
		SELECT id, session, from_seq, to_seq, content, turns, focus, model, supersedes, created_at
		FROM conversation_summary
		WHERE session = type::record($sid)
		ORDER BY to_seq DESC, created_at DESC LIMIT 1;`,
		map[string]any{"sid": sessionID})
	if err != nil {
		return Summary{}, false, fmt.Errorf("读取会话摘要失败: %w", err)
	}
	if len(rows) == 0 {
		return Summary{}, false, nil
	}
	return rows[0].summary(), true, nil
}

// AppendSummary writes one summary row and returns it. It is append-only by
// design: the previous summary is linked, never rewritten, so the chain stays
// auditable and /history can show what was compressed under which focus.
func (s *Store) AppendSummary(ctx context.Context, sessionID string, sum Summary) (Summary, error) {
	sets := []string{
		`session = type::record($sid)`,
		`from_seq = $from`,
		`to_seq = $to`,
		`content = $content`,
		`turns = $turns`,
		`model = $model`,
		`created_at = time::now()`,
	}
	vars := map[string]any{
		"sid":     sessionID,
		"from":    sum.FromSeq,
		"to":      sum.ToSeq,
		"content": sum.Content,
		"turns":   sum.Turns,
		"model":   sum.Model,
	}
	if focus := strings.TrimSpace(sum.Focus); focus != "" {
		sets = append(sets, `focus = $focus`)
		vars["focus"] = focus
	}
	if sum.Supersedes != "" {
		sets = append(sets, `supersedes = type::record($supersedes)`)
		vars["supersedes"] = sum.Supersedes
	}

	rows, err := list[summaryRow](ctx, s.db,
		`CREATE conversation_summary SET `+strings.Join(sets, ", ")+`;`, vars)
	if err != nil {
		return Summary{}, fmt.Errorf("写入会话摘要失败: %w", err)
	}
	if len(rows) == 0 {
		return Summary{}, fmt.Errorf("写入会话摘要没有返回记录")
	}
	return rows[0].summary(), nil
}

// ReplayTurns returns every replayable turn of a session in seq order.
//
// Conversation compaction needs the whole session, not the newest N: the cut
// point is decided by a token budget, and the oldest turns are exactly the ones
// a rolling summary has to absorb. Interrupted replies stay out, as everywhere
// else in context assembly.
func (s *Store) ReplayTurns(ctx context.Context, sessionID string) ([]Turn, error) {
	rows, err := list[turnRow](ctx, s.db, `
		SELECT id, session, seq, role, content, interrupted, created_at
		FROM turn
		WHERE session = type::record($sid) AND interrupted = false
		ORDER BY seq ASC;`,
		map[string]any{"sid": sessionID})
	if err != nil {
		return nil, err
	}
	turns := make([]Turn, 0, len(rows))
	for _, row := range rows {
		turns = append(turns, row.turn())
	}
	return turns, nil
}
