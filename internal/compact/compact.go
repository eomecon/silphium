// Package compact keeps the conversation sent to the model inside a token
// budget.
//
// Three steps, cheapest first, the same order the design fixes (docs/
// memory-redesign.md 3.5):
//
//  1. Replace old tool output with a one-line stub. No model call; often enough
//     on its own, because exec_task dumps are the bulk of a long session.
//  2. Fold the middle of the conversation into a structured summary with a
//     small model, keeping the newest turns verbatim.
//  3. If the summary chain cannot be written, fall back to the old turn-count
//     truncation and say so. Nothing in this package is allowed to interrupt a
//     conversation.
//
// The original turns are never touched: compaction only decides what is sent.
// The rows live in conversation_summary and the turn table, so /history and
// search_turns can always reach the text that was folded away.
package compact

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/eomecon/silphium/internal/core"
)

// Defaults from the design. Budget is in estimated tokens for the history, not
// the whole prompt: the system prompt, pinned memories and recall have their
// own caps in section four.
const (
	DefaultBudget          = 8000
	DefaultMaxSummaryRunes = 2000
	// DefaultToolStubRunes is the size above which an old tool result is worth
	// replacing. A stub of one line saves the prompt a paragraph per call.
	DefaultToolStubRunes = 1500
	// DefaultToolKeepTurns protects the newest turns from trimming: those tool
	// results are usually what the model is working from right now.
	DefaultToolKeepTurns = 4
	// DefaultFallbackTurns is the old replay window, used only when a summary
	// chain cannot be written at all.
	DefaultFallbackTurns = 20

	// DefaultWatermarkPercent is the safe watermark after an event, as a
	// percent of Budget.
	DefaultWatermarkPercent = 60
	MinWatermarkPercent     = 10
	MaxWatermarkPercent     = 95

	// ModeEvent is the event-driven locked-version compactor (default).
	ModeEvent = "event"
	// ModeLegacy is the old progressive compactor, kept as the rollback
	// switch (SILPHIUM_COMPACT_MODE=legacy).
	ModeLegacy = "legacy"
)

// Cooldown bounds: 30s doubling to 300s. Single-user chat, so a 15 minute pause
// reads as a hung program; five minutes is the design's ceiling.
const (
	cooldownBase = 30 * time.Second
	cooldownMax  = 300 * time.Second
)

// Estimate is the token proxy for one string: one token per three runes.
//
// Deliberately conservative for Chinese (roughly one token per character in
// real tokenizers means we under-count by about 2x... in the safe direction:
// the estimate is larger than the truth for CJK, so we compact earlier rather
// than overflow the window). English and code are over-counted, which the
// design accepts until a real tokenizer is wired in.
func Estimate(text string) int {
	n := utf8.RuneCountInString(text)
	if n == 0 {
		return 0
	}
	return (n + 2) / 3
}

// Turn is one message the compactor may send. It mirrors the fields of a stored
// turn the compactor needs, kept local so the package can be tested without a
// database and without importing store.
type Turn struct {
	ID      string
	Seq     int
	Role    string // user | assistant | tool
	Content string
	// Calls is what an assistant turn asked the tools for. The turn table
	// stores text only today, so persisted history carries none; a caller that
	// has them (a replay from run_event) gets file tracking for free.
	Calls []Call
}

// Call is one tool invocation attached to an assistant turn.
type Call struct {
	Name      string
	Arguments string
	Result    string
}

// Summary is one conversation_summary row, as the compactor sees it.
type Summary struct {
	ID         string
	FromSeq    int
	ToSeq      int
	Content    string
	Turns      int
	Focus      string
	Model      string
	Supersedes string

	Version       int
	Locked        bool
	LockedAt      time.Time
	LockedSlot    string
	Kind          string // summary | stub | legacy | ""
	StubMap       []Stub
	InputHash     string
	CacheKey      string
	PromptVersion string
	WatermarkPct  int
	FilesHash     string
	// LegacyTailPending is a read-only marker from LockedSummary: the row is
	// a legacy tail (locked=false, version NONE) newer than the locked row
	// and must be adopted before the next event. Never stored.
	LegacyTailPending bool
	// LockedBaseVersion is a read-only marker from LockedSummary: the
	// locked row's version (0 when none). For a legacy tail it is the old
	// locked row's version, used as AdoptLegacyTail's CAS expectation.
	LockedBaseVersion int
}

