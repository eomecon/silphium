// Package core defines the agent loop contract: one Input in, a stream of
// Events out.
//
// The package must not import internal/store or internal/transport. Everything
// it needs arrives through Input or one of the interfaces below, so the same
// core can be driven by the CLI today and by a TUI later.
package core

import (
	"context"
	"encoding/json"
	"time"
)

// Core runs one interaction: assemble the context, generate, propose memory.
type Core interface {
	// Run starts a run and streams its events. The channel closes when the run
	// reaches a terminal state. The error covers failures to start at all.
	Run(ctx context.Context, in Input) (<-chan Event, error)
}

// Memory is the knowledge store the core talks to. v1 only writes candidates;
// adopting one is a human decision.
type Memory interface {
	Recall(ctx context.Context, q Query) ([]Item, error)
	// Pinned is the always-on channel: adopted, pinned memories that are
	// injected every turn whether or not the current input matches them. They
	// are packed into limitChars (total content characters, <=0 means no
	// limit); the rows that did not fit come back separately so the caller can
	// say so instead of losing a rule silently.
	Pinned(ctx context.Context, limitChars int) (kept, overflow []Item, err error)
	Propose(ctx context.Context, c Candidate) (string, error)
	Adopt(ctx context.Context, id string) error
}

// Tools is the tool registry. v1 has no tools; the interface exists so adding
// them later does not change Core.
type Tools interface {
	List() []Tool
	Execute(ctx context.Context, name string, args json.RawMessage) (string, error)
}

// Tool describes one callable tool. Description is what the model reads to
// decide when the tool applies, so it should say when to use it, not just what
// it does.
type Tool struct {
	Name        string
	Description string
	Schema      string // JSON Schema
	Capability  string // read | write | exec | net
}

// Input is one user turn plus the context assembled for it.
type Input struct {
	RunID     string
	SessionID string
	// Executor names the path producing this run (web chat, CLI chat, ...).
	// Debug capture records it on every model call.
	Executor string
	// TurnID is the user turn that started this run, used to correlate calls.
	TurnID string
	// ProjectPath is the project directory bound to the session, empty for
	// chat-only sessions. It is environment context, not user input.
	ProjectPath string
	Text        string
	History     []Message
	// Summary is the compacted digest of the turns that are no longer sent
	// verbatim. It travels as its own system message, labelled as background:
	// a summary that reads like an instruction makes the model act on the past
	// instead of answering the present.
	Summary  string
	Memories []Item
	// Docs are knowledge-base snippets retrieved for this turn. They travel
	// with the recalled memories as dynamic background, after the history, so
	// the stable prefix stays cacheable.
	Docs        []DocHit
	Attachments []Attachment
}

// DocHit is one knowledge-base document snippet offered to the model as
// background. Content is a clipped excerpt, never the whole document.
type DocHit struct {
	ID      string
	Title   string
	Scope   string
	Content string
}

// Message is one past turn included in the context.
type Message struct {
	Role    string
	Content string
}

// Attachment is a file or a long text attached to the current turn.
type Attachment struct {
	Name   string
	Mime   string
	Size   int64
	Path   string
	SHA256 string
}

// Query narrows a recall request.
type Query struct {
	Text string
	// Scope is a single scope filter; Scopes is the multi-scope form the core
	// uses ("person" and "project" in one recall). Either may be empty.
	Scope  string
	Scopes []string
	Limit  int
	// Source names the entry point that issued the recall ("chat", "kb_search",
	// ...). It is only used for telemetry such as zero-hit events.
	Source string
}

