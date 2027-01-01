// Package triage is 事件研判（triage）: after an event lands in the inbox ledger
// (internal/events), a background worker asks the model for a structured
// reading of it — category, cited evidence, draft answer or handling advice,
// and a verdict — while every number (counts, consecutive days, source-value
// comparison) is computed by code from the ledger. Acceptance checks C1–C5
// re-verify the output deterministically; when any fails the displayed verdict
// is forced to unknown and the human decides.
//
// Nothing is sent to DingTalk unless the user adopts or corrects a triage and
// explicitly calls Send; triage itself is one human decision away from any
// outbound message.
package triage

import "time"

// Triage states (lifecycle of one triage run).
const (
	StateRunning = "running"
	StateDone    = "done"
	StateFailed  = "failed"
)

// List states (what /api/events/items reports as triage_state).
const (
	ListNone     = "none"
	ListRunning  = "running"
	ListDeciding = "deciding"
	ListClosed   = "closed"
	ListFailed   = "failed"
)

// Decisions.
const (
	DecisionOpen      = "open"
	DecisionAdopted   = "adopted"
	DecisionCorrected = "corrected"
	DecisionIgnored   = "ignored"
)

// Send states.
const (
	SendNotSent       = "not_sent"
	SendSent          = "sent"
	SendFailed        = "failed"
	SendNotApplicable = "not_applicable"
)

// Verdicts.
const (
	VerdictYes     = "yes"
	VerdictNo      = "no"
	VerdictUnknown = "unknown"
)

// Evidence types.
const (
	EvidenceMemory = "memory"
	EvidenceCMDB   = "cmdb"
	EvidenceKB     = "kb"
)

// Source-value comparison results.
const (
	CompareUnchanged = "unchanged"
	CompareChanged   = "changed"
	CompareFirst     = "first"
)

// Check codes (fixed five, display order).
const (
	CheckC1 = "C1"
	CheckC2 = "C2"
	CheckC3 = "C3"
	CheckC4 = "C4"
	CheckC5 = "C5"
)

// InitialSendState is the send_state a fresh done triage starts in: only IM
// private / group-@me events can be answered, the rest are not applicable.
func InitialSendState(eventKind string) string {
	switch eventKind {
	case "im_private", "im_group_at":
		return SendNotSent
	default:
		return SendNotApplicable
	}
}

// InScope reports whether an event kind is triaged automatically. im_group
// (group chatter without @me) stays out to keep noise down.
func InScope(kind string) bool {
	switch kind {
	case "im_private", "im_group_at", "mail", "oa_approval":
		return true
	default:
		return false
	}
}

// Evidence is one cited source: type + reference id + the value/version the
// code read from the store at generation time (the model only picks ref_id and
// writes the note — it never supplies value or version).
type Evidence struct {
	Type    string `json:"type"`
	RefID   string `json:"ref_id"`
	Title   string `json:"title"`
	Value   string `json:"value"`
	Version string `json:"version"`
	Note    string `json:"note"`
}

// CapturedEvidence is the case-snapshot form: the same fields plus when the
// value was captured.
type CapturedEvidence struct {
	Evidence
	CapturedAt time.Time `json:"captured_at"`
}

// LastCase summarizes the previous closed case of the same category.
type LastCase struct {
	ClosedAt time.Time `json:"closed_at"`
	Decision string    `json:"decision"`
	Answer   string    `json:"answer"`
}

// Metrics are the numbers computed by code from the ledger (never by the
// model).
type Metrics struct {
	Same7d          int       `json:"same_7d"`
	Same30d         int       `json:"same_30d"`
	SameTotal       int       `json:"same_total"`
	ConsecutiveDays int       `json:"consecutive_days"`
	LastCase        *LastCase `json:"last_case,omitempty"`
	SourceCompare   string    `json:"source_compare"`
	OldValue        string    `json:"old_value,omitempty"`
	NewValue        string    `json:"new_value,omitempty"`
}

// Check is one acceptance-check result.
type Check struct {
	Code   string `json:"code"`
	Pass   bool   `json:"pass"`
	Detail string `json:"detail"`
}

// Correction records one human change made when correcting a triage.
type Correction struct {
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// Triage is one triage record (the current one for an event is what the API
// returns).
type Triage struct {
	ID        string `json:"id"`
	EventID   string `json:"event_id"`
	EventKind string `json:"event_kind"`
	State     string `json:"state"`
	Current   bool   `json:"current"`
	Error     string `json:"error"`
	// MessageCount is how many segment messages this run saw; an event whose
	// message_count is larger has 「有新消息」 since this triage.
	MessageCount int          `json:"message_count"`
	Category     string       `json:"category"`
	CategoryDef  string       `json:"category_def"`
	Evidence     []Evidence   `json:"evidence"`
	Draft        string       `json:"draft"`
	Metrics      Metrics      `json:"metrics"`
	Checks       []Check      `json:"checks"`
	Verdict      string       `json:"verdict"`
	AIVerdict    string       `json:"ai_verdict"`
	Decision     string       `json:"decision"`
	Corrections  []Correction `json:"corrections"`
	SendState    string       `json:"send_state"`
	SendError    string       `json:"send_error"`

	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	DecidedAt  *time.Time `json:"decided_at"`
	SentAt     *time.Time `json:"sent_at"`
}

// Message is one IM message inside the conversation segment an IM event
// stands for.
type Message struct {
	SenderName string    `json:"sender_name"`
	SenderID   string    `json:"sender_id"`
	Body       string    `json:"body"`
	OccurredAt time.Time `json:"occurred_at"`
	Mentioned  bool      `json:"mentioned"`
}

// Case is one row of the append-only case ledger (triage_case). Ignored
// decisions are never written here.
type Case struct {
	ID               string             `json:"id"`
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
