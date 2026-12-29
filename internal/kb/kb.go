// Package kb is the governance service behind the built-in knowledge-base MCP
// server and the web KB API. Every mutation writes a fail-closed kb_event
// before touching memory, so who/when/why is auditable and reversible.
package kb

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/memory"
	"github.com/eomecon/silphium/internal/store"
)

const (
	maxContentRunes     = 8000
	maxMutationsPerTurn = 20
	defaultRecallLimit  = 5
	maxListLimit        = 500
	defaultStaleAgeDays = 30
	defaultStatsDays    = 7
	maxStatsDays        = 180
	auditStringMaxRunes = 2000
)

var mutationKinds = map[string]bool{
	"propose": true, "adopt": true, "drop": true, "edit": true, "merge": true,
	"pin": true, "unpin": true, "forget": true, "restore": true, "tidy": true,
	"maintain": true,
	"doc_save": true, "doc_forget": true, "doc_restore": true,
	"attach_import": true, "project_save": true,
}

// Service exposes all KB governance tools. It is safe for concurrent use.
type Service struct {
	store *store.Store
	mem   *memory.Memory
}

func New(st *store.Store, opts ...memory.Option) *Service {
	return &Service{store: st, mem: memory.New(st, opts...)}
}

// Memory exposes the underlying memory store for callers (e.g. web API) that
// need direct read access.
func (s *Service) Store() *store.Store { return s.store }

// ItemView is the JSON shape of one memory row in tool results.
type ItemView struct {
	ID             string     `json:"id"`
	Scope          string     `json:"scope"`
	Type           string     `json:"type"`
	Content        string     `json:"content"`
	Status         string     `json:"status"`
	Rev            int        `json:"rev"`
	Origin         string     `json:"origin"`
	AdoptedBy      string     `json:"adopted_by,omitempty"`
	Pinned         bool       `json:"pinned"`
	Importance     float64    `json:"importance"`
	SourceTurn     string     `json:"source_turn,omitempty"`
	SourceSession  string     `json:"source_session,omitempty"`
	SourceSeq      int        `json:"source_seq,omitempty"`
	SourceTask     string     `json:"source_task,omitempty"`
	Tags           []string   `json:"tags,omitempty"`
	UseCount       int        `json:"use_count"`
	InjectCount    int        `json:"inject_count"`
	FetchCount     int        `json:"fetch_count"`
	CiteCount      int        `json:"cite_count"`
	OKCount        int        `json:"ok_count"`
	FailCount      int        `json:"fail_count"`
	CreatedAt      time.Time  `json:"created_at"`
	LastUsedAt     *time.Time `json:"last_used_at,omitempty"`
	LastAccessedAt *time.Time `json:"last_accessed_at,omitempty"`
}

func itemView(it core.Item) ItemView {
	return ItemView{
		ID: it.ID, Scope: it.Scope, Type: it.Type, Content: it.Content, Status: it.Status,
		Rev: it.Rev, Origin: it.Origin, AdoptedBy: it.AdoptedBy, Pinned: it.Pinned,
		Importance: it.Importance, SourceTurn: it.SourceTurn, SourceSession: it.SourceSession,
		SourceSeq: it.SourceSeq, SourceTask: it.SourceTask, Tags: it.Tags,
		UseCount: it.UseCount, InjectCount: it.InjectCount, FetchCount: it.FetchCount,
		CiteCount: it.CiteCount, OKCount: it.OKCount, FailCount: it.FailCount,
		CreatedAt: it.CreatedAt, LastUsedAt: it.LastUsedAt, LastAccessedAt: it.LastAccessedAt,
	}
}

func itemViews(items []core.Item) []ItemView {
	out := make([]ItemView, 0, len(items))
	for _, it := range items {
		out = append(out, itemView(it))
	}
	return out
}

// EventView is the JSON shape of one kb_event row.
type EventView struct {
	ID         string         `json:"id"`
	TS         time.Time      `json:"ts"`
	Kind       string         `json:"kind"`
	Tool       string         `json:"tool"`
	Origin     string         `json:"origin"`
	SessionID  string         `json:"session_id,omitempty"`
	TurnID     string         `json:"turn_id,omitempty"`
	BotKey     string         `json:"bot_key,omitempty"`
	WorkItemID string         `json:"work_item_id,omitempty"`
	StageRunID string         `json:"stage_run_id,omitempty"`
	DispatchID string         `json:"dispatch_id,omitempty"`
	Query      string         `json:"query,omitempty"`
	TargetIDs  []string       `json:"target_ids,omitempty"`
	HitIDs     []string       `json:"hit_ids,omitempty"`
	Payload    map[string]any `json:"payload,omitempty"`
	Outcome    string         `json:"outcome"`
	LatencyMS  int            `json:"latency_ms"`
}

