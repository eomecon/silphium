package triage

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	surrealdb "github.com/surrealdb/surrealdb.go/v2"
	"github.com/surrealdb/surrealdb.go/v2/pkg/models"

	"github.com/eomecon/silphium/internal/store"
)

// Sentinel errors mapped to HTTP statuses by the gateway.
var (
	ErrEventNotFound = errors.New("事件不存在")
	ErrNoTriage      = errors.New("还没有可决定的研判")
	ErrRunning       = errors.New("研判尚未完成")
	ErrNotDone       = errors.New("研判尚未完成")
	ErrClosed        = errors.New("事件已结案")
	ErrChanged       = errors.New("研判已更新，请刷新后再决定")
	ErrConflict      = errors.New("写入冲突，请重试")
	ErrNotSendable   = errors.New("该来源本期不发送")
	ErrSendState     = errors.New("当前状态不能发送")
)

const (
	markerMissing     = "triage_missing"
	markerRunning     = "triage_running"
	markerNotDone     = "triage_not_done"
	markerDecided     = "triage_decided"
	markerFailed      = "triage_failed"
	markerChanged     = "triage_changed"
	markerSendBlocked = "triage_send_blocked"
)

var eventIDPattern = regexp.MustCompile(`^event_item:[A-Za-z0-9_]+$`)

// Store owns every SurrealQL statement of the triage tables and reads the
// event ledger (event_item) it works on.
type Store struct{ db *store.Store }

// NewStore wraps a SurrealDB store.
func NewStore(db *store.Store) *Store { return &Store{db: db} }

// Event is triage's read-only view of one inbox event.
type Event struct {
	ID               string    `json:"id"`
	Source           string    `json:"source"`
	Kind             string    `json:"kind"`
	Title            string    `json:"title"`
	Body             string    `json:"body"`
	SenderName       string    `json:"sender_name"`
	SenderID         string    `json:"sender_id"`
	ConversationName string    `json:"conversation_name"`
	ConversationID   string    `json:"conversation_id"`
	OccurredAt       time.Time `json:"occurred_at"`
	ReceivedAt       time.Time `json:"received_at"`
	OAState          string    `json:"oa_state"`
	MessageCount     int       `json:"message_count"`
	Messages         []Message `json:"messages,omitempty"`
}

// Occurred is the event time used for 「按日」 accounting: occurred_at, falling
// back to received_at when it is missing.
func (e Event) Occurred() time.Time {
	if !e.OccurredAt.IsZero() {
		return e.OccurredAt.UTC()
	}
	return e.ReceivedAt.UTC()
}

// Sendable reports whether the event's source can receive an answer back.
func (e Event) Sendable() bool {
	return e.Kind == "im_private" || e.Kind == "im_group_at"
}

type eventRow struct {
	ID               *models.RecordID `json:"id,omitempty"`
	Source           string           `json:"source"`
	Kind             string           `json:"kind"`
	Title            string           `json:"title"`
	Body             string           `json:"body"`
	SenderName       string           `json:"sender_name"`
	SenderID         string           `json:"sender_id"`
	ConversationName string           `json:"conversation_name"`
	ConversationID   string           `json:"conversation_id"`
	OccurredAt       *time.Time       `json:"occurred_at"`
	ReceivedAt       *time.Time       `json:"received_at"`
	OAState          string           `json:"oa_state"`
	MessageCount     int              `json:"message_count"`
}

