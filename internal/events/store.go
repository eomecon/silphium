package events

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/surrealdb/surrealdb.go/v2/pkg/models"

	"github.com/eomecon/silphium/internal/store"
)

var (
	// ErrNotFound is returned when an event does not exist.
	ErrNotFound = errors.New("事件不存在")
	// ErrBadCursor is returned when the before cursor cannot be parsed.
	ErrBadCursor = errors.New("分页游标无效")
)

// Limits shared by the store and the API.
const (
	DefaultListLimit = 50
	MaxListLimit     = 200
	MaxBodyBytes     = 16 * 1024
	MaxTitleRunes    = 120
	MaxDropText      = 120
)

// Store owns every SurrealQL statement of the events ledger and the row
// decoding. It mirrors internal/cmdb.Store: one *store.Store, single-statement
// reads/writes (UNIQUE indexes / INSERT IGNORE) without explicit transactions.
type Store struct {
	db *store.Store
}

// NewStore wraps a SurrealDB store.
func NewStore(db *store.Store) *Store { return &Store{db: db} }

type eventRow struct {
	ID               *models.RecordID `json:"id,omitempty"`
	Source           string           `json:"source"`
	Kind             string           `json:"kind"`
	ExternalID       string           `json:"external_id"`
	Title            string           `json:"title"`
	Body             string           `json:"body"`
	BodyTruncated    bool             `json:"body_truncated"`
	SenderName       string           `json:"sender_name"`
	SenderID         string           `json:"sender_id"`
	ConversationName string           `json:"conversation_name"`
	ConversationID   string           `json:"conversation_id"`
	OccurredAt       time.Time        `json:"occurred_at"`
	ReceivedAt       time.Time        `json:"received_at"`
	Status           string           `json:"status"`
	NotifyState      string           `json:"notify_state"`
	NotifiedAt       *time.Time       `json:"notified_at"`
	NotifyError      string           `json:"notify_error"`
	OAState          string           `json:"oa_state"`
	OAInstanceID     string           `json:"oa_instance_id"`
}

func recordID(id *models.RecordID) string {
	if id == nil {
		return ""
	}
	return fmt.Sprintf("%s:%v", id.Table, id.ID)
}

func (r eventRow) event() Event {
	ev := Event{
		ID: recordID(r.ID), Source: r.Source, Kind: r.Kind, ExternalID: r.ExternalID,
		Title: r.Title, Body: r.Body, BodyTruncated: r.BodyTruncated,
		SenderName: r.SenderName, SenderID: r.SenderID,
		ConversationName: r.ConversationName, ConversationID: r.ConversationID,
		OccurredAt: r.OccurredAt.UTC(), ReceivedAt: r.ReceivedAt.UTC(),
		Status: r.Status, NotifyState: r.NotifyState, NotifiedAt: r.NotifiedAt,
		NotifyError: r.NotifyError, OAState: r.OAState, OAInstanceID: r.OAInstanceID,
	}
	if ev.Status == "" {
		ev.Status = StatusUnread
	}
	if ev.NotifyState == "" {
		ev.NotifyState = NotifyNotSent
	}
	return ev
}

type sourceRow struct {
	Source       string     `json:"source"`
	Paused       bool       `json:"paused"`
	LastEventAt  *time.Time `json:"last_event_at"`
	DroppedCount int        `json:"dropped_count"`
	LastDrop     string     `json:"last_drop"`
}

type countRow struct {
	Count int `json:"count"`
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "already contains") || strings.Contains(msg, "already exists")
}

var eventIDPattern = regexp.MustCompile(`^event_item:[A-Za-z0-9_]+$`)

// NormalizeLimit clamps a requested page size to [1, MaxListLimit].
func NormalizeLimit(limit int) int {
	if limit <= 0 {
		return DefaultListLimit
	}
	if limit > MaxListLimit {
		return MaxListLimit
	}
	return limit
}

// EnsureSources makes sure the three persisted source rows exist.
func (s *Store) EnsureSources(ctx context.Context) error {
	for _, src := range Sources {
		if _, err := store.QueryMany[sourceRow](ctx, s.db,
			`INSERT IGNORE INTO event_source { source: $source };`,
			map[string]any{"source": src}); err != nil {
			return err
		}
	}
	return nil
}

// SourceRows returns the persisted rows keyed by source.
func (s *Store) SourceRows(ctx context.Context) (map[string]sourceRow, error) {
	rows, err := store.QueryMany[sourceRow](ctx, s.db,
		`SELECT source, paused, last_event_at, dropped_count, last_drop FROM event_source;`, nil)
	if err != nil {
		return nil, err
	}
	out := make(map[string]sourceRow, len(rows))
	for _, r := range rows {
		out[r.Source] = r
	}
	return out, nil
}

// SetPaused persists a source's pause switch.
func (s *Store) SetPaused(ctx context.Context, source string, paused bool) error {
	rows, err := store.QueryMany[sourceRow](ctx, s.db,
		`UPDATE event_source SET paused = $paused, updated_at = time::now() WHERE source = $source RETURN AFTER;`,
		map[string]any{"paused": paused, "source": source})
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return fmt.Errorf("来源不存在: %s", source)
	}
	return nil
}