// Item is one memory returned by Recall. It carries everything needed to point
// back at the conversation that produced it: the source turn, its session and
// its sequence number.
type Item struct {
	ID            string
	Scope         string
	Type          string
	Content       string
	Status        string
	SourceTurn    string
	SourceSession string
	SourceSeq     int
	// SourceTask names the exec_task run this memory was concluded from. Empty
	// for memories extracted from a conversation turn.
	SourceTask string
	Pinned     bool
	Importance float64
	ValidFrom  *time.Time
	ValidUntil *time.Time
	DeletedAt  *time.Time
	UseCount   int
	LastUsedAt *time.Time
	Tags       []string
	CreatedAt  time.Time

	// Governance fields: who produced the row, who adopted it, optimistic
	// revision, and attribution counters written by kb_event consumers.
	Origin         string
	AdoptedBy      string
	Rev            int
	InjectCount    int
	FetchCount     int
	CiteCount      int
	OKCount        int
	FailCount      int
	LastAccessedAt *time.Time
}

// Candidate is a memory proposed by the core and not yet adopted.
type Candidate struct {
	Scope      string
	Type       string
	Content    string
	SourceTurn string
	// SourceTask points at the task_run a conclusion came from; empty for
	// candidates extracted from a conversation turn.
	SourceTask string
	Dedupe     string
	// Tags label where a candidate came from when the origin is not a turn
	// (archived-session) or when it spans more than one. They are stored with
	// the row, not used for deduplication.
	Tags []string
	// Origin names who produced the candidate (extractor, agent, human); empty
	// defaults to extractor.
	Origin string
	// CreatedByTurn is the turn whose tool call proposed the candidate.
	CreatedByTurn string
}

// EventType names a streamed event. The values match the run_event table.
type EventType string

const (
	EventRunStart       EventType = "run.start"
	EventTextDelta      EventType = "text.delta"
	EventToolCall       EventType = "tool.call"
	EventToolResult     EventType = "tool.result"
	EventMemoryProposed EventType = "memory.proposed"
	// EventPinnedSkipped carries the pinned memories that did not fit the
	// per-turn budget. They are not injected, and a pinned rule that vanishes
	// without a word is the failure the budget rule exists to prevent, so the
	// transport prints them and the event keeps them in the stream.
	EventPinnedSkipped EventType = "memory.pinned_skipped"
	// EventMemoryInjected reports which memory rows entered this run's prompt,
	// once, before the first model call. It is what lets a transport record the
	// injection on the turn it stores, and what lets an evaluator tell "never
	// recalled" apart from "recalled but unused". A run that injected nothing
	// emits no event: the absent event and an empty list mean the same.
	EventMemoryInjected EventType = "memory.injected"
	EventRunEnd         EventType = "run.end"
	EventError          EventType = "error"
)

// RunState is where a run stands. awaiting_approval arrives with tools.
type RunState string

const (
	RunQueued  RunState = "queued"
	RunRunning RunState = "running"
	RunDone    RunState = "done"
	RunFailed  RunState = "failed"
	RunAborted RunState = "aborted"
)

// Error codes carried by an error event, and by a run.end that did not reach
// done. They are plain strings on purpose: an error must survive a round trip
// through run_event.payload, and a Go error value does not.
const (
	CodeCanceled = "canceled" // the caller cancelled the run
	CodeInternal = "internal" // the core itself failed
	// CodeUpstream means the model endpoint failed before a stream existed
	// (unreachable, bad url). Errors inside a stream keep the model client's own
	// code, such as HTTP_500 or stream_truncated.
	CodeUpstream = "upstream"
	// CodeToolRounds means the model kept asking for tools past the limit. The
	// answer is cut off on purpose: a run that loops forever spends money and
	// never finishes.
	CodeToolRounds = "tool_rounds_exceeded"
)

// Event is one item in the run stream.
type Event struct {
	Type    EventType
	RunID   string
	Seq     int
	Text    string          // text.delta
	State   RunState        // run.start, run.end
	Payload json.RawMessage // event specific payload
	Code    string          // error, and run.end when it is not done
	Message string          // error detail, paired with Code; human readable
	At      time.Time
}

// Ended reports whether ev is the run.end of a successfully finished run.
func (ev Event) Ended() bool {
	return ev.Type == EventRunEnd && ev.State == RunDone
}
