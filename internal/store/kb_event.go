package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

// KBEvent is one entry in the append-only knowledge-base event stream. It is
// written before a mutation (fail-closed) and best-effort after reads, so the
// stream is the source of truth for who touched the KB and what came out.
type KBEvent struct {
	ID         string
	TS         time.Time
	Kind       string
	Tool       string
	Origin     string
	SessionID  string
	TurnID     string
	BotKey     string
	WorkItemID string
	StageRunID string
	DispatchID string
	Query      string
	TargetIDs  []string
	HitIDs     []string
	Payload    map[string]any
	Outcome    string
	LatencyMS  int
}

type kbEventRow struct {
	ID         *models.RecordID `json:"id,omitempty"`
	TS         time.Time        `json:"ts"`
	Kind       string           `json:"kind"`
	Tool       string           `json:"tool"`
	Origin     string           `json:"origin"`
	SessionID  string           `json:"session_id"`
	TurnID     string           `json:"turn_id"`
	BotKey     string           `json:"bot_key"`
	WorkItemID string           `json:"work_item_id"`
	StageRunID string           `json:"stage_run_id"`
	DispatchID string           `json:"dispatch_id"`
	Query      string           `json:"query"`
	TargetIDs  []string         `json:"target_ids"`
	HitIDs     []string         `json:"hit_ids"`
	Payload    map[string]any   `json:"payload"`
	Outcome    string           `json:"outcome"`
	LatencyMS  int              `json:"latency_ms"`
}

func (r kbEventRow) event() KBEvent {
	return KBEvent{
		ID: recordID(r.ID), TS: r.TS, Kind: r.Kind, Tool: r.Tool, Origin: r.Origin,
		SessionID: r.SessionID, TurnID: r.TurnID, BotKey: r.BotKey,
		WorkItemID: r.WorkItemID, StageRunID: r.StageRunID, DispatchID: r.DispatchID,
		Query: r.Query, TargetIDs: nonNilStrings(r.TargetIDs), HitIDs: nonNilStrings(r.HitIDs),
		Payload: r.Payload, Outcome: r.Outcome, LatencyMS: r.LatencyMS,
	}
}

func nonNilStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// InsertKBEvent appends one event and returns its record id.
func (s *Store) InsertKBEvent(ctx context.Context, ev KBEvent) (string, error) {
	targets := ev.TargetIDs
	if targets == nil {
		targets = []string{}
	}
	hits := ev.HitIDs
	if hits == nil {
		hits = []string{}
	}
	rows, err := list[kbEventRow](ctx, s.db, `
		CREATE kb_event SET ts = IF $hasTS THEN $ts ELSE time::now() END,
			kind = $kind, tool = $tool, origin = $origin, session_id = $sessionID,
			turn_id = $turnID, bot_key = $botKey, work_item_id = $workItemID,
			stage_run_id = $stageRunID, dispatch_id = $dispatchID, query = $query,
			target_ids = $targets, hit_ids = $hits,
			payload = IF $hasPayload THEN $payload ELSE NONE END,
			outcome = $outcome, latency_ms = $latency RETURN id;`,
		map[string]any{
			"hasTS": !ev.TS.IsZero(), "ts": ev.TS,
			"kind": ev.Kind, "tool": ev.Tool, "origin": ev.Origin,
			"sessionID": ev.SessionID, "turnID": ev.TurnID, "botKey": ev.BotKey,
			"workItemID": ev.WorkItemID, "stageRunID": ev.StageRunID, "dispatchID": ev.DispatchID,
			"query": ev.Query, "targets": targets, "hits": hits,
			"hasPayload": len(ev.Payload) > 0, "payload": flexibleMap(ev.Payload),
			"outcome": ev.Outcome, "latency": ev.LatencyMS,
		})
	if err != nil {
		return "", fmt.Errorf("写入 kb_event 失败: %w", err)
	}
	if len(rows) == 0 {
		return "", fmt.Errorf("写入 kb_event 没有返回记录")
	}
	return recordID(rows[0].ID), nil
}

// KBEventFilter narrows ListKBEvents; zero fields mean no filter.
type KBEventFilter struct {
	Kind      string
	Tool      string
	Origin    string
	SessionID string
	TurnID    string
	TargetID  string
	Since     time.Time
	Limit     int
}

// ListKBEvents returns events newest first.
func (s *Store) ListKBEvents(ctx context.Context, f KBEventFilter) ([]KBEvent, error) {
	conds := []string{"true"}
	vars := map[string]any{}
	if f.Kind != "" {
		conds = append(conds, "kind = $kind")
		vars["kind"] = f.Kind
	}
	if f.Tool != "" {
		conds = append(conds, "tool = $tool")
		vars["tool"] = f.Tool
	}
	if f.Origin != "" {
		conds = append(conds, "origin = $origin")
		vars["origin"] = f.Origin
	}
	if f.SessionID != "" {
		conds = append(conds, "session_id = $sessionID")
		vars["sessionID"] = f.SessionID
	}
	if f.TurnID != "" {
		conds = append(conds, "turn_id = $turnID")
		vars["turnID"] = f.TurnID
	}
	if f.TargetID != "" {
		conds = append(conds, "$target IN target_ids")
		vars["target"] = f.TargetID
	}
	if !f.Since.IsZero() {
		conds = append(conds, "ts >= $since")
		vars["since"] = f.Since
	}
	limit := f.Limit
	if limit <= 0 || limit > 5000 {
		limit = 200
	}
	vars["limit"] = limit
	rows, err := list[kbEventRow](ctx, s.db,
		`SELECT * FROM kb_event WHERE `+strings.Join(conds, " AND ")+
			` ORDER BY ts DESC LIMIT $limit;`, vars)
	if err != nil {
		return nil, fmt.Errorf("查询 kb_event 失败: %w", err)
	}
	out := make([]KBEvent, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.event())
	}
	return out, nil
}