// TouchSourceEvent records the latest event time of a source (only moves forward).
func (s *Store) TouchSourceEvent(ctx context.Context, source string, at time.Time) error {
	_, err := store.QueryMany[sourceRow](ctx, s.db,
		`UPDATE event_source SET last_event_at = $at, updated_at = time::now()
		 WHERE source = $source AND (last_event_at = NONE OR last_event_at < $at);`,
		map[string]any{"at": at.UTC(), "source": source})
	return err
}

// RecordDrop counts a payload that was not written to the ledger.
func (s *Store) RecordDrop(ctx context.Context, source, text string, at time.Time) error {
	if r := []rune(text); len(r) > MaxDropText {
		text = string(r[:MaxDropText])
	}
	_, err := store.QueryMany[sourceRow](ctx, s.db,
		`UPDATE event_source SET dropped_count = dropped_count + 1, last_drop = $text,
			last_drop_at = $at, updated_at = time::now() WHERE source = $source;`,
		map[string]any{"text": text, "at": at.UTC(), "source": source})
	return err
}

// InsertEvent inserts ev unless (source, external_id) already exists. The
// returned created flag is false for duplicates; the existing row is untouched.
func (s *Store) InsertEvent(ctx context.Context, ev Event) (Event, bool, error) {
	vars := map[string]any{
		"source": ev.Source, "kind": ev.Kind, "externalId": ev.ExternalID,
		"title": ev.Title, "body": ev.Body, "truncated": ev.BodyTruncated,
		"senderName": ev.SenderName, "senderId": ev.SenderID,
		"conversationName": ev.ConversationName, "conversationId": ev.ConversationID,
		"occurredAt": ev.OccurredAt.UTC(), "receivedAt": ev.ReceivedAt.UTC(),
		"oaState": ev.OAState, "oaInstanceId": ev.OAInstanceID,
	}
	rows, err := store.QueryMany[eventRow](ctx, s.db,
		`INSERT IGNORE INTO event_item {
			source: $source, kind: $kind, external_id: $externalId, title: $title, body: $body,
			body_truncated: $truncated, sender_name: $senderName, sender_id: $senderId,
			conversation_name: $conversationName, conversation_id: $conversationId,
			occurred_at: $occurredAt, received_at: $receivedAt, status: 'unread',
			notify_state: 'not_sent', notify_error: '', oa_state: $oaState, oa_instance_id: $oaInstanceId
		};`, vars)
	if err != nil {
		if isUniqueViolation(err) {
			return Event{}, false, nil
		}
		return Event{}, false, err
	}
	if len(rows) == 0 {
		return Event{}, false, nil
	}
	return rows[0].event(), true, nil
}

// GetEvent loads one event by record id string ("event_item:...").
func (s *Store) GetEvent(ctx context.Context, id string) (Event, error) {
	if !eventIDPattern.MatchString(id) {
		return Event{}, ErrNotFound
	}
	rows, err := store.QueryMany[eventRow](ctx, s.db,
		`SELECT * FROM type::record($id);`, map[string]any{"id": id})
	if err != nil {
		return Event{}, err
	}
	if len(rows) == 0 {
		return Event{}, ErrNotFound
	}
	return rows[0].event(), nil
}

// SetStatus moves an event between unread / read / ignored and returns it.
func (s *Store) SetStatus(ctx context.Context, id, status string) (Event, error) {
	if !ValidStatus(status) {
		return Event{}, fmt.Errorf("status 只能是 unread、read 或 ignored")
	}
	if !eventIDPattern.MatchString(id) {
		return Event{}, ErrNotFound
	}
	rows, err := store.QueryMany[eventRow](ctx, s.db,
		`UPDATE type::record($id) SET status = $status RETURN AFTER;`,
		map[string]any{"id": id, "status": status})
	if err != nil {
		return Event{}, err
	}
	if len(rows) == 0 {
		return Event{}, ErrNotFound
	}
	return rows[0].event(), nil
}

// UpgradeIMGroupToMention promotes an existing im_group row to im_group_at
// (the @me listener can deliver after the all-group listener). It reports
// upgraded=false when no matching im_group row exists.
func (s *Store) UpgradeIMGroupToMention(ctx context.Context, source, externalID string) (Event, bool, error) {
	rows, err := store.QueryMany[eventRow](ctx, s.db,
		`UPDATE event_item SET kind = 'im_group_at'
		 WHERE source = $source AND external_id = $ext AND kind = 'im_group' RETURN AFTER;`,
		map[string]any{"source": source, "ext": externalID})
	if err != nil {
		return Event{}, false, err
	}
	if len(rows) == 0 {
		return Event{}, false, nil
	}
	return rows[0].event(), true, nil
}

// MarkNotified flips a not_sent event to sent.
func (s *Store) MarkNotified(ctx context.Context, id string, at time.Time) error {
	_, err := store.QueryMany[eventRow](ctx, s.db,
		`UPDATE type::record($id) SET notify_state = 'sent', notified_at = $at, notify_error = ''
		 WHERE notify_state = 'not_sent' RETURN AFTER;`,
		map[string]any{"id": id, "at": at.UTC()})
	return err
}