// compact_version reasons (mirror store.Reason*).
const (
	ReasonCompress = "compress"
	ReasonStub     = "stub"
	ReasonManual   = "manual"
	ReasonRecycle  = "recycle"
	ReasonLegacy   = "legacy"
)

// Stub is one frozen tool-output placeholder in a locked version's stub map.
type Stub struct {
	Seq  int    `json:"seq"`
	Text string `json:"text"`
}

// SessionVersion is the compact_version view read from the session row; the
// compact_version is the context version, distinct from a summary row version.
type SessionVersion struct {
	CompactVersion       int
	CompactVersionAt     time.Time
	CompactVersionReason string
	LastSentVersion      int
}

// LockRequest is the input of LockVersion (mirror of store.LockRequest).
type LockRequest struct {
	// ExpectedVersion is the locked row version read before this write; 0
	// when there is none.
	ExpectedVersion int
	// ExpectUnlock is 1 when a locked row existed, 0 otherwise.
	ExpectUnlock int
	// ExpectSessionVersion is session.compact_version read before this write
	// (0 when absent). Always checked.
	ExpectSessionVersion int
	// New carries the row fields; Version is assigned by the store.
	New Summary
	// Reason is session.compact_version_reason: compress | stub | manual.
	Reason string
}

// LockResult is what LockVersion and AdoptLegacyTail return: the row written
// and the session context version after the write (SV+1).
type LockResult struct {
	Row            Summary
	CompactVersion int
}

var (
	ErrLockConflict    = errors.New("compact: lock conflict")
	ErrRecycleConflict = errors.New("compact: recycle conflict")
)

// Store is the persistence seam: the summary chain plus the event-mode locked
// version operations.
type Store interface {
	// LatestSummary / AppendSummary are the legacy (progressive) path's seam.
	LatestSummary(ctx context.Context, sessionID string) (Summary, bool, error)
	AppendSummary(ctx context.Context, sessionID string, s Summary) (Summary, error)

	// LockedSummary returns the locked version with the largest to_seq; a
	// newer legacy tail is returned with LegacyTailPending=true.
	LockedSummary(ctx context.Context, sessionID string) (Summary, bool, error)
	// LegacyTail returns the newest legacy tail row (locked=false, version
	// NONE), found=false when there is none.
	LegacyTail(ctx context.Context, sessionID string) (Summary, bool, error)
	// AdoptLegacyTail promotes the newest legacy tail to locked (B2).
	AdoptLegacyTail(ctx context.Context, sessionID string, expectLockedVersion, expectSessionVersion int) (LockResult, bool, error)
	// LockVersion atomically unlocks the old locked row, inserts the new one
	// and bumps session.compact_version.
	LockVersion(ctx context.Context, sessionID string, req LockRequest) (LockResult, error)
	// SessionVersion returns compact_version/reason/at/last_sent_version.
	SessionVersion(ctx context.Context, sessionID string) (SessionVersion, error)
}

// Summarizer is the model half: one request, one eight-section summary back.
type Summarizer interface {
	Summarize(ctx context.Context, req Request) (string, error)
}

// Extractor distils memory candidates from text about to be folded away.
//
// It exists so the raw turns are captured as long-term memory *before* the
// summary replaces them (Hermes' on_pre_compress). Folding a segment is the one
// moment a fact is guaranteed to leave the model's context, so it is the moment
// worth extracting at, not only per turn.
type Extractor interface {
	FromTexts(ctx context.Context, texts []string) []core.Candidate
}

// Request is one summarization call. Shrink > 0 means "rewrite the summary
// below this length, keep the section structure".
type Request struct {
	Model      string
	Focus      string
	Previous   string
	Transcript string
	Files      []string
	Shrink     int
	// Limit is the character cap stated to the model. Zero means
	// DefaultMaxSummaryRunes.
	Limit int
}