func eventView(ev store.KBEvent) EventView {
	return EventView{
		ID: ev.ID, TS: ev.TS, Kind: ev.Kind, Tool: ev.Tool, Origin: ev.Origin,
		SessionID: ev.SessionID, TurnID: ev.TurnID, BotKey: ev.BotKey,
		WorkItemID: ev.WorkItemID, StageRunID: ev.StageRunID, DispatchID: ev.DispatchID,
		Query: ev.Query, TargetIDs: ev.TargetIDs, HitIDs: ev.HitIDs,
		Payload: ev.Payload, Outcome: ev.Outcome, LatencyMS: ev.LatencyMS,
	}
}

// ---- attribution helpers --------------------------------------------------

func originOf(a driver.Actor) string {
	switch {
	case a.SessionID != "":
		return "chat"
	case a.WorkItemID != "" || a.StageRunID != "" || a.DispatchID != "":
		return "sdlc"
	default:
		return "direct"
	}
}

func actorLabel(a driver.Actor) string {
	return "agent:" + originOf(a)
}

func (s *Service) baseEvent(actor driver.Actor, kind string) store.KBEvent {
	return eventFor(actor, kind, "kb_"+kind)
}

func (s *Service) logRead(ctx context.Context, ev store.KBEvent, start time.Time) {
	ev.Outcome = "ok"
	ev.LatencyMS = int(time.Since(start).Milliseconds())
	_, _ = s.store.InsertKBEvent(ctx, ev)
}

func (s *Service) logError(ctx context.Context, ev store.KBEvent, args map[string]any, reason string, err error) {
	ev.Kind = ev.Kind + "_error"
	ev.Outcome = "error"
	ev.Payload = map[string]any{
		"error":  truncateRunes(err.Error(), auditStringMaxRunes),
		"args":   auditArgs(args),
		"reason": truncateRunes(reason, 500),
	}
	_, _ = s.store.InsertKBEvent(ctx, ev)
}

func mutationPayload(args map[string]any, reason string, undo map[string]any) map[string]any {
	payload := map[string]any{
		"args":   auditArgs(args),
		"reason": truncateRunes(reason, 500),
	}
	if undo != nil {
		payload["undo"] = undo
	}
	return payload
}

func auditArgs(args map[string]any) map[string]any {
	out := make(map[string]any, len(args))
	for k, v := range args {
		if k == "reason" {
			continue
		}
		if s, ok := v.(string); ok {
			out[k] = truncateRunes(s, auditStringMaxRunes)
			continue
		}
		out[k] = v
	}
	return out
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max])
}

func requireReason(args map[string]any) (string, error) {
	reason := strings.TrimSpace(strArg(args, "reason"))
	if reason == "" {
		return "", errors.New("缺少 reason：治理变更必须写明原因")
	}
	return truncateRunes(reason, 500), nil
}

func (s *Service) checkMutationCap(ctx context.Context, actor driver.Actor) error {
	if actor.TurnID == "" {
		return nil
	}
	events, err := s.store.ListKBEvents(ctx, store.KBEventFilter{TurnID: actor.TurnID, Limit: 500})
	if err != nil {
		return fmt.Errorf("检查本轮治理配额失败: %w", err)
	}
	n := 0
	for _, ev := range events {
		if ev.Outcome != "ok" || !mutationKinds[ev.Kind] {
			continue
		}
		if ev.Kind == "tidy" || ev.Kind == "maintain" {
			if apply, ok := ev.Payload["apply"].(bool); ok && !apply {
				continue
			}
		}
		n++
	}
	if n >= maxMutationsPerTurn {
		return fmt.Errorf("单轮治理变更已达上限 %d，请先让用户确认", maxMutationsPerTurn)
	}
	return nil
}

// gate writes the fail-closed audit event. If the event cannot be written the
// mutation must not run.
func (s *Service) gate(ctx context.Context, ev store.KBEvent) error {
	if ev.Outcome == "" {
		ev.Outcome = "ok"
	}
	if _, err := s.store.InsertKBEvent(ctx, ev); err != nil {
		return fmt.Errorf("治理审计事件写入失败，操作未执行: %w", err)
	}
	return nil
}

