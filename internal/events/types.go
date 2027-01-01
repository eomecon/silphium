// Package events is the 事件收件箱 (events inbox): DingTalk events — IM private
// and group messages (including @me), OA approvals waiting for the user, and new
// mail — are ingested through long-lived `dws` listeners, normalized into one
// Event model, stored in SurrealDB, and optionally pushed back to the user as a
// DingTalk direct message.
//
// This package never replies to anyone: the only outbound DingTalk message is
// the self notification built in notify.go.
package events

import "time"

// Sources (fixed set).
const (
	SourceIM   = "im"
	SourceOA   = "oa"
	SourceMail = "mail"
)

// Sources is the fixed display order of sources.
var Sources = []string{SourceIM, SourceOA, SourceMail}

// Event kinds (fixed five, see docs/spec/events/events.md).
const (
	KindIMPrivate  = "im_private"
	KindIMGroupAt  = "im_group_at"
	KindIMGroup    = "im_group"
	KindOAApproval = "oa_approval"
	KindMail       = "mail"
)

// Event statuses.
const (
	StatusUnread  = "unread"
	StatusRead    = "read"
	StatusIgnored = "ignored"
	// StatusActive is a list filter alias: unread + read (everything except ignored).
	StatusActive = "active"
)

// Notification states.
const (
	NotifyNotSent = "not_sent"
	NotifySent    = "sent"
	NotifyFailed  = "failed"
)

// OA approval states (only set on oa_approval events).
const (
	OAStatePending = "pending"
	OAStateDone    = "done"
)

// Source runtime states.
const (
	StateConnected    = "connected"
	StateWaitingLogin = "waiting_login"
	StateDisconnected = "disconnected"
	StatePaused       = "paused"
)

// notifyKinds is the fixed default notification rule (R6): these kinds notify
// the user; im_group only lands in the ledger.
var notifyKinds = map[string]bool{
	KindIMPrivate:  true,
	KindIMGroupAt:  true,
	KindOAApproval: true,
	KindMail:       true,
}

// KindLabels are the user-facing names shown in notifications and the page.
var KindLabels = map[string]string{
	KindIMPrivate:  "私聊消息",
	KindIMGroupAt:  "群聊 @我",
	KindIMGroup:    "群聊消息",
	KindOAApproval: "待我审批",
	KindMail:       "新邮件",
}

// SourceOf returns the source that owns an event kind ("" for unknown kinds).
func SourceOf(kind string) string {
	switch kind {
	case KindIMPrivate, KindIMGroupAt, KindIMGroup:
		return SourceIM
	case KindOAApproval:
		return SourceOA
	case KindMail:
		return SourceMail
	}
	return ""
}

// ValidSource reports whether source is one of im / oa / mail.
func ValidSource(source string) bool {
	return source == SourceIM || source == SourceOA || source == SourceMail
}

// ValidStatus reports whether status is one of the three persisted statuses.
func ValidStatus(status string) bool {
	return status == StatusUnread || status == StatusRead || status == StatusIgnored
}

// Event is one normalized inbox item.
type Event struct {
	ID               string     `json:"id"`
	Source           string     `json:"source"`
	Kind             string     `json:"kind"`
	ExternalID       string     `json:"-"`
	Title            string     `json:"title"`
	Body             string     `json:"body"`
	BodyTruncated    bool       `json:"body_truncated"`
	SenderName       string     `json:"sender_name"`
	SenderID         string     `json:"sender_id"`
	ConversationName string     `json:"conversation_name"`
	ConversationID   string     `json:"conversation_id"`
	OccurredAt       time.Time  `json:"occurred_at"`
	ReceivedAt       time.Time  `json:"received_at"`
	Status           string     `json:"status"`
	NotifyState      string     `json:"notify_state"`
	NotifiedAt       *time.Time `json:"notified_at,omitempty"`
	NotifyError      string     `json:"notify_error"`
	OAState          string     `json:"oa_state"`
	OAInstanceID     string     `json:"-"`
}

// ListFilter filters ListEvents.
type ListFilter struct {
	// Status is active (default, unread+read), unread, read or ignored.
	Status string
	Source string
	Kind   string
	Q      string
	// Before is the opaque cursor returned as next_before by the previous page:
	// "<occurred_at RFC3339Nano>|<record id>".
	Before string
	Limit  int
}

// ListResult is one page of events plus the cursor and the global unread count.
type ListResult struct {
	Items      []Event `json:"items"`
	NextBefore string  `json:"next_before"`
	Unread     int     `json:"unread"`
}

// ListenerStatus reports one long-lived dws listener.
type ListenerStatus struct {
	Kind   string `json:"kind"`
	State  string `json:"state"`
	Detail string `json:"detail"`
}

// SourceStatus is the combined runtime + persisted view of one source.
type SourceStatus struct {
	Source      string           `json:"source"`
	State       string           `json:"state"`
	Detail      string           `json:"detail"`
	Paused      bool             `json:"paused"`
	LastEventAt *time.Time       `json:"last_event_at,omitempty"`
	Listeners   []ListenerStatus `json:"listeners,omitempty"`
	Dropped     int              `json:"dropped"`
	LastDrop    string           `json:"last_drop"`
}