// Compactor decides what context to send and writes the rolling summary chain.
//
// One instance lives for the length of a session, because the cooldown state is
// per conversation: a model endpoint that just failed twice should not be
// hammered once per turn.
type Compactor struct {
	Store      Store
	Summarizer Summarizer
	// Model is the summarizer model (SILPHIUM_EXTRACT_MODEL). Empty leaves the
	// summarizer's own default in place.
	Model string
	// MainModel is retried once when the summarizer model fails. Empty skips
	// the retry (echo mode, or no second model configured).
	MainModel string

	Budget          int
	MaxSummaryRunes int
	ToolStubRunes   int
	ToolKeepTurns   int
	FallbackTurns   int

	// WatermarkPercent is the safe watermark after an event, percent of
	// Budget. Zero means DefaultWatermarkPercent. Ignored in legacy mode.
	WatermarkPercent int
	// Mode is ModeEvent (default, "" treated as event) or ModeLegacy.
	Mode string

	// Extractor distils candidates from the segment about to be folded. nil
	// disables pre-compaction extraction.
	Extractor Extractor
	// OnPreCompress receives the candidates extracted just before folding.
	// nil keeps them nowhere; the transport wires this to memory.Propose.
	OnPreCompress func(ctx context.Context, candidates []core.Candidate)

	// Now is the clock. Tests advance it to walk through the cooldown.
	Now func() time.Time
	// Logf receives one line per decision that a human may want to see. nil
	// keeps the package silent; the transport prints its own result line.
	Logf func(format string, args ...any)

	mu          sync.Mutex
	failures    int
	pausedUntil time.Time
}

// Result is what one compaction pass decided, in the terms the terminal reports:
// how much was sent before and after, where the cut fell, and which rung of the
// failure ladder was used.
type Result struct {
	// Summary is the row now in force (the previous one when nothing changed).
	Summary    Summary
	HasSummary bool
	// History is the original text to send, after trimming, in seq order.
	History []Turn

	Before int
	After  int

	// Trimmed counts tool results replaced by a stub in this pass.
	Trimmed int
	// CutSeq is the first seq kept verbatim. Zero when nothing was compressed.
	CutSeq int
	// FromSeq/ToSeq/Turns describe the segment folded into the new summary.
	FromSeq int
	ToSeq   int
	Turns   int

	// Fallback means the deterministic summary was used because the model
	// failed. Truncated means even that could not be stored, so the old
	// turn-count window is what gets sent.
	Fallback  bool
	Truncated bool
	// Paused is how long the compressor is cooling down after a failure.
	Paused time.Duration
	// Skipped means the context already fit the budget.
	Skipped bool
	// Note is the one human-readable reason for the ladder rung taken.
	Note string

	// Version is the session.compact_version in force after this pass (the
	// context version, distinct from a row's Version).
	Version int
	// Locked means the result corresponds to a locked version.
	Locked bool
	// Watermark is the resolved watermark percent (also set in legacy mode
	// for display).
	Watermark int
	// FromCache is reserved for M2; always false in M1.
	FromCache bool
	// Kind is the effective locked version's kind: summary | stub | legacy | "".
	Kind string
	// Stubbed counts stubs frozen into stub_map by this event.
	Stubbed int
	// LockedRowVersion is the effective locked row's version (row sequence).
	LockedRowVersion int
	// Conflict is true when another writer won the race and this pass sends
	// the row they wrote.
	Conflict bool
	// ConflictFrom / ConflictTo are the context versions across a conflict.
	ConflictFrom int
	ConflictTo   int
}

// mode resolves the compaction mode ("" -> event).
func (c *Compactor) mode() string {
	if c.Mode == ModeLegacy {
		return ModeLegacy
	}
	return ModeEvent
}

// watermarkPercent resolves the watermark: 0 -> DefaultWatermarkPercent.
func (c *Compactor) watermarkPercent() int {
	if c.WatermarkPercent > 0 {
		return c.WatermarkPercent
	}
	return DefaultWatermarkPercent
}

// watermark is W = floor(budget * pct / 100).
func (c *Compactor) watermark() int {
	return c.budget() * c.watermarkPercent() / 100
}

// budget resolves the token budget.
func (c *Compactor) budget() int {
	if c.Budget > 0 {
		return c.Budget
	}
	return DefaultBudget
}