// MarkNotifyFailed flips a not_sent event to failed and records the reason.
func (s *Store) MarkNotifyFailed(ctx context.Context, id, msg string) error {
	if r := []rune(msg); len(r) > 300 {
		msg = string(r[:300])
	}
	_, err := store.QueryMany[eventRow](ctx, s.db,
		`UPDATE type::record($id) SET notify_state = 'failed', notify_error = $msg
		 WHERE notify_state = 'not_sent' RETURN AFTER;`,
		map[string]any{"id": id, "msg": msg})
	return err
}

// MarkOADoneByTask marks the pending oa_approval event of a finished task done.
func (s *Store) MarkOADoneByTask(ctx context.Context, externalID string) (int, error) {
	if externalID == "" {
		return 0, nil
	}
	rows, err := store.QueryMany[eventRow](ctx, s.db,
		`UPDATE event_item SET oa_state = 'done'
		 WHERE source = 'oa' AND external_id = $ext AND oa_state = 'pending' RETURN AFTER;`,
		map[string]any{"ext": externalID})
	if err != nil {
		return 0, err
	}
	return len(rows), nil
}

// MarkOADoneByInstance marks every pending oa_approval of an approval instance done.
func (s *Store) MarkOADoneByInstance(ctx context.Context, instanceID string) (int, error) {
	if instanceID == "" {
		return 0, nil
	}
	rows, err := store.QueryMany[eventRow](ctx, s.db,
		`UPDATE event_item SET oa_state = 'done'
		 WHERE source = 'oa' AND oa_instance_id = $iid AND oa_state = 'pending' RETURN AFTER;`,
		map[string]any{"iid": instanceID})
	if err != nil {
		return 0, err
	}
	return len(rows), nil
}

// UnreadCount returns the global number of unread events.
func (s *Store) UnreadCount(ctx context.Context) (int, error) {
	rows, err := store.QueryMany[countRow](ctx, s.db,
		`SELECT count() FROM event_item WHERE status = 'unread' GROUP ALL;`, nil)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	return rows[0].Count, nil
}

func formatCursor(r eventRow) string {
	return r.OccurredAt.UTC().Format(time.RFC3339Nano) + "|" + recordID(r.ID)
}

func parseCursor(cursor string) (time.Time, string, error) {
	at, id, ok := strings.Cut(cursor, "|")
	if !ok || !eventIDPattern.MatchString(id) {
		return time.Time{}, "", ErrBadCursor
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return time.Time{}, "", ErrBadCursor
	}
	return t.UTC(), id, nil
}

// ListEvents lists events newest first with filters, keyword search and cursor
// pagination. An empty Before starts at the newest event.
func (s *Store) ListEvents(ctx context.Context, f ListFilter) (ListResult, error) {
	status := strings.TrimSpace(f.Status)
	if status == "" {
		status = StatusActive
	}
	switch status {
	case StatusActive, StatusUnread, StatusRead, StatusIgnored:
	default:
		return ListResult{}, fmt.Errorf("status 只能是 active、unread、read 或 ignored")
	}
	limit := NormalizeLimit(f.Limit)
	vars := map[string]any{
		"source": strings.TrimSpace(f.Source),
		"kind":   strings.TrimSpace(f.Kind),
		"q":      strings.ToLower(strings.TrimSpace(f.Q)),
		"limit":  limit + 1,
	}
	where := []string{
		"($source = '' OR source = $source)",
		"($kind = '' OR kind = $kind)",
		"($q = '' OR string::lowercase(title) CONTAINS $q OR string::lowercase(body) CONTAINS $q" +
			" OR string::lowercase(sender_name) CONTAINS $q OR string::lowercase(conversation_name) CONTAINS $q)",
	}
	if status == StatusActive {
		where = append(where, "status != 'ignored'")
	} else {
		where = append(where, "status = $status")
		vars["status"] = status
	}
	if cur := strings.TrimSpace(f.Before); cur != "" {
		at, id, err := parseCursor(cur)
		if err != nil {
			return ListResult{}, err
		}
		where = append(where, "(occurred_at < $beforeAt OR (occurred_at = $beforeAt AND type::string(id) < $beforeID))")
		vars["beforeAt"] = at
		vars["beforeID"] = id
	}
	query := `SELECT * FROM event_item WHERE ` + strings.Join(where, " AND ") +
		` ORDER BY occurred_at DESC, id DESC LIMIT $limit;`
	rows, err := store.QueryMany[eventRow](ctx, s.db, query, vars)
	if err != nil {
		return ListResult{}, err
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = formatCursor(rows[len(rows)-1])
	}
	items := make([]Event, 0, len(rows))
	for _, r := range rows {
		items = append(items, r.event())
	}
	unread, err := s.UnreadCount(ctx)
	if err != nil {
		return ListResult{}, err
	}
	return ListResult{Items: items, NextBefore: next, Unread: unread}, nil
}