// GetEvent loads one event by record id string ("event_item:...").
func (s *Store) GetEvent(ctx context.Context, id string) (Event, error) {
	if !eventIDPattern.MatchString(id) {
		return Event{}, ErrEventNotFound
	}
	rows, err := store.QueryMany[eventRow](ctx, s.db,
		`SELECT id, source, kind, title, body, sender_name, sender_id, conversation_name,
		        conversation_id, occurred_at, received_at, oa_state, message_count FROM type::record($id);`,
		map[string]any{"id": id})
	if err != nil {
		return Event{}, err
	}
	if len(rows) == 0 {
		return Event{}, ErrEventNotFound
	}
	r := rows[0]
	ev := Event{
		ID: id, Source: r.Source, Kind: r.Kind, Title: r.Title, Body: r.Body,
		SenderName: r.SenderName, SenderID: r.SenderID,
		ConversationName: r.ConversationName, ConversationID: r.ConversationID,
		OAState: r.OAState, MessageCount: r.MessageCount,
	}
	if r.OccurredAt != nil {
		ev.OccurredAt = r.OccurredAt.UTC()
	}
	if r.ReceivedAt != nil {
		ev.ReceivedAt = r.ReceivedAt.UTC()
	}
	if ev.Kind == "im_private" || ev.Kind == "im_group_at" || ev.Kind == "im_group" {
		msgs, merr := s.eventMessages(ctx, id)
		if merr != nil {
			return Event{}, merr
		}
		ev.Messages = msgs
		if len(msgs) > 0 {
			ev.MessageCount = len(msgs)
		}
	}
	if ev.MessageCount <= 0 {
		ev.MessageCount = 1
	}
	return ev, nil
}

// messageRow is one row of event_message as triage reads it.
type messageRow struct {
	SenderName string    `json:"sender_name"`
	SenderID   string    `json:"sender_id"`
	Body       string    `json:"body"`
	OccurredAt time.Time `json:"occurred_at"`
	Mentioned  bool      `json:"mentioned"`
}

// eventMessages loads the messages of an IM conversation segment in time order.
func (s *Store) eventMessages(ctx context.Context, eventID string) ([]Message, error) {
	rows, err := store.QueryMany[messageRow](ctx, s.db,
		`SELECT sender_name, sender_id, body, occurred_at, mentioned FROM event_message
		 WHERE event_id = $id ORDER BY occurred_at ASC;`,
		map[string]any{"id": eventID})
	if err != nil {
		return nil, err
	}
	out := make([]Message, 0, len(rows))
	for _, r := range rows {
		out = append(out, Message{
			SenderName: r.SenderName, SenderID: r.SenderID, Body: r.Body,
			OccurredAt: r.OccurredAt.UTC(), Mentioned: r.Mentioned,
		})
	}
	return out, nil
}

type triageRow struct {
	ID           *models.RecordID `json:"id,omitempty"`
	EventID      string           `json:"event_id"`
	EventKind    string           `json:"event_kind"`
	State        string           `json:"state"`
	Current      bool             `json:"current"`
	Error        string           `json:"error"`
	MessageCount int              `json:"message_count"`
	Category     string           `json:"category"`
	CategoryDef  string           `json:"category_def"`
	Evidence     []Evidence       `json:"evidence"`
	Draft        string           `json:"draft"`
	Metrics      Metrics          `json:"metrics"`
	Checks       []Check          `json:"checks"`
	Verdict      string           `json:"verdict"`
	AIVerdict    string           `json:"ai_verdict"`
	Decision     string           `json:"decision"`
	Corrections  []Correction     `json:"corrections"`
	SendState    string           `json:"send_state"`
	SendError    string           `json:"send_error"`
	CreatedAt    time.Time        `json:"created_at"`
	StartedAt    *time.Time       `json:"started_at"`
	FinishedAt   *time.Time       `json:"finished_at"`
	DecidedAt    *time.Time       `json:"decided_at"`
	SentAt       *time.Time       `json:"sent_at"`
}

func recordIDString(id *models.RecordID) string {
	if id == nil {
		return ""
	}
	return fmt.Sprintf("%s:%v", id.Table, id.ID)
}

func normalizeTriage(t Triage) Triage {
	if t.Evidence == nil {
		t.Evidence = []Evidence{}
	}
	if t.Checks == nil {
		t.Checks = []Check{}
	}
	if t.Corrections == nil {
		t.Corrections = []Correction{}
	}
	if t.Verdict == "" {
		t.Verdict = VerdictUnknown
	}
	if t.AIVerdict == "" {
		t.AIVerdict = VerdictUnknown
	}
	if t.Decision == "" {
		t.Decision = DecisionOpen
	}
	if t.SendState == "" {
		t.SendState = SendNotSent
	}
	return t
}