// maxSummaryRunes is the cap on one summary: 2000 characters by design, but
// never more than the budget can hold. The kept tail takes at most half the
// budget, so the digest may take the other half: budget/2 tokens, which is
// 3/2*budget runes. With the default 8000-token budget the design cap wins; a
// very small budget (tests, tmp configs) shrinks the digest instead of letting
// compaction fail to fit.
func (c *Compactor) maxSummaryRunes() int {
	if c.MaxSummaryRunes > 0 {
		return c.MaxSummaryRunes
	}
	cap := DefaultMaxSummaryRunes
	if derived := c.budget() * 3 / 2; derived < cap {
		cap = derived
	}
	if cap < minSummaryRunes {
		cap = minSummaryRunes
	}
	return cap
}

// minSummaryRunes is the shortest summary worth writing: eight section headings
// alone take about this much.
const minSummaryRunes = 200

func (c *Compactor) toolStubRunes() int {
	if c.ToolStubRunes > 0 {
		return c.ToolStubRunes
	}
	return DefaultToolStubRunes
}

func (c *Compactor) toolKeepTurns() int {
	if c.ToolKeepTurns > 0 {
		return c.ToolKeepTurns
	}
	return DefaultToolKeepTurns
}

func (c *Compactor) fallbackTurns() int {
	if c.FallbackTurns > 0 {
		return c.FallbackTurns
	}
	return DefaultFallbackTurns
}

func (c *Compactor) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// TokenBudget reports the resolved history budget, so the transport can print
// the number it is working against instead of guessing.
func (c *Compactor) TokenBudget() int { return c.budget() }

// Latest returns the summary in force for a session, for the resume banner and
// for /compact reporting.
func (c *Compactor) Latest(ctx context.Context, sessionID string) (Summary, bool, error) {
	if c.Store == nil || sessionID == "" {
		return Summary{}, false, nil
	}
	return c.Store.LatestSummary(ctx, sessionID)
}

func (c *Compactor) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
	}
}

// Prepare decides the context for one turn.
//
// turns is every replayable turn of the session in seq order, including the
// user line of this turn; the caller passes the current input separately, so
// the newest turn here is history. force runs the pass even when the budget is
// not exceeded (/compact).
//
// The returned Result always carries something sendable: on every failure rung
// it degrades rather than returning an error. An error is reserved for a
// context cancellation, where the caller is already leaving.
func (c *Compactor) Prepare(ctx context.Context, sessionID string, turns []Turn, force bool, focus string) (Result, error) {
	focus = strings.TrimSpace(focus)
	if c.mode() == ModeLegacy {
		return c.prepareLegacy(ctx, sessionID, turns, force, focus)
	}
	return c.prepareEvent(ctx, sessionID, turns, force, focus, false)
}

// PrepareFresh is /compact --fresh: recompact from seq 1 with no Previous.
// noCache is reserved for M2 and ignored in M1.
func (c *Compactor) PrepareFresh(ctx context.Context, sessionID string, turns []Turn, focus string, noCache bool) (Result, error) {
	focus = strings.TrimSpace(focus)
	if c.mode() == ModeLegacy {
		// legacy does not support --fresh (design O7): behave as plain force.
		return c.prepareLegacy(ctx, sessionID, turns, true, focus)
	}
	return c.prepareEvent(ctx, sessionID, turns, true, focus, true)
}

// Locked returns the locked version for the resume banner (no LatestSummary
// fallback).
func (c *Compactor) Locked(ctx context.Context, sessionID string) (Summary, bool, error) {
	if c.Store == nil || sessionID == "" {
		return Summary{}, false, nil
	}
	return c.Store.LockedSummary(ctx, sessionID)
}