func (s *Service) checkRev(ctx context.Context, id string, rev int) error {
	if rev <= 0 {
		return nil
	}
	item, err := s.mem.Get(ctx, id)
	if err != nil {
		return err
	}
	if item.Rev != rev {
		return fmt.Errorf("版本冲突：%s 当前 rev=%d，调用方 rev=%d，请重新读取后再试", id, item.Rev, rev)
	}
	return nil
}

func (s *Service) itemMap(ctx context.Context, id string) map[string]any {
	if item, err := s.mem.Get(ctx, id); err == nil {
		return map[string]any{"id": item.ID, "item": itemView(item)}
	}
	return map[string]any{"id": id}
}

func validScope(scope string) bool {
	return scope == "person" || scope == "project"
}

// ---- argument helpers -----------------------------------------------------

func strArg(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case fmt.Stringer:
		return strings.TrimSpace(t.String())
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", v))
	}
}

func intArg(args map[string]any, key string) int {
	v, ok := args[key]
	if !ok || v == nil {
		return 0
	}
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	default:
		return 0
	}
}

func boolArg(args map[string]any, key string) bool {
	v, ok := args[key]
	if !ok || v == nil {
		return false
	}
	if b, ok := v.(bool); ok {
		return b
	}
	if s, ok := v.(string); ok {
		return s == "true" || s == "1"
	}
	return false
}

func stringsArg(args map[string]any, key string) []string {
	v, ok := args[key]
	if !ok || v == nil {
		return nil
	}
	switch t := v.(type) {
	case []string:
		return trimNonEmpty(t)
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return trimNonEmpty(out)
	case string:
		if t == "" {
			return nil
		}
		return trimNonEmpty(strings.Split(t, ","))
	default:
		return nil
	}
}

func trimNonEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func revsArg(args map[string]any) map[string]int {
	out := map[string]int{}
	raw, ok := args["revs"]
	if !ok || raw == nil {
		return out
	}
	if m, ok := raw.(map[string]any); ok {
		for id, v := range m {
			switch t := v.(type) {
			case float64:
				out[id] = int(t)
			case int:
				out[id] = t
			}
		}
	}
	return out
}

// ---- read tools -----------------------------------------------------------

func (s *Service) search(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	query := strArg(args, "query")
	if query == "" {
		return nil, errors.New("缺少 query")
	}
	scopes := stringsArg(args, "scopes")
	if scope := strArg(args, "scope"); scope != "" {
		if !validScope(scope) {
			return nil, fmt.Errorf("未知 scope：%s（支持 person / project）", scope)
		}
		scopes = []string{scope}
	}
	if len(scopes) == 0 {
		scopes = []string{"person", "project"}
	}
	for _, sc := range scopes {
		if !validScope(sc) {
			return nil, fmt.Errorf("未知 scope：%s（支持 person / project）", sc)
		}
	}
	limit := intArg(args, "limit")
	if limit <= 0 {
		limit = defaultRecallLimit
	}
	if limit > 50 {
		limit = 50
	}
	items, err := s.mem.Recall(ctx, core.Query{Text: query, Scopes: scopes, Limit: limit, Source: "kb_search"})
	ev := s.baseEvent(actor, "search")
	ev.Query = query
	if err != nil {
		s.logError(ctx, ev, args, "", err)
		return nil, err
	}
	hits := make([]string, 0, len(items))
	for _, it := range items {
		hits = append(hits, it.ID)
	}
	ev.HitIDs = hits
	ev.Payload = map[string]any{"scopes": scopes, "limit": limit, "count": len(items)}
	s.logRead(ctx, ev, start)
	return map[string]any{"query": query, "count": len(items), "items": itemViews(items)}, nil
}

func (s *Service) get(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	id := strArg(args, "id")
	if id == "" {
		return nil, errors.New("缺少 id")
	}
	item, err := s.mem.Get(ctx, id)
	ev := s.baseEvent(actor, "get")
	ev.TargetIDs = []string{id}
	if err != nil {
		s.logError(ctx, ev, args, "", err)
		return nil, err
	}
	ev.TargetIDs = []string{item.ID}
	ev.HitIDs = []string{item.ID}
	_ = s.mem.BumpFetch(ctx, item.ID)
	s.logRead(ctx, ev, start)
	return map[string]any{"id": item.ID, "item": itemView(item)}, nil
}