func (r triageRow) triage() Triage {
	return normalizeTriage(Triage{
		ID: recordIDString(r.ID), EventID: r.EventID, EventKind: r.EventKind,
		State: r.State, Current: r.Current, Error: r.Error, MessageCount: r.MessageCount,
		Category: r.Category, CategoryDef: r.CategoryDef, Evidence: r.Evidence,
		Draft: r.Draft, Metrics: r.Metrics, Checks: r.Checks,
		Verdict: r.Verdict, AIVerdict: r.AIVerdict, Decision: r.Decision,
		Corrections: r.Corrections, SendState: r.SendState, SendError: r.SendError,
		CreatedAt: r.CreatedAt, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt,
		DecidedAt: r.DecidedAt, SentAt: r.SentAt,
	})
}

// Current returns the current triage of an event, or nil when there is none.
func (s *Store) Current(ctx context.Context, eventID string) (*Triage, error) {
	rows, err := store.QueryMany[triageRow](ctx, s.db,
		`SELECT * FROM triage WHERE event_id = $id AND current = true ORDER BY created_at DESC LIMIT 1;`,
		map[string]any{"id": eventID})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	t := rows[0].triage()
	return &t, nil
}

// BeginRun creates a new running, current triage record for an event. An
// existing current record is retired (current = false) in the same
// transaction. msgCount is how many segment messages this run saw. An event
// already running is refused; a closed event is refused unless the segment
// took in new messages since that triage (msgCount > current message_count),
// in which case the segment is reopened for a fresh decision (the old case
// row stays in triage_case).
func (s *Store) BeginRun(ctx context.Context, eventID, kind string, msgCount int, now time.Time) (Triage, error) {
	vars := map[string]any{"eventID": eventID, "kind": kind, "msgCount": msgCount, "now": now.UTC()}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $cur = (SELECT id, state, decision, message_count FROM triage WHERE event_id = $eventID AND current = true ORDER BY created_at DESC LIMIT 1);`, Vars: vars},
		{SQL: `IF array::len($cur) > 0 AND $cur[0].state = 'running' { THROW '` + markerRunning + `' };`, Vars: vars},
		{SQL: `IF array::len($cur) > 0 AND $cur[0].state = 'done' AND $cur[0].decision != 'open' AND $msgCount <= $cur[0].message_count { THROW '` + markerDecided + `' };`, Vars: vars},
		{SQL: `UPDATE triage SET current = false WHERE event_id = $eventID AND current = true;`, Vars: vars},
		{SQL: `LET $row = (CREATE triage CONTENT { event_id: $eventID, event_kind: $kind, current: true,
			state: 'running', message_count: $msgCount, verdict: 'unknown', ai_verdict: 'unknown', decision: 'open',
			send_state: 'not_sent', created_at: $now, started_at: $now });`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		{SQL: `RETURN $row;`, Vars: vars},
	}
	var rows []triageRow
	if err := s.runTx(ctx, queries, &rows); err != nil {
		return Triage{}, err
	}
	if len(rows) == 0 {
		return Triage{}, fmt.Errorf("创建研判记录失败")
	}
	return rows[0].triage(), nil
}

// Result is everything a finished generation writes onto its triage row.
type Result struct {
	Category    string
	CategoryDef string
	Evidence    []Evidence
	Draft       string
	Metrics     Metrics
	Checks      []Check
	Verdict     string
	AIVerdict   string
	SendState   string
}

// FinishRun marks a running triage as done with the generated result.
func (s *Store) FinishRun(ctx context.Context, id string, res Result, now time.Time) (Triage, error) {
	if res.Evidence == nil {
		res.Evidence = []Evidence{}
	}
	if res.Checks == nil {
		res.Checks = []Check{}
	}
	rows, err := store.QueryMany[triageRow](ctx, s.db,
		`UPDATE type::record($id) SET state = 'done', error = '', category = $category, category_def = $def,
			evidence = $evidence, draft = $draft, metrics = $metrics, checks = $checks,
			verdict = $verdict, ai_verdict = $ai, send_state = $sendState, finished_at = $now
			WHERE state = 'running' RETURN AFTER;`,
		map[string]any{
			"id": id, "category": res.Category, "def": res.CategoryDef, "evidence": res.Evidence,
			"draft": res.Draft, "metrics": res.Metrics, "checks": res.Checks,
			"verdict": res.Verdict, "ai": res.AIVerdict, "sendState": res.SendState, "now": now.UTC(),
		})
	if err != nil {
		return Triage{}, err
	}
	if len(rows) == 0 {
		return Triage{}, ErrChanged
	}
	return rows[0].triage(), nil
}

// FailRun marks a running triage as failed with the reason.
func (s *Store) FailRun(ctx context.Context, id, reason string, now time.Time) error {
	_, err := store.QueryMany[triageRow](ctx, s.db,
		`UPDATE type::record($id) SET state = 'failed', error = $reason, finished_at = $now
			WHERE state = 'running' RETURN AFTER;`,
		map[string]any{"id": id, "reason": reason, "now": now.UTC()})
	return err
}

// ResetRunning marks triage runs left in running by a previous gateway process
// as failed (retryable).
func (s *Store) ResetRunning(ctx context.Context, now time.Time) (int, error) {
	rows, err := store.QueryMany[triageRow](ctx, s.db,
		`UPDATE triage SET state = 'failed', error = $reason, finished_at = $now
			WHERE state = 'running' RETURN AFTER;`,
		map[string]any{"reason": "gateway 重启中断，可重试", "now": now.UTC()})
	if err != nil {
		return 0, err
	}
	return len(rows), nil
}

// DecisionInput is a validated human decision.
type DecisionInput struct {
	Decision string
	// Corrected fields (only used when Decision == DecisionCorrected).
	Draft       *string
	Category    *string
	CategoryDef *string
	Verdict     *string
}

// Decide applies a human decision to the current triage of an event and, for
// adopted / corrected, appends the case to the ledger — all in one
// transaction. current is the triage row the decision was computed against.
func (s *Store) Decide(ctx context.Context, ev Event, current Triage, in DecisionInput, now time.Time) (Triage, error) {
	category, def, draft, verdict := current.Category, current.CategoryDef, current.Draft, current.Verdict
	corrections := append([]Correction{}, current.Corrections...)
	if in.Decision == DecisionCorrected {
		if in.Category != nil && *in.Category != category {
			corrections = append(corrections, Correction{Field: "category", Before: category, After: *in.Category})
			category = *in.Category
		}
		if in.CategoryDef != nil && *in.CategoryDef != def {
			corrections = append(corrections, Correction{Field: "category_def", Before: def, After: *in.CategoryDef})
			def = *in.CategoryDef
		}
		if in.Draft != nil && *in.Draft != draft {
			corrections = append(corrections, Correction{Field: "draft", Before: draft, After: *in.Draft})
			draft = *in.Draft
		}
		if in.Verdict != nil && *in.Verdict != verdict {
			corrections = append(corrections, Correction{Field: "verdict", Before: verdict, After: *in.Verdict})
			verdict = *in.Verdict
		}
	}
	snapshot := make([]CapturedEvidence, 0, len(current.Evidence))
	for _, e := range current.Evidence {
		snapshot = append(snapshot, CapturedEvidence{Evidence: e, CapturedAt: now.UTC()})
	}

	vars := map[string]any{
		"eventID": ev.ID, "expectedID": current.ID, "decision": in.Decision, "now": now.UTC(),
		"category": category, "def": def, "draft": draft, "verdict": verdict,
		"corrections": corrections,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `LET $cur = (SELECT id, state, decision FROM triage WHERE event_id = $eventID AND current = true ORDER BY created_at DESC LIMIT 1);`, Vars: vars},
		{SQL: `IF array::len($cur) = 0 { THROW '` + markerMissing + `' };`, Vars: vars},
		{SQL: `IF $cur[0].state = 'running' { THROW '` + markerRunning + `' };`, Vars: vars},
		{SQL: `IF $cur[0].state = 'failed' { THROW '` + markerFailed + `' };`, Vars: vars},
		{SQL: `IF $cur[0].state != 'done' { THROW '` + markerNotDone + `' };`, Vars: vars},
		{SQL: `IF $cur[0].decision != 'open' { THROW '` + markerDecided + `' };`, Vars: vars},
		{SQL: `IF type::string($cur[0].id) != $expectedID { THROW '` + markerChanged + `' };`, Vars: vars},
		{SQL: `LET $row = (UPDATE type::record($expectedID) SET decision = $decision, decided_at = $now,
			category = $category, category_def = $def, draft = $draft, verdict = $verdict,
			corrections = $corrections WHERE decision = 'open' RETURN AFTER);`, Vars: vars},
	}
	if in.Decision != DecisionIgnored {
		vars["triageID"] = current.ID
		vars["answer"] = draft
		vars["aiVerdict"] = current.AIVerdict
		vars["checks"] = current.Checks
		vars["snapshot"] = snapshot
		vars["metrics"] = current.Metrics
		vars["occurredAt"] = ev.Occurred()
		queries = append(queries, surrealdb.QueryStmt{SQL: `CREATE triage_case CONTENT {
			event_id: $eventID, triage_id: $triageID, category: $category, category_def: $def,
			decision: $decision, answer: $answer, verdict: $verdict, ai_verdict: $aiVerdict,
			checks: $checks, evidence_snapshot: $snapshot, metrics_snapshot: $metrics,
			event_occurred_at: $occurredAt, closed_at: $now };`, Vars: vars})
	}
	queries = append(queries,
		surrealdb.QueryStmt{SQL: `COMMIT TRANSACTION;`, Vars: vars},
		surrealdb.QueryStmt{SQL: `RETURN $row;`, Vars: vars},
	)
	var rows []triageRow
	if err := s.runTx(ctx, queries, &rows); err != nil {
		return Triage{}, err
	}
	if len(rows) == 0 {
		return Triage{}, ErrChanged
	}
	return rows[0].triage(), nil
}

// MarkSent records a successful send.
func (s *Store) MarkSent(ctx context.Context, id string, at time.Time) (Triage, error) {
	rows, err := store.QueryMany[triageRow](ctx, s.db,
		`UPDATE type::record($id) SET send_state = 'sent', send_error = '', sent_at = $at
		 WHERE send_state IN ['not_sent', 'failed'] RETURN AFTER;`,
		map[string]any{"id": id, "at": at.UTC()})
	if err != nil {
		return Triage{}, err
	}
	if len(rows) == 0 {
		return Triage{}, ErrSendState
	}
	return rows[0].triage(), nil
}

// MarkSendFailed records a failed send attempt; the user may retry.
func (s *Store) MarkSendFailed(ctx context.Context, id, reason string) (Triage, error) {
	rows, err := store.QueryMany[triageRow](ctx, s.db,
		`UPDATE type::record($id) SET send_state = 'failed', send_error = $reason
		 WHERE send_state IN ['not_sent', 'failed'] RETURN AFTER;`,
		map[string]any{"id": id, "reason": reason})
	if err != nil {
		return Triage{}, err
	}
	if len(rows) == 0 {
		return Triage{}, ErrSendState
	}
	return rows[0].triage(), nil
}

type caseRow struct {
	ID               *models.RecordID   `json:"id,omitempty"`
	EventID          string             `json:"event_id"`
	TriageID         string             `json:"triage_id"`
	Category         string             `json:"category"`
	CategoryDef      string             `json:"category_def"`
	Decision         string             `json:"decision"`
	Answer           string             `json:"answer"`
	Verdict          string             `json:"verdict"`
	AIVerdict        string             `json:"ai_verdict"`
	Checks           []Check            `json:"checks"`
	EvidenceSnapshot []CapturedEvidence `json:"evidence_snapshot"`
	MetricsSnapshot  Metrics            `json:"metrics_snapshot"`
	EventOccurredAt  time.Time          `json:"event_occurred_at"`
	ClosedAt         time.Time          `json:"closed_at"`
}

func (r caseRow) kase() Case {
	checks := r.Checks
	if checks == nil {
		checks = []Check{}
	}
	snap := r.EvidenceSnapshot
	if snap == nil {
		snap = []CapturedEvidence{}
	}
	return Case{
		ID: recordIDString(r.ID), EventID: r.EventID, TriageID: r.TriageID,
		Category: r.Category, CategoryDef: r.CategoryDef, Decision: r.Decision,
		Answer: r.Answer, Verdict: r.Verdict, AIVerdict: r.AIVerdict, Checks: checks,
		EvidenceSnapshot: snap, MetricsSnapshot: r.MetricsSnapshot,
		EventOccurredAt: r.EventOccurredAt.UTC(), ClosedAt: r.ClosedAt.UTC(),
	}
}

// CasesSameCategory returns the closed cases of one category whose event
// happened no later than notAfter (the current event's occurred_at).
// CasesSameCategory returns the closed cases of a category whose event
// happened no later than notAfter. excludeEventID (the event being triaged)
// is left out so a re-opened segment's own earlier case is not counted, and
// cases are deduplicated per event: one segment counts once no matter how
// many times it was closed.
func (s *Store) CasesSameCategory(ctx context.Context, category string, notAfter time.Time, excludeEventID string) ([]Case, error) {
	rows, err := store.QueryMany[caseRow](ctx, s.db,
		`SELECT * FROM triage_case WHERE category = $category AND event_occurred_at <= $notAfter
		 ORDER BY event_occurred_at ASC, closed_at ASC;`,
		map[string]any{"category": category, "notAfter": notAfter.UTC()})
	if err != nil {
		return nil, err
	}
	pos := make(map[string]int, len(rows))
	out := make([]Case, 0, len(rows))
	for _, r := range rows {
		if excludeEventID != "" && r.EventID == excludeEventID {
			continue
		}
		c := r.kase()
		if i, seen := pos[c.EventID]; seen {
			out[i] = c // keep the latest closed case of the same segment
			continue
		}
		pos[c.EventID] = len(out)
		out = append(out, c)
	}
	return out, nil
}

// CategoryDef is a known category name and its one-line definition.
type CategoryDef struct {
	Category    string `json:"category"`
	CategoryDef string `json:"category_def"`
}

// KnownCategories returns the categories already used by closed cases (most
// recent first, deduplicated) so the model can reuse an existing one instead
// of inventing a near-duplicate.
func (s *Store) KnownCategories(ctx context.Context, limit int) ([]CategoryDef, error) {
	if limit <= 0 {
		limit = 30
	}
	rows, err := store.QueryMany[CategoryDef](ctx, s.db,
		`SELECT category, category_def FROM triage_case WHERE category != '' ORDER BY closed_at DESC LIMIT $limit;`,
		map[string]any{"limit": limit})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := make([]CategoryDef, 0, len(rows))
	for _, r := range rows {
		if r.Category == "" || seen[r.Category] {
			continue
		}
		seen[r.Category] = true
		out = append(out, r)
	}
	return out, nil
}

// runTx runs one transaction with conflict retries and decodes the result of
// its final RETURN statement into dest.
func (s *Store) runTx(ctx context.Context, queries []surrealdb.QueryStmt, dest any) error {
	var lastErr error
	for attempt := range 6 {
		err := store.QueryRaw(ctx, s.db, &queries)
		if err == nil {
			err = triageTxFailure(queries)
		}
		if err == nil && dest != nil {
			if decErr := queries[len(queries)-1].GetResult(dest); decErr != nil {
				return fmt.Errorf("解码研判事务结果失败: %w", decErr)
			}
		}
		if err == nil {
			return nil
		}
		lastErr = err
		if !isTransactionConflict(err) || attempt == 5 {
			return lastErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 20 * time.Millisecond):
		}
	}
	return lastErr
}

func triageTxFailure(queries []surrealdb.QueryStmt) error {
	var first string
	for i := range queries {
		q := &queries[i]
		if q.Result.Status == "OK" {
			continue
		}
		var msg string
		if err := q.GetResult(&msg); err != nil || msg == "" {
			msg = fmt.Sprintf("status %s", q.Result.Status)
		}
		switch {
		case strings.Contains(msg, markerMissing):
			return ErrNoTriage
		case strings.Contains(msg, markerRunning):
			return ErrRunning
		case strings.Contains(msg, markerNotDone):
			return ErrNotDone
		case strings.Contains(msg, markerDecided):
			return ErrClosed
		case strings.Contains(msg, markerFailed):
			return ErrFailed
		case strings.Contains(msg, markerChanged):
			return ErrChanged
		case strings.Contains(msg, markerSendBlocked):
			return ErrSendState
		}
		if first == "" && !strings.Contains(msg, "failed transaction") &&
			!strings.Contains(msg, "not executed due to a failed transaction") {
			first = msg
		}
	}
	if first != "" {
		return fmt.Errorf("研判事务失败: %s", first)
	}
	return nil
}

func isTransactionConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "transaction conflict") || strings.Contains(msg, "write conflict")
}