// prepareLegacy is the original progressive path, kept unchanged for
// SILPHIUM_COMPACT_MODE=legacy.
func (c *Compactor) prepareLegacy(ctx context.Context, sessionID string, turns []Turn, force bool, focus string) (Result, error) {

	var prev Summary
	var hasPrev bool
	if c.Store != nil && sessionID != "" {
		loaded, found, err := c.Store.LatestSummary(ctx, sessionID)
		if err != nil {
			// A summary that cannot be read is not a reason to refuse to
			// answer: treat the session as uncompacted and keep going.
			c.logf("读取会话摘要失败，按未压缩处理: %v", err)
		} else if found {
			prev, hasPrev = loaded, true
		}
	}

	// The window starts at the turn after the last summary's to_seq, not at the
	// summary row itself. Turns kept verbatim last time and too old now are
	// therefore folded in again instead of being skipped, which is how the
	// chain avoids a hole at the boundary (Prime's firstKeptEntryId rule).
	window := turns
	if hasPrev {
		window = after(turns, prev.ToSeq)
	}

	res := Result{
		Summary:    prev,
		HasSummary: hasPrev,
		History:    window,
		Before:     estimate(prev.Content, window),
	}
	if len(window) == 0 {
		res.After = res.Before
		res.Skipped = true
		res.Note = "会话还没有可压缩的内容"
		return res, nil
	}
	res.After = res.Before
	res.CutSeq = window[0].Seq

	if !force && res.Before <= c.budget() {
		res.Skipped = true
		c.logf("compact: under budget, %d tokens (budget %d), %d turns", res.Before, c.budget(), len(window))
		return res, nil
	}

	// Step 1: trim old tool output. Free, and often enough on its own.
	trimmed, trimmedCount := c.trimTools(window)
	res.Trimmed = trimmedCount
	res.History = trimmed
	res.After = estimate(prev.Content, trimmed)
	if !force && res.After <= c.budget() {
		res.Note = fmt.Sprintf("剪掉 %d 段工具输出后回到预算内", trimmedCount)
		c.logf("compact: trim only, %d stubs, tokens %d -> %d (budget %d)",
			trimmedCount, res.Before, res.After, c.budget())
		return res, nil
	}

	// Step 2: summarize the middle.
	middle, keep := c.split(trimmed)
	if len(middle) == 0 {
		// Nothing older than the protected tail: there is no segment to fold.
		// The newest turns are sent verbatim and the budget is whatever they
		// weigh.
		res.After = estimate(prev.Content, keep)
		res.Note = "没有可压缩的中间段（都在保留窗口内）"
		c.logf("compact: nothing to fold, tokens %d (budget %d)", res.After, c.budget())
		return res, nil
	}

	newSummary, err := c.fold(ctx, sessionID, prev, hasPrev, middle, focus, force)
	if err != nil {
		// Cancellation only: every other failure already degraded inside fold.
		return res, err
	}
	res.Summary, res.HasSummary = newSummary.row, true
	res.FromSeq, res.ToSeq, res.Turns = newSummary.row.FromSeq, newSummary.row.ToSeq, newSummary.row.Turns
	res.CutSeq = keep[0].Seq
	res.History = keep
	res.After = estimate(newSummary.row.Content, keep)
	res.Fallback, res.Truncated, res.Paused, res.Note = newSummary.fallback, newSummary.truncated, newSummary.paused, newSummary.note
	if newSummary.truncated {
		// The last rung: no summary row, so the old turn-count window is sent.
		res.History = tail(trimmed, c.fallbackTurns())
		res.After = estimate("", res.History)
		res.HasSummary = hasPrev
		if hasPrev {
			res.Summary = prev
		} else {
			res.Summary = Summary{}
		}
		c.logf("compact: turn-count truncation, %d turns, %d tokens (budget %d)", len(res.History), res.After, c.budget())
		return res, nil
	}
	c.logf("compact: %d turns -> summary from seq %d to %d, tokens %d -> %d (budget %d), fallback=%v",
		res.Turns, res.FromSeq, res.ToSeq, res.Before, res.After, c.budget(), res.Fallback)
	return res, nil
}

// folded is the outcome of one attempt to produce and store a summary.
type folded struct {
	row       Summary
	fallback  bool
	truncated bool
	paused    time.Duration
	note      string
}

