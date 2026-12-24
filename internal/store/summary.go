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

	// Version is the row sequence number inside the session (摘要行序号),
	// distinct from session.compact_version (上下文版本). Zero for rows written
	// before 0012 or in legacy mode.
	Version int
	// Locked marks the one row that is the locked version of the session.
	// Never decoded as NONE: only the read path uses it.
	Locked bool
	// LockedAt is when the row was locked; nil for backfilled rows and legacy
	// tails.
	LockedAt *time.Time
	// LockedSlot is the unique-index carrier: "<table>:<id>" of the session
	// while locked, empty otherwise.
	LockedSlot string
	// Kind is summary | stub | legacy | "" (NONE before 0012 / legacy rows).
	Kind string
	// StubMap is the frozen tool stub map, seq ascending and unique.
	StubMap []Stub
	// InputHash is sha256 of the folded turns + files for summary rows; empty
	// for stub and legacy rows (written as NONE).
	InputHash string
	// CacheKey is the compression cache key (M2); empty in M1.
	CacheKey string
	// PromptVersion is the PromptVersion constant that wrote the row.
	PromptVersion string
	// WatermarkPct is the safe watermark percent in force for the event.
	WatermarkPct int
	// FilesHash is reserved for M2; empty in M1.
	FilesHash string
	// LegacyTailPending is a read-only marker set by LockedSummary when the
	// row returned is a legacy tail (locked=false, version NONE) that is newer
	// than the locked row and must be adopted before the next event. Never
	// stored.
	LegacyTailPending bool
	// LockedBaseVersion is a read-only marker set by LockedSummary: the
	// version of the locked row (0 when there is none). For a legacy tail it
	// is the old locked row's version, which AdoptLegacyTail needs as its CAS
	// expectation and the report shows as the effective locked row version.
	// Never stored.
	LockedBaseVersion int
}

// Stub is one frozen tool-output placeholder in a locked version's stub map.
type Stub struct {
	Seq  int    `json:"seq"`
	Text string `json:"text"`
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

	Version       *int       `json:"version"`
	Locked        *bool      `json:"locked"`
	LockedAt      *time.Time `json:"locked_at"`
	LockedSlot    *string    `json:"locked_slot"`
	Kind          *string    `json:"kind"`
	StubMap       []Stub     `json:"stub_map"`
	InputHash     *string    `json:"input_hash"`
	CacheKey      *string    `json:"cache_key"`
	PromptVersion *string    `json:"prompt_version"`
	WatermarkPct  *int       `json:"watermark_pct"`
	FilesHash     *string    `json:"files_hash"`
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
	if r.Version != nil {
		out.Version = *r.Version
	}
	if r.Locked != nil {
		out.Locked = *r.Locked
	}
	out.LockedAt = r.LockedAt
	if r.LockedSlot != nil {
		out.LockedSlot = *r.LockedSlot
	}
	if r.Kind != nil {
		out.Kind = *r.Kind
	}
	out.StubMap = r.StubMap
	if r.InputHash != nil {
		out.InputHash = *r.InputHash
	}
	if r.CacheKey != nil {
		out.CacheKey = *r.CacheKey
	}
	if r.PromptVersion != nil {
		out.PromptVersion = *r.PromptVersion
	}
	if r.WatermarkPct != nil {
		out.WatermarkPct = *r.WatermarkPct
	}
	if r.FilesHash != nil {
		out.FilesHash = *r.FilesHash
	}
	return out
}

// summaryColumns is the projection read by every a summary path that needs
// the locked-version fields (LatestSummary keeps the old column list so its
// behaviour under legacy mode is unchanged).
const summaryColumns = `id, session, from_seq, to_seq, content, turns, focus, model, supersedes, created_at,
		version, locked, locked_at, locked_slot, kind, stub_map, input_hash, cache_key, prompt_version, watermark_pct, files_hash`

// LatestSummary returns the newest summary of a session. found is false when
// the session has never been compacted, which is not an error.
func (s *Store) LatestSummary(ctx context.Context, sessionID string) (Summary, bool, error) {
	rows, err := list[summaryRow](ctx, s.db, `
		SELECT `+summaryColumns+`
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
	// legacy mode writes rows the locked-version read path must recognise as a
	// legacy tail (locked=false and version NONE), so locked is explicit.
	sets = append(sets, `locked = $locked`)
	vars["locked"] = false
	if sum.Kind != "" {
		sets = append(sets, `kind = $kind`)
		vars["kind"] = sum.Kind
	}
	if sum.PromptVersion != "" {
		sets = append(sets, `prompt_version = $promptVersion`)
		vars["promptVersion"] = sum.PromptVersion
	}
	if sum.WatermarkPct > 0 {
		sets = append(sets, `watermark_pct = $watermarkPct`)
		vars["watermarkPct"] = sum.WatermarkPct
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
