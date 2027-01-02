package events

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
	MessageCount     int              `json:"message_count"`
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
		MessageCount: r.MessageCount,
		OccurredAt:   r.OccurredAt.UTC(), ReceivedAt: r.ReceivedAt.UTC(),
		Status: r.Status, NotifyState: r.NotifyState, NotifiedAt: r.NotifiedAt,
		NotifyError: r.NotifyError, OAState: r.OAState, OAInstanceID: r.OAInstanceID,
	}
	if ev.Status == "" {
		ev.Status = StatusUnread
	}
	if ev.NotifyState == "" {
		ev.NotifyState = NotifyNotSent
	}
	if ev.MessageCount <= 0 {
		ev.MessageCount = 1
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
	ev := rows[0].event()
	if ev.Source == SourceIM {
		msgs, merr := s.eventMessages(ctx, ev.ID)
		if merr != nil {
			return Event{}, merr
		}
		ev.Messages = msgs
		if len(msgs) > 0 {
			ev.MessageCount = len(msgs)
		}
	}
	s.decorateTriage(ctx, &ev)
	return ev, nil
}

// eventMessages loads every message of an IM conversation segment in time order.
func (s *Store) eventMessages(ctx context.Context, eventID string) ([]Message, error) {
	rows, err := store.QueryMany[messageRow](ctx, s.db,
		`SELECT * FROM event_message WHERE event_id = $id ORDER BY occurred_at ASC;`,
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

// triageStateRow is the slice of a current triage row the inbox list needs to
// show a triage badge. The triage package owns the table; the inbox only reads
// these three columns for display / filtering.
type triageStateRow struct {
	EventID      string `json:"event_id"`
	State        string `json:"state"`
	Decision     string `json:"decision"`
	MessageCount int    `json:"message_count"`
}

// triageBadge is what the inbox needs from an event's current triage row:
// its display state and how many segment messages that run saw (a larger
// event message_count means 「有新消息」).
type triageBadge struct {
	State        string
	MessageCount int
}

func triageListState(state, decision string) string {
	switch state {
	case "running":
		return "running"
	case "failed":
		return "failed"
	case "done":
		if decision == "open" || decision == "" {
			return "deciding"
		}
		return "closed"
	}
	return "none"
}

// triageStates returns the display triage state of each event ("none" when it
// has no current triage). Errors degrade to "none": the inbox list must keep
// working even if the triage table is unavailable.
func (s *Store) triageStates(ctx context.Context, ids []string) map[string]triageBadge {
	out := make(map[string]triageBadge, len(ids))
	for _, id := range ids {
		out[id] = triageBadge{State: "none"}
	}
	if len(ids) == 0 {
		return out
	}
	rows, err := store.QueryMany[triageStateRow](ctx, s.db,
		`SELECT event_id, state, decision, message_count FROM triage WHERE current = true AND event_id IN $ids;`,
		map[string]any{"ids": ids})
	if err != nil {
		return out
	}
	for _, r := range rows {
		out[r.EventID] = triageBadge{State: triageListState(r.State, r.Decision), MessageCount: r.MessageCount}
	}
	return out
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
	ev := rows[0].event()
	s.decorateTriage(ctx, &ev)
	return ev, nil
}

// decorateTriage fills ev.TriageState (and TriageHasNew) from the event's
// current triage row.
func (s *Store) decorateTriage(ctx context.Context, ev *Event) {
	b := s.triageStates(ctx, []string{ev.ID})[ev.ID]
	if b.State != "" {
		ev.TriageState = b.State
	}
	if b.State != "none" && ev.MessageCount > b.MessageCount {
		ev.TriageHasNew = true
	}
}

// IMSegmentWindow is the quiet gap that keeps two IM messages in the same
// conversation segment (≤ window → same segment; > window → a new one).
const IMSegmentWindow = 45 * time.Minute

// Ingest changes reported by IngestIMMessage.
const (
	ChangeCreated   = "created"
	ChangeAppended  = "appended"
	ChangeUpgraded  = "upgraded"
	ChangeDuplicate = "duplicate"
)

// messageRow is one row of event_message (an IM message inside a segment).
type messageRow struct {
	Source     string    `json:"source"`
	ExternalID string    `json:"external_id"`
	EventID    string    `json:"event_id"`
	SenderName string    `json:"sender_name"`
	SenderID   string    `json:"sender_id"`
	Body       string    `json:"body"`
	OccurredAt time.Time `json:"occurred_at"`
	ReceivedAt time.Time `json:"received_at"`
	Mentioned  bool      `json:"mentioned"`
}

// IngestIMMessage folds one IM message into the conversation-segment ledger:
//
//   - message id already in a segment: an @me listener arrival marks the
//     message mentioned and promotes an im_group segment to im_group_at
//     (change upgraded); anything else is a duplicate;
//   - new message: the conversation's latest segment takes it when the gap
//     between the message time and the segment's occurred_at is within window
//     (change appended, or upgraded when @me turns im_group into im_group_at);
//     otherwise a new segment is created (change created).
//
// mentioned is true when the message arrived through the at-me listener;
// private messages ignore it.
func (s *Store) IngestIMMessage(ctx context.Context, ev Event, mentioned bool, window time.Duration) (Event, string, error) {
	msgAt := ev.OccurredAt.UTC()
	existing, found, err := s.findMessage(ctx, ev.Source, ev.ExternalID)
	if err != nil {
		return Event{}, "", err
	}
	if found {
		if !mentioned || existing.Mentioned {
			return Event{}, ChangeDuplicate, nil
		}
		if _, err := store.QueryMany[messageRow](ctx, s.db,
			`UPDATE event_message SET mentioned = true WHERE source = $source AND external_id = $ext RETURN AFTER;`,
			map[string]any{"source": ev.Source, "ext": ev.ExternalID}); err != nil {
			return Event{}, "", err
		}
		rows, err := store.QueryMany[eventRow](ctx, s.db,
			`UPDATE type::record($id) SET kind = 'im_group_at' WHERE kind = 'im_group' RETURN AFTER;`,
			map[string]any{"id": existing.EventID})
		if err != nil {
			return Event{}, "", err
		}
		if len(rows) == 0 {
			return Event{}, ChangeDuplicate, nil // segment already im_group_at
		}
		return rows[0].event(), ChangeUpgraded, nil
	}

	conv := ev.ConversationID
	kinds := []string{KindIMGroup, KindIMGroupAt}
	if ev.Kind == KindIMPrivate {
		kinds = []string{KindIMPrivate}
		if conv == "" {
			conv = ev.SenderID
		}
	} else if conv == "" {
		conv = ev.ConversationName
	}
	if conv == "" {
		conv = ev.ExternalID
	}

	latest, err := store.QueryMany[eventRow](ctx, s.db,
		`SELECT * FROM event_item WHERE source = 'im' AND conversation_id = $conv AND kind IN $kinds
		 ORDER BY occurred_at DESC LIMIT 1;`,
		map[string]any{"conv": conv, "kinds": kinds})
	if err != nil {
		return Event{}, "", err
	}

	if len(latest) > 0 {
		seg := latest[0].event()
		gap := msgAt.Sub(seg.OccurredAt)
		if gap < 0 {
			gap = -gap
		}
		if gap <= window {
			kind := seg.Kind
			change := ChangeAppended
			if mentioned && seg.Kind == KindIMGroup {
				kind = KindIMGroupAt
				change = ChangeUpgraded
			}
			if _, err := store.QueryMany[messageRow](ctx, s.db,
				`INSERT IGNORE INTO event_message { source: 'im', external_id: $ext, event_id: $evId,
					sender_name: $sn, sender_id: $sid, body: $body, occurred_at: $at,
					received_at: $recv, mentioned: $mentioned };`,
				map[string]any{
					"ext": ev.ExternalID, "evId": seg.ID, "sn": ev.SenderName, "sid": ev.SenderID,
					"body": ev.Body, "at": msgAt, "recv": ev.ReceivedAt.UTC(), "mentioned": mentioned,
				}); err != nil {
				if isUniqueViolation(err) {
					return Event{}, ChangeDuplicate, nil
				}
				return Event{}, "", err
			}
			var rows []eventRow
			if !msgAt.Before(seg.OccurredAt) {
				rows, err = store.QueryMany[eventRow](ctx, s.db,
					`UPDATE type::record($id) SET message_count = message_count + 1, kind = $kind,
						title = $title, body = $body, body_truncated = $truncated,
						sender_name = $sn, sender_id = $sid, conversation_name = $cn,
						occurred_at = $at, status = 'unread'
					 RETURN AFTER;`,
					map[string]any{
						"id": seg.ID, "kind": kind, "title": ev.Title, "body": ev.Body,
						"truncated": ev.BodyTruncated, "sn": ev.SenderName, "sid": ev.SenderID,
						"cn": ev.ConversationName, "at": msgAt,
					})
			} else {
				rows, err = store.QueryMany[eventRow](ctx, s.db,
					`UPDATE type::record($id) SET message_count = message_count + 1, kind = $kind,
						status = 'unread' RETURN AFTER;`,
					map[string]any{"id": seg.ID, "kind": kind})
			}
			if err != nil {
				return Event{}, "", err
			}
			if len(rows) == 0 {
				return Event{}, ChangeDuplicate, nil
			}
			return rows[0].event(), change, nil
		}
	}

	kind := ev.Kind
	if kind != KindIMPrivate {
		if mentioned {
			kind = KindIMGroupAt
		} else {
			kind = KindIMGroup
		}
	}
	rows, err := store.QueryMany[eventRow](ctx, s.db,
		`INSERT IGNORE INTO event_item {
			source: 'im', kind: $kind, external_id: $ext, title: $title, body: $body,
			body_truncated: $truncated, sender_name: $sn, sender_id: $sid,
			conversation_name: $cn, conversation_id: $conv, message_count: 1,
			occurred_at: $at, received_at: $recv, status: 'unread',
			notify_state: 'not_sent', notify_error: '', oa_state: '', oa_instance_id: ''
		};`,
		map[string]any{
			"kind": kind, "ext": ev.ExternalID, "title": ev.Title, "body": ev.Body,
			"truncated": ev.BodyTruncated, "sn": ev.SenderName, "sid": ev.SenderID,
			"cn": ev.ConversationName, "conv": conv, "at": msgAt, "recv": ev.ReceivedAt.UTC(),
		})
	if err != nil {
		if isUniqueViolation(err) {
			return Event{}, ChangeDuplicate, nil
		}
		return Event{}, "", err
	}
	if len(rows) == 0 {
		return Event{}, ChangeDuplicate, nil
	}
	seg := rows[0].event()
	if _, err := store.QueryMany[messageRow](ctx, s.db,
		`INSERT IGNORE INTO event_message { source: 'im', external_id: $ext, event_id: $evId,
			sender_name: $sn, sender_id: $sid, body: $body, occurred_at: $at,
			received_at: $recv, mentioned: $mentioned };`,
		map[string]any{
			"ext": ev.ExternalID, "evId": seg.ID, "sn": ev.SenderName, "sid": ev.SenderID,
			"body": ev.Body, "at": msgAt, "recv": ev.ReceivedAt.UTC(), "mentioned": mentioned,
		}); err != nil && !isUniqueViolation(err) {
		return Event{}, "", err
	}
	return seg, ChangeCreated, nil
}

// findMessage looks up an IM message by its source event id.
func (s *Store) findMessage(ctx context.Context, source, externalID string) (messageRow, bool, error) {
	rows, err := store.QueryMany[messageRow](ctx, s.db,
		`SELECT * FROM event_message WHERE source = $source AND external_id = $ext LIMIT 1;`,
		map[string]any{"source": source, "ext": externalID})
	if err != nil {
		return messageRow{}, false, err
	}
	if len(rows) == 0 {
		return messageRow{}, false, nil
	}
	return rows[0], true, nil
}

// IMEventsForBackfill returns every IM event row (without triage decoration)
// for the display backfill (conversation name + composed title).
func (s *Store) IMEventsForBackfill(ctx context.Context) ([]Event, error) {
	rows, err := store.QueryMany[eventRow](ctx, s.db,
		`SELECT * FROM event_item WHERE source = 'im' ORDER BY occurred_at DESC;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]Event, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.event())
	}
	return out, nil
}

// LatestIMMessage returns the newest message of an IM conversation segment.
func (s *Store) LatestIMMessage(ctx context.Context, eventID string) (Message, bool, error) {
	rows, err := store.QueryMany[messageRow](ctx, s.db,
		`SELECT * FROM event_message WHERE event_id = $id ORDER BY occurred_at DESC LIMIT 1;`,
		map[string]any{"id": eventID})
	if err != nil || len(rows) == 0 {
		return Message{}, false, err
	}
	r := rows[0]
	return Message{
		SenderName: r.SenderName, SenderID: r.SenderID, Body: r.Body,
		OccurredAt: r.OccurredAt, Mentioned: r.Mentioned,
	}, true, nil
}

// UpdateEventDisplay rewrites the display fields (conversation_name, title)
// of one event; used by the IM display backfill.
func (s *Store) UpdateEventDisplay(ctx context.Context, id, convName, title string) error {
	_, err := store.QueryMany[eventRow](ctx, s.db,
		`UPDATE type::record($id) SET conversation_name = $cn, title = $title RETURN AFTER;`,
		map[string]any{"id": id, "cn": convName, "title": title})
	return err
}

// MailEventsForBackfill returns mail events whose content is still missing
// (title 「新邮件」 or empty sender / body) for the mail detail backfill.
func (s *Store) MailEventsForBackfill(ctx context.Context) ([]Event, error) {
	rows, err := store.QueryMany[eventRow](ctx, s.db,
		`SELECT * FROM event_item WHERE source = 'mail' AND (title = $fallback OR sender_name = '' OR body = '') ORDER BY occurred_at DESC;`,
		map[string]any{"fallback": mailFallbackTitle})
	if err != nil {
		return nil, err
	}
	out := make([]Event, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.event())
	}
	return out, nil
}

// UpdateEventMailDetail rewrites the content fields (title, body, sender_name)
// of one mail event; used by the mail detail backfill.
func (s *Store) UpdateEventMailDetail(ctx context.Context, id, title, body string, truncated bool, senderName string) error {
	_, err := store.QueryMany[eventRow](ctx, s.db,
		`UPDATE type::record($id) SET title = $title, body = $body, body_truncated = $truncated, sender_name = $sender RETURN AFTER;`,
		map[string]any{"id": id, "title": title, "body": body, "truncated": truncated, "sender": senderName})
	return err
}

// LegacyMarkerKey marks the one-off IM aggregation legacy-ledger wipe.
const LegacyMarkerKey = "im_aggregation_v1"

// ClearLegacyLedger wipes the pre-aggregation ledger (per-message IM events
// and every triage / case derived from them) exactly once: when the
// event_maintenance marker is absent it clears event_item, event_message,
// triage and triage_case in one transaction and writes the marker; on later
// boots the marker is present and nothing is touched.
func (s *Store) ClearLegacyLedger(ctx context.Context, now time.Time) error {
	rows, err := store.QueryMany[map[string]any](ctx, s.db,
		`SELECT * FROM event_maintenance WHERE key = $k LIMIT 1;`, map[string]any{"k": LegacyMarkerKey})
	if err != nil {
		return err
	}
	if len(rows) > 0 {
		return nil
	}
	vars := map[string]any{"k": LegacyMarkerKey, "now": now.UTC()}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION;`, Vars: vars},
		{SQL: `DELETE event_item;`, Vars: vars},
		{SQL: `DELETE event_message;`, Vars: vars},
		{SQL: `DELETE triage;`, Vars: vars},
		{SQL: `DELETE triage_case;`, Vars: vars},
		{SQL: `INSERT IGNORE INTO event_maintenance { key: $k, done_at: $now };`, Vars: vars},
		{SQL: `COMMIT TRANSACTION;`, Vars: vars},
	}
	if err := store.QueryRaw(ctx, s.db, &queries); err != nil {
		return err
	}
	for i := range queries {
		if queries[i].Result.Status != "OK" {
			return fmt.Errorf("清空旧账本失败: %s", queries[i].Result.Status)
		}
	}
	return nil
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
	triageFilter := strings.TrimSpace(f.Triage)
	if !ValidTriageFilter(triageFilter) {
		return ListResult{}, fmt.Errorf("triage 只能是 deciding、closed 或 none")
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
			" OR string::lowercase(sender_name) CONTAINS $q OR string::lowercase(conversation_name) CONTAINS $q" +
			" OR type::string(id) IN (SELECT VALUE event_id FROM event_message WHERE source = 'im'" +
			" AND (string::lowercase(body) CONTAINS $q OR string::lowercase(sender_name) CONTAINS $q)))",
	}
	if status == StatusActive {
		where = append(where, "status != 'ignored'")
	} else {
		where = append(where, "status = $status")
		vars["status"] = status
	}
	switch triageFilter {
	case TriageDeciding:
		where = append(where, "type::string(id) IN (SELECT VALUE event_id FROM triage WHERE current = true AND state = 'done' AND decision = 'open')")
	case TriageClosed:
		where = append(where, "type::string(id) IN (SELECT VALUE event_id FROM triage WHERE current = true AND state = 'done' AND decision != 'open')")
	case TriageNone:
		// 未研判、研判中或研判失败：没有一条已完成的当前研判。
		where = append(where, "type::string(id) NOT IN (SELECT VALUE event_id FROM triage WHERE current = true AND state = 'done')")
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
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ev := r.event()
		items = append(items, ev)
		ids = append(ids, ev.ID)
	}
	states := s.triageStates(ctx, ids)
	for i := range items {
		b := states[items[i].ID]
		if b.State != "" {
			items[i].TriageState = b.State
		}
		if b.State != "none" && items[i].MessageCount > b.MessageCount {
			items[i].TriageHasNew = true
		}
	}
	unread, err := s.UnreadCount(ctx)
	if err != nil {
		return ListResult{}, err
	}
	return ListResult{Items: items, NextBefore: next, Unread: unread}, nil
}