// fold runs the failure ladder: summarize, retry once on the main model, then a
// deterministic summary, then give up and leave truncation to the caller.
//
// Cooldown is a state, not a sleep: once both models have failed, the next
// turns skip the model entirely and use turn-count truncation until the pause
// expires. Blocking a turn for 30 seconds to retry a summarizer would look like
// a hung program, which is the one thing the design forbids.
func (c *Compactor) fold(ctx context.Context, sessionID string, prev Summary, hasPrev bool, middle []Turn, focus string, force bool) (folded, error) {
	files := mergeFiles(previousFiles(prev.Content), filesFromTurns(middle))
	transcript := formatTranscript(middle)

	if paused := c.paused(); paused > 0 && !force {
		c.logf("compact: paused for %s, using turn-count truncation", paused)
		return folded{
			truncated: true,
			paused:    paused,
			note:      fmt.Sprintf("上下文压缩暂停 %s，仍在按轮数截断", roundDuration(paused)),
		}, nil
	}

	// Before the segment leaves the context, turn its facts into long-term
	// memory candidates. This is the pre-compaction hook: the text is about to
	// be replaced by a summary, so anything worth keeping must be captured now.
	c.extractPreCompress(ctx, middle)

	req := Request{
		Model:      c.Model,
		Focus:      focus,
		Transcript: transcript,
		Files:      files,
		Limit:      c.maxSummaryRunes(),
	}
	if hasPrev {
		req.Previous = prev.Content
	}

	text, model, err := c.ask(ctx, req)
	if err != nil && c.MainModel != "" && c.MainModel != c.Model {
		if ctx.Err() != nil {
			return folded{}, ctx.Err()
		}
		// Rung two: the main model gets one try. A smaller model failing is a
		// model problem, not a prompt problem, so the retry changes the model
		// and nothing else.
		c.logf("compact: summarizer failed (%v), retrying once on the main model", err)
		req.Model = c.MainModel
		text, model, err = c.ask(ctx, req)
	}
	if err != nil {
		if ctx.Err() != nil {
			return folded{}, ctx.Err()
		}
		// Rung three: deterministic summary. It loses detail but never fails,
		// and the original turns are still in the database.
		paused := c.penalize()
		c.logf("compact: both models failed (%v), writing fallback summary; paused for %s", err, paused)
		return c.store(ctx, sessionID, prev, hasPrev, middle, focus, "fallback", appendFiles(fallbackSummary(middle), files), true, paused,
			fmt.Sprintf("摘要模型失败（%v），已写入兜底摘要", err))
	}
	c.recover()

	truncatedText := false
	if utf8.RuneCountInString(text) > c.maxSummaryRunes() {
		// Over the cap: one rewrite request, then a hard cut. The cut is
		// recorded so the report can say a summary was shortened.
		shrunk, _, shrinkErr := c.ask(ctx, Request{
			Model:    model,
			Focus:    focus,
			Previous: text,
			Files:    files,
			Shrink:   c.maxSummaryRunes(),
		})
		switch {
		case shrinkErr == nil && utf8.RuneCountInString(shrunk) <= c.maxSummaryRunes():
			text = shrunk
		default:
			text = truncateRunes(text, c.maxSummaryRunes())
			truncatedText = true
		}
	}
	if len(files) > 0 {
		text = appendFiles(text, files)
	}

	out, err := c.store(ctx, sessionID, prev, hasPrev, middle, focus, model, text, false, 0, "")
	if err != nil {
		return folded{}, err
	}
	if truncatedText {
		out.note = fmt.Sprintf("摘要超过 %d 字符，已截断", c.maxSummaryRunes())
	}
	return out, nil
}

// extractPreCompress turns the facts of the segment about to be folded into
// memory candidates, and hands them to the sink. It runs before the summary
// model so a failed summary still captures the facts that are leaving context.
//
// Best-effort in every direction: a nil extractor, an empty segment, or an
// extractor that returns nothing all do nothing, and nothing here can fail the
// turn. Provenance goes to the last folded turn, so a candidate from the middle
// of a conversation still points at a real row.
func (c *Compactor) extractPreCompress(ctx context.Context, middle []Turn) {
	if c.Extractor == nil || len(middle) == 0 || ctx.Err() != nil {
		return
	}
	candidates := c.Extractor.FromTexts(ctx, []string{formatTranscript(middle)})
	if len(candidates) == 0 {
		return
	}
	last := middle[len(middle)-1]
	for i := range candidates {
		if candidates[i].SourceTurn == "" {
			candidates[i].SourceTurn = last.ID
		}
	}
	c.logf("compact: pre-compress extraction produced %d candidates", len(candidates))
	if c.OnPreCompress != nil {
		c.OnPreCompress(ctx, candidates)
	}
}

// store writes one summary row, and is the rung where a broken database turns
// compaction off for this turn.
func (c *Compactor) store(ctx context.Context, sessionID string, prev Summary, hasPrev bool, middle []Turn, focus, model, text string, fallback bool, paused time.Duration, note string) (folded, error) {
	out := folded{fallback: fallback, paused: paused, note: note}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if len(middle) == 0 {
		return out, nil
	}
	from := middle[0].Seq
	if hasPrev && prev.FromSeq > 0 && prev.FromSeq < from {
		from = prev.FromSeq
	}
	row := Summary{
		FromSeq: from,
		ToSeq:   middle[len(middle)-1].Seq,
		Content: text,
		Turns:   len(middle),
		Focus:   focus,
		Model:   model,
	}
	if hasPrev {
		row.Supersedes = prev.ID
	}

	if c.Store == nil || sessionID == "" {
		out.row = row
		return out, nil
	}
	saved, err := c.Store.AppendSummary(ctx, sessionID, row)
	if err != nil {
		// Rung four: even the summary cannot be stored. Say so; the caller
		// sends the turn-count window and the conversation continues.
		c.logf("compact: cannot store summary (%v), falling back to turn-count truncation", err)
		out.row = row
		out.truncated = true
		if note != "" {
			out.note = note + "；摘要写不进库，退回按轮数截断"
		} else {
			out.note = "摘要写不进库，退回按轮数截断"
		}
		return out, nil
	}
	out.row = Summary{
		ID:         saved.ID,
		FromSeq:    saved.FromSeq,
		ToSeq:      saved.ToSeq,
		Content:    text,
		Turns:      len(middle),
		Focus:      focus,
		Model:      model,
		Supersedes: saved.Supersedes,
	}
	return out, nil
}

// ask performs one summarization call.
func (c *Compactor) ask(ctx context.Context, req Request) (string, string, error) {
	if c.Summarizer == nil {
		return "", "", fmt.Errorf("没有配置摘要模型")
	}
	text, err := c.Summarizer.Summarize(ctx, req)
	if err != nil {
		return "", req.Model, err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", req.Model, fmt.Errorf("摘要模型返回空内容")
	}
	return text, req.Model, nil
}

// trimTools replaces old, large tool results with a one-line stub.
//
// Two conditions, both required: the result is longer than the threshold, and
// it is not in the newest keepTurns turns. A stub keeps the fact that a call
// happened (the model must not see a tool call with no answer) and points at
// how to get the text back.
func (c *Compactor) trimTools(turns []Turn) ([]Turn, int) {
	limit := len(turns) - c.toolKeepTurns()
	if limit <= 0 {
		return turns, 0
	}
	out := make([]Turn, len(turns))
	copy(out, turns)
	trimmed := 0
	for i := 0; i < limit; i++ {
		if out[i].Role != "tool" {
			continue
		}
		n := utf8.RuneCountInString(out[i].Content)
		if n <= c.toolStubRunes() {
			continue
		}
		out[i].Content = stubText(n)
		trimmed++
	}
	return out, trimmed
}

// split chooses the cut point.
//
// The tail keeps the newest turns up to half the budget. The cut lands on a
// user or assistant turn, never on a tool result: a kept tool result whose call
// was folded away would read as an answer to nothing. Because the turns kept
// verbatim are at most budget/2 and the summary is capped at 2000 runes
// (about 667 estimated tokens), one pass lands under an 8000-token budget
// without a second call.
func (c *Compactor) split(turns []Turn) (middle, keep []Turn) {
	keepBudget := c.budget() / 2
	i := len(turns)
	acc := 0
	for i > 0 {
		weight := Estimate(turns[i-1].Content)
		if acc+weight > keepBudget && i < len(turns) {
			break
		}
		acc += weight
		i--
	}
	// Move to the next boundary a message may be cut at. Tool results travel
	// with their call into the summary instead of starting the kept tail.
	for i < len(turns) && turns[i].Role == "tool" {
		i++
	}
	// A single huge turn at the boundary goes into the summary rather than
	// eating the tail: this is the practical form of Prime's split turn, where
	// one exec_task dump outweighs everything after it.
	if i > 0 && i < len(turns)-1 && Estimate(turns[i].Content) > keepBudget/2 {
		i++
		for i < len(turns) && turns[i].Role == "tool" {
			i++
		}
	}
	if i >= len(turns) {
		// The boundary walked past everything (only tool results left); keep
		// the newest turn so the caller always has something to send.
		i = len(turns) - 1
		for i > 0 && turns[i].Role == "tool" {
			i--
		}
	}
	return turns[:i], turns[i:]
}

// paused reports the remaining cooldown, or zero.
func (c *Compactor) paused() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	d := c.pausedUntil.Sub(c.now())
	if d <= 0 {
		c.pausedUntil = time.Time{}
		return 0
	}
	return d
}

// penalize enters or extends the cooldown and reports its length.
func (c *Compactor) penalize() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures++
	d := cooldownBase
	for i := 1; i < c.failures && d < cooldownMax; i++ {
		d *= 2
	}
	if d > cooldownMax {
		d = cooldownMax
	}
	c.pausedUntil = c.now().Add(d)
	return d
}

// recover clears the failure streak after a successful summary.
func (c *Compactor) recover() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures = 0
	c.pausedUntil = time.Time{}
}

// after returns the turns with seq greater than seq.
func after(turns []Turn, seq int) []Turn {
	for i, turn := range turns {
		if turn.Seq > seq {
			return turns[i:]
		}
	}
	return nil
}

// tail keeps the newest n turns.
func tail(turns []Turn, n int) []Turn {
	if n <= 0 || len(turns) <= n {
		return turns
	}
	return turns[len(turns)-n:]
}

// estimate is the token weight of a summary plus a window of turns.
func estimate(summary string, turns []Turn) int {
	total := Estimate(summary)
	for _, turn := range turns {
		total += Estimate(turn.Content)
	}
	return total
}

// fileLine is how the compressed file list rides inside the summary's state
// section. It is a plain line so /history stays readable and the next pass can
// parse it back without a column of its own.
var fileLine = regexp.MustCompile(`(?m)^文件[:：]\s*(.+)$`)

// previousFiles recovers the file list carried by an earlier summary.
func previousFiles(content string) []string {
	match := fileLine.FindStringSubmatch(content)
	if match == nil {
		return nil
	}
	var out []string
	for _, part := range strings.Split(match[1], ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// filesFromTurns collects the paths the folded tool calls touched. Values are
// pulled from the argument names tools use for a target; a call that names no
// file contributes nothing.
func filesFromTurns(turns []Turn) []string {
	var out []string
	for _, turn := range turns {
		for _, call := range turn.Calls {
			out = append(out, filesFromArguments(call.Arguments)...)
		}
	}
	return out
}

func filesFromArguments(args string) []string {
	args = strings.TrimSpace(args)
	if args == "" {
		return nil
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(args), &parsed); err != nil {
		return nil
	}
	var out []string
	for _, key := range []string{"path", "file", "files", "workdir"} {
		switch value := parsed[key].(type) {
		case string:
			if value = strings.TrimSpace(value); value != "" {
				out = append(out, value)
			}
		case []any:
			for _, item := range value {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					out = append(out, strings.TrimSpace(s))
				}
			}
		}
	}
	return out
}

// mergeFiles unions two lists, keeping first-seen order.
func mergeFiles(lists ...[]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, list := range lists {
		for _, item := range list {
			if item == "" {
				continue
			}
			if _, dup := seen[item]; dup {
				continue
			}
			seen[item] = struct{}{}
			out = append(out, item)
		}
	}
	return out
}

// appendFiles makes sure the summary states which files the folded work
// touched, even when the model left it out.
func appendFiles(summary string, files []string) string {
	if len(files) == 0 || fileLine.MatchString(summary) {
		return summary
	}
	return strings.TrimRight(summary, "\n") + "\n文件: " + strings.Join(files, ", ")
}

// truncateRunes cuts s to n runes.
func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

// roundDuration prints a cooldown the way the terminal line needs it.
func roundDuration(d time.Duration) string {
	if d < time.Second {
		return "0s"
	}
	return fmt.Sprintf("%ds", int(d.Round(time.Second)/time.Second))
}
