package compact

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// ---- emit (design 4.1) -----------------------------------------------------

// emit turns a locked version V into the digest and the verbatim history to
// send: frozen stubs first (in seq order), then turns after V.ToSeq; turns at
// or before V.ToSeq without a stub are covered by the digest and skipped.
func emit(v Summary, turns []Turn) (digest string, history []Turn) {
	digest = v.Content
	history = make([]Turn, 0, len(turns))
	stubs := stubIndex(v.StubMap)
	for _, t := range turns {
		if s, ok := stubs[t.Seq]; ok {
			history = append(history, Turn{ID: t.ID, Seq: t.Seq, Role: t.Role, Content: s})
			continue
		}
		if t.Seq <= v.ToSeq {
			continue
		}
		history = append(history, t)
	}
	return digest, history
}

// emitHistory is the history half of emit, used where the digest is not needed.
func emitHistory(v Summary, turns []Turn) []Turn {
	_, history := emit(v, turns)
	return history
}

func stubIndex(stubs []Stub) map[int]string {
	if len(stubs) == 0 {
		return nil
	}
	idx := make(map[int]string, len(stubs))
	for _, s := range stubs {
		idx[s.Seq] = s.Text
	}
	return idx
}

// boolToInt is ExpectUnlock's encoding: a previous locked row is 1, none 0.
func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---- freezeStubs (design 4.3) ---------------------------------------------

// stubText is the single pure formatter of a stub line. trimTools (legacy)
// and freezeStubs (event) both go through it so the text never diverges.
func stubText(originalRunes int) string {
	return fmt.Sprintf("[工具输出已省略 %d 字符，可用 search_turns 取回]", originalRunes)
}

// freezeStubs is the deterministic, event-time tool stub pass. It generalises
// trimTools: returns the stubbed copy and the normalized stub map (seq asc,
// unique), and the count of stubs produced.
func (c *Compactor) freezeStubs(candidate []Turn) (stubbed []Turn, stubs []Stub, count int) {
	stubbed = make([]Turn, len(candidate))
	copy(stubbed, candidate)
	stubs = []Stub{}
	limit := len(candidate) - c.toolKeepTurns()
	if limit <= 0 {
		return stubbed, stubs, 0
	}
	for i := 0; i < limit; i++ {
		if stubbed[i].Role != "tool" {
			continue
		}
		n := utf8.RuneCountInString(stubbed[i].Content)
		if n <= c.toolStubRunes() {
			continue
		}
		text := stubText(n)
		stubbed[i].Content = text
		stubs = append(stubs, Stub{Seq: stubbed[i].Seq, Text: text})
		count++
	}
	return stubbed, stubs, count
}

// mergeStubMaps unions two stub maps by seq; on a duplicate seq the old value
// wins (already frozen bytes must not change). The result is sorted by seq.
func mergeStubMaps(old, fresh []Stub) []Stub {
	merged := make(map[int]string, len(old)+len(fresh))
	for _, s := range fresh {
		merged[s.Seq] = s.Text
	}
	for _, s := range old {
		merged[s.Seq] = s.Text
	}
	out := make([]Stub, 0, len(merged))
	for seq := range merged {
		out = append(out, Stub{Seq: seq, Text: merged[seq]})
	}
	sortStubs(out)
	return out
}

// sortStubs orders a stub slice by seq ascending (insertion sort: small).
func sortStubs(stubs []Stub) {
	for i := 1; i < len(stubs); i++ {
		for j := i; j > 0 && stubs[j-1].Seq > stubs[j].Seq; j-- {
			stubs[j-1], stubs[j] = stubs[j], stubs[j-1]
		}
	}
}

// ---- splitAtWatermark (design 4.4) ----------------------------------------

// splitAtWatermark chooses the cut by the safe watermark. keepBudget is the
// token share the kept tail may take (W - summary estimate). Implements the
// hard constraints in 4.4: the newest turn is always kept; a newest tool turn
// drags its paired assistant call rows into the tail; a kept tail never starts
// with a tool row; an empty middle is returned when the tail is the whole
// candidate.
func splitAtWatermark(candidate []Turn, keepBudget int) (middle, keep []Turn) {
	n := len(candidate)
	if n == 0 {
		return nil, nil
	}
	if keepBudget < 0 {
		keepBudget = 0
	}
	i := n
	acc := 0
	// 1) accumulate from the newest turn back; the newest is unconditional.
	for i > 0 {
		w := Estimate(candidate[i-1].Content)
		if i == n {
			acc += w
			i--
			continue
		}
		if acc+w > keepBudget {
			break
		}
		acc += w
		i--
	}
	// 2) newest is a tool result: its paired call rows are a hard constraint
	// too and are not charged against keepBudget.
	if candidate[n-1].Role == "tool" {
		for i > 0 && (candidate[i-1].Role == "assistant" || candidate[i-1].Role == "tool") {
			i--
		}
	}
	// 3) the kept tail may not start with a tool row.
	for 0 < i && i < n && candidate[i].Role == "tool" {
		i++
	}
	// If the boundary rule pushed the tail past everything, fall back to rule
	// 1's hard group: the newest turn plus its paired call rows.
	if i >= n {
		i = n - 1
		if candidate[n-1].Role == "tool" {
			for i > 0 && (candidate[i-1].Role == "assistant" || candidate[i-1].Role == "tool") {
				i--
			}
		}
	}
	if i == 0 {
		return nil, candidate
	}
	return candidate[:i], candidate[i:]
}

// watermarkKeepBudget computes the kept-tail token budget for an event:
// W minus the summary estimate (previous content, or the maxSummaryRunes
// upper bound when there is no previous content).
func (c *Compactor) watermarkKeepBudget(prev Summary) int {
	summaryEst := Estimate(prev.Content)
	if summaryEst == 0 {
		summaryEst = Estimate(strings.Repeat("字", c.maxSummaryRunes()))
	}
	kb := c.watermark() - summaryEst
	if kb < 0 {
		kb = 0
	}
	return kb
}

// eventEstimate is before/after for an event: estimate(prev.Content) + the
// history rows emit produces from the given turns.
func eventEstimate(prev Summary, turns []Turn) int {
	_, history := emit(prev, turns)
	return estimate(prev.Content, history)
}

// cutSeqOf is the first verbatim tail row of a locked version: the first turn
// after its to_seq (frozen stubs at or before to_seq are not the cut point).
// Zero when there is no tail.
func cutSeqOf(row Summary, turns []Turn) int {
	for _, t := range turns {
		if t.Seq > row.ToSeq {
			return t.Seq
		}
	}
	return 0
}

// keepEstimate is the token sum of the kept tail rows.
func keepEstimate(keep []Turn) int {
	total := 0
	for _, t := range keep {
		total += Estimate(t.Content)
	}
	return total
}

// ---- prepareEvent (design 3.3) --------------------------------------------

// prepareEvent is the event-driven path: read the locked version, send as-is
// within budget, or run one event (freeze stubs, split at the watermark, fold
// the middle, lock a new version).
func (c *Compactor) prepareEvent(ctx context.Context, sessionID string, turns []Turn, force bool, focus string, fresh bool) (Result, error) {
	watermark := c.watermarkPercent()
	base := Result{Watermark: watermark}

	if c.Store == nil || sessionID == "" {
		// No persistence: the event cannot lock anything, but the pass still
		// decides what to send (used by in-memory callers and echo tests).
		return c.prepareEventMemory(ctx, turns, force, focus, fresh, watermark)
	}

	// 1. Read the locked version (B2: newest to_seq wins, legacy tail marked).
	prev, hasPrev, err := c.Store.LockedSummary(ctx, sessionID)
	if err != nil {
		// F1: unreadable state means no write at all; send turns verbatim.
		c.logf("compact: cannot read locked version (%v), sending turns uncompacted", err)
		res := base
		res.History = turns
		res.Skipped = true
		res.Note = "读取锁定版本失败，按未压缩处理"
		return res, nil
	}
	sv, err := c.Store.SessionVersion(ctx, sessionID)
	compactVersion := 0
	if err == nil {
		compactVersion = sv.CompactVersion
	}

	// B2: within budget a legacy tail is sent as-is; only an event (or
	// /compact) adopts it first.
	prevVersion := prev.Version
	if hasPrev && prev.LegacyTailPending {
		prevVersion = prev.LockedBaseVersion
	}
	res := base
	res.Summary = prev
	res.HasSummary = hasPrev
	res.Version = compactVersion
	res.LockedRowVersion = prevVersion
	res.Locked = hasPrev
	res.Kind = prev.Kind
	res.Watermark = watermark

	// 2. Candidate = turns after prev.ToSeq (all turns without a previous, or
	// for --fresh: recompact from seq 1 ignoring the old boundary).
	candidate := turns
	if hasPrev && !fresh {
		candidate = after(turns, prev.ToSeq)
	}

	// 3. Estimate what would be sent now.
	res.Before = eventEstimate(prev, turns)
	res.After = res.Before
	res.History = emitHistory(prev, turns)
	res.CutSeq = cutSeqOf(prev, turns)

	// 4. Nothing to compact.
	if len(candidate) == 0 {
		res.Skipped = true
		res.Note = "会话还没有可压缩的内容"
		return res, nil
	}

	// 5. Within budget and not forced: do nothing (no trim, no split, no fold).
	if !force && res.Before <= c.budget() {
		res.Skipped = true
		c.logf("compact: under budget, %d tokens (budget %d), %d turns", res.Before, c.budget(), len(candidate))
		return res, nil
	}

	// 6. An event. First adopt a pending legacy tail (B2).
	if hasPrev && prev.LegacyTailPending {
		result, adopted, aerr := c.Store.AdoptLegacyTail(ctx, sessionID, prev.LockedBaseVersion, compactVersion)
		switch {
		case aerr != nil && (errors.Is(aerr, ErrLockConflict) || errors.Is(aerr, ErrRecycleConflict)):
			return c.conflictPath(ctx, sessionID, turns, prev, compactVersion, focus, force, fresh, res, 0, watermark)
		case aerr != nil:
			// F1b: adoption failed (non-conflict). Send what we have, no event.
			c.logf("compact: adopt legacy tail failed (%v), sending current version only", aerr)
			res.Skipped = true
			res.Note = "legacy 尾行补锁失败，本轮未压缩"
			return res, nil
		case adopted:
			prev = result.Row
			prevVersion = result.Row.Version
			compactVersion = result.CompactVersion
			hasPrev = true
		default:
			// Another writer adopted it first: re-read the locked version.
			again, found, rerr := c.Store.LockedSummary(ctx, sessionID)
			if rerr != nil {
				res.Skipped = true
				res.Note = "读取锁定版本失败，按未压缩处理"
				return res, nil
			}
			if found {
				prev = again
				prevVersion = again.Version
				hasPrev = true
			}
			if sv2, verr := c.Store.SessionVersion(ctx, sessionID); verr == nil {
				compactVersion = sv2.CompactVersion
			}
		}
		candidate = turns
		if hasPrev && !fresh {
			candidate = after(turns, prev.ToSeq)
		}
		res.Summary = prev
		res.HasSummary = hasPrev
		res.Locked = hasPrev
		res.Kind = prev.Kind
		res.Version = compactVersion
		res.LockedRowVersion = prevVersion
		res.Before = eventEstimate(prev, turns)
		res.After = res.Before
		res.History = emitHistory(prev, turns)
		res.CutSeq = cutSeqOf(prev, turns)
		if len(candidate) == 0 {
			res.Skipped = true
			res.Note = "会话还没有可压缩的内容"
			return res, nil
		}
	}

	return c.eventOnce(ctx, sessionID, prev, hasPrev, compactVersion, turns, candidate, focus, force, fresh, 0, res)
}

// prepareEventMemory is the event path without a store: no lock is written,
// so it only estimates, freezes stubs, splits and folds in memory (mirrors
// legacy behaviour when Store is nil).
func (c *Compactor) prepareEventMemory(ctx context.Context, turns []Turn, force bool, focus string, fresh bool, watermark int) (Result, error) {
	res := Result{Watermark: watermark, History: turns}
	res.Before = estimate("", turns)
	res.After = res.Before
	res.LockedRowVersion = 0
	res.Locked = false
	res.Version = 0
	res.Kind = ""
	res.CutSeq = cutSeqOf(Summary{}, turns)
	if len(turns) == 0 {
		res.Skipped = true
		res.Note = "会话还没有可压缩的内容"
		return res, nil
	}
	if !force && res.Before <= c.budget() {
		res.Skipped = true
		res.CutSeq = turns[0].Seq
		return res, nil
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	stubbed, frozen, frozenCount := c.freezeStubs(turns)
	stubRow := Summary{Kind: "stub", StubMap: frozen, Content: "", WatermarkPct: watermark}
	if !fresh && eventEstimate(stubRow, turns) <= c.watermark() {
		_, history := emit(stubRow, turns)
		res.Summary = stubRow
		res.Kind = "stub"
		res.Stubbed = frozenCount
		res.History = history
		res.After = eventEstimate(stubRow, turns)
		res.CutSeq = cutSeqOf(stubRow, turns)
		return res, nil
	}
	middle, _ := splitAtWatermark(stubbed, c.watermarkKeepBudget(Summary{}))
	if len(middle) == 0 {
		_, history := emit(stubRow, turns)
		res.Summary = stubRow
		res.Kind = "stub"
		res.Stubbed = frozenCount
		res.History = history
		res.After = eventEstimate(stubRow, turns)
		res.CutSeq = cutSeqOf(stubRow, turns)
		return res, nil
	}
	origMiddle := turns[:len(middle)]
	folded, err := c.eventFold(ctx, Summary{}, false, origMiddle, focus, force, fresh)
	if err != nil {
		return res, err
	}
	files := filesFromTurns(origMiddle)
	row := Summary{
		Content:       appendFiles(folded.text, files),
		Model:         folded.model,
		Kind:          "summary",
		StubMap:       frozen,
		PromptVersion: PromptVersion,
		WatermarkPct:  watermark,
		Focus:         focus,
		Turns:         len(middle),
		ToSeq:         middle[len(middle)-1].Seq,
		FromSeq:       origMiddle[0].Seq,
		InputHash:     inputHash(origMiddle, files),
	}
	if fresh {
		row.FromSeq = 1
	}
	_, history := emit(row, turns)
	res.Summary = row
	res.HasSummary = true
	res.Kind = "summary"
	res.Stubbed = frozenCount
	res.History = history
	res.FromSeq, res.ToSeq, res.Turns = row.FromSeq, row.ToSeq, row.Turns
	res.CutSeq = cutSeqOf(row, turns)
	res.After = estimate(row.Content, history)
	res.Fallback = folded.fallback
	res.Note = folded.note
	if !res.Truncated && res.After > c.watermark() {
		res.Note = joinNote(res.Note, "已压缩但仍高于安全水位")
	}
	return res, nil
}

// firstSeq is the seq of the first turn, or 0 when there is none.
func firstSeq(turns []Turn) int {
	if len(turns) == 0 {
		return 0
	}
	return turns[0].Seq
}

// IsLegacy reports whether this compactor runs the legacy progressive path.
func (c *Compactor) IsLegacy() bool { return c.mode() == ModeLegacy }

// WatermarkPercentResolved returns the resolved watermark percent (0 -> 60).
func (c *Compactor) WatermarkPercentResolved() int { return c.watermarkPercent() }

// eventOnce runs one event: freeze stubs, split at the watermark, either lock
// a stub-only version or fold the middle, then lock the new version. On a CAS
// conflict it takes the conflict path (design 4.5).
func (c *Compactor) eventOnce(ctx context.Context, sessionID string, prev Summary, hasPrev bool, sv int, turns, candidate []Turn, focus string, force, fresh bool, retries int, base Result) (Result, error) {
	if err := ctx.Err(); err != nil {
		return base, err
	}
	stubbed, frozen, frozenCount := c.freezeStubs(candidate)
	var merged []Stub
	var stubsForRow []Stub
	if fresh {
		merged = frozen
	} else {
		merged = mergeStubMaps(prev.StubMap, frozen)
	}
	stubsForRow = merged

	stubRow := Summary{
		FromSeq:       prev.FromSeq,
		ToSeq:         prev.ToSeq,
		Content:       prev.Content,
		Turns:         len(candidate),
		Focus:         focus,
		Model:         prev.Model,
		Kind:          "stub",
		StubMap:       stubsForRow,
		PromptVersion: PromptVersion,
		WatermarkPct:  c.watermarkPercent(),
	}
	if hasPrev {
		stubRow.Supersedes = prev.ID
	}

	// Stub-first branch: if the previous digest plus the stubbed candidate is
	// already within the safe watermark, lock a stub-only version with no
	// model call. to_seq stays at the previous value (design 4.1). --fresh
	// always re-summarizes from seq 1 where the middle is non-empty.
	if !fresh && eventEstimate(stubRow, turns) <= c.watermark() {
		return c.lockResult(ctx, sessionID, prev, hasPrev, sv, stubRow, ReasonStub, turns, frozenCount, force, fresh, retries, base)
	}

	// Fold the middle: cut at the watermark.
	keepBudget := c.watermarkKeepBudget(prev)
	middle, _ := splitAtWatermark(stubbed, keepBudget)
	if len(middle) == 0 {
		// Everything fits in the kept tail: no segment to fold. Lock a stub
		// version so "over run -> a locked version" holds (design O4).
		return c.lockResult(ctx, sessionID, prev, hasPrev, sv, stubRow, ReasonStub, turns, frozenCount, force, fresh, retries, base)
	}
	// The cut is a prefix of candidate; the original rows of the middle keep
	// their unstubbed content for the input hash and the transcript.
	origMiddle := candidate[:len(middle)]

	folded, err := c.eventFold(ctx, prev, hasPrev, origMiddle, focus, force, fresh)
	if err != nil {
		return base, err
	}

	newRow := Summary{
		Content:       folded.text,
		Model:         folded.model,
		Kind:          "summary",
		StubMap:       stubsForRow,
		PromptVersion: PromptVersion,
		WatermarkPct:  c.watermarkPercent(),
		Focus:         focus,
		Turns:         len(middle),
		ToSeq:         middle[len(middle)-1].Seq,
	}
	if hasPrev {
		newRow.Supersedes = prev.ID
	}
	switch {
	case fresh:
		newRow.FromSeq = 1
	case hasPrev:
		newRow.FromSeq = prev.FromSeq
	default:
		newRow.FromSeq = origMiddle[0].Seq
	}
	// The summary model sees the original transcript; files come from the
	// middle segment and the previous summary.
	files := mergeFiles(previousFiles(prev.Content), filesFromTurns(origMiddle))
	newRow.InputHash = inputHash(origMiddle, files)
	newRow.Content = appendFiles(folded.text, files)
	reason := ReasonCompress
	if fresh {
		reason = ReasonManual
	}

	res, lerr := c.lockResult(ctx, sessionID, prev, hasPrev, sv, newRow, reason, turns, frozenCount, force, fresh, retries, base)
	if lerr != nil {
		return res, lerr
	}
	// lockResult may have returned something that is NOT this event's new row:
	// a CAS conflict re-reads the other terminal's locked row (Conflict=true)
	// or falls back to turn-count truncation (Truncated=true), or the event
	// found nothing to do (Skipped). The local newRow/folded values must not
	// overwrite those results' Note/After/Fallback/Paused.
	if res.Conflict || res.Truncated || res.Skipped {
		return res, nil
	}
	// The after estimate for a summary row: the new digest plus the emitted
	// history after the lock (frozen stubs plus turns after to_seq).
	res.After = estimate(newRow.Content, emitHistory(res.Summary, turns))
	if folded.fallback {
		res.Fallback = true
	}
	if folded.paused > 0 {
		res.Paused = folded.paused
	}
	if folded.note != "" {
		res.Note = folded.note
	}
	if res.After > c.watermark() {
		res.Note = joinNote(res.Note, "已压缩但仍高于安全水位")
	}
	return res, nil
}

// joinNote appends a reason to a note with the Chinese separator.
func joinNote(note, extra string) string {
	if note == "" {
		return extra
	}
	return note + "；" + extra
}

// lockResult calls LockVersion and handles CAS conflicts. On success it fills
// the result from the locked row and the new compact_version.
func (c *Compactor) lockResult(ctx context.Context, sessionID string, prev Summary, hasPrev bool, sv int, newRow Summary, reason string, turns []Turn, stubbedCount int, force, fresh bool, retries int, base Result) (Result, error) {
	req := LockRequest{
		ExpectedVersion:      prev.Version,
		ExpectUnlock:         boolToInt(hasPrev),
		ExpectSessionVersion: sv,
		New:                  newRow,
		Reason:               reason,
	}
	result, err := c.Store.LockVersion(ctx, sessionID, req)
	if err == nil {
		res := base
		res.Summary = result.Row
		res.HasSummary = true
		res.Locked = true
		res.Kind = result.Row.Kind
		res.Version = result.CompactVersion
		res.LockedRowVersion = result.Row.Version
		res.Stubbed = stubbedCount
		res.Fallback = false
		res.Truncated = false
		res.Skipped = false
		res.Conflict = false
		res.ConflictFrom = 0
		res.ConflictTo = 0
		res.Note = ""
		res.FromSeq = result.Row.FromSeq
		res.ToSeq = result.Row.ToSeq
		res.Turns = result.Row.Turns
		_, history := emit(result.Row, turns)
		res.History = history
		res.CutSeq = cutSeqOf(result.Row, turns)
		res.Before = base.Before
		res.After = estimate(result.Row.Content, history)
		return res, nil
	}
	if errors.Is(err, ErrLockConflict) || errors.Is(err, ErrRecycleConflict) {
		c.logf("compact: lock conflict (%v), re-reading", err)
		return c.conflictPath(ctx, sessionID, turns, prev, sv, newRow.Focus, force, fresh, base, retries, c.watermarkPercent())
	}
	// F5: write failed for another reason: fall back to turn-count truncation
	// over the emitted history; no version bump.
	c.logf("compact: cannot lock version (%v), falling back to turn-count truncation", err)
	res := base
	res.Truncated = true
	res.History = tail(emitHistory(prev, turns), c.fallbackTurns())
	res.After = estimate("", res.History)
	res.HasSummary = hasPrev
	res.Summary = prev
	res.Note = "摘要写不进库，退回按轮数截断"
	return res, nil
}

// conflictPath handles CAS conflicts (design 4.5): re-read the locked row and
// the context version; if it already fits the budget, send it as-is (no model
// call); otherwise retry the event once with the new prev; if that conflicts
// again, send the current locked row and stop.
func (c *Compactor) conflictPath(ctx context.Context, sessionID string, turns []Turn, prev Summary, fromVersion int, focus string, force, fresh bool, base Result, retries int, watermark int) (Result, error) {
	cur, hasCur, err := c.Store.LockedSummary(ctx, sessionID)
	if err != nil {
		res := base
		res.Truncated = true
		res.History = tail(emitHistory(prev, turns), c.fallbackTurns())
		res.After = estimate("", res.History)
		res.Note = "读取锁定版本失败，退回按轮数截断"
		return res, nil
	}
	sv2 := fromVersion
	if v, verr := c.Store.SessionVersion(ctx, sessionID); verr == nil {
		sv2 = v.CompactVersion
	}
	res := base
	res.Version = sv2
	res.Locked = hasCur
	res.LockedRowVersion = cur.Version
	if hasCur {
		res.Summary = cur
		res.HasSummary = true
		res.Kind = cur.Kind
		res.History = emitHistory(cur, turns)
		res.After = eventEstimate(cur, turns)
		res.Before = res.After
	}
	res.Conflict = true
	res.ConflictFrom = fromVersion
	res.ConflictTo = sv2
	res.Skipped = false
	res.Note = "另一终端已完成压缩"

	if hasCur && eventEstimate(cur, turns) <= c.budget() {
		// The other writer's version fits: send it without a model call.
		res.CutSeq = cutSeqOf(cur, turns)
		return res, nil
	}
	if retries >= 1 {
		// Retried once already: send the current locked row and stop.
		if !hasCur {
			res.Truncated = true
			res.History = tail(emitHistory(prev, turns), c.fallbackTurns())
			res.After = estimate("", res.History)
			res.HasSummary = false
		}
		res.CutSeq = cutSeqOf(cur, turns)
		return res, nil
	}
	// Retry the whole event once with the re-read prev.
	candidate := turns
	hasPrev := hasCur
	if hasCur {
		candidate = after(turns, cur.ToSeq)
	}
	if len(candidate) == 0 {
		res.Skipped = true
		res.Note = "会话还没有可压缩的内容"
		return res, nil
	}
	retryBase := res
	retryBase.Conflict = false
	retryBase.ConflictFrom = 0
	retryBase.ConflictTo = 0
	retryBase.Note = ""
	retryBase.FromSeq, retryBase.ToSeq, retryBase.Turns = 0, 0, 0
	retryBase.Fallback = false
	retryBase.Truncated = false
	out, err := c.eventOnce(ctx, sessionID, cur, hasPrev, sv2, turns, candidate, focus, force, fresh, retries+1, retryBase)
	if err != nil {
		return out, err
	}
	if out.Conflict {
		// The retry conflicted too: keep the conflict markers from the first
		// conflict (ConflictFrom is the original pre-conflict version).
		out.Conflict = true
		out.ConflictFrom = fromVersion
		out.ConflictTo = sv2
	}
	return out, nil
}

// eventFold is the event path's model ladder: summarize with the small model,
// retry once on the main model, then the deterministic fallback summary.
// Cooldown serves the same role as in legacy mode but locks a fallback
// summary instead of truncating (F3).
type eventFolded struct {
	text     string
	model    string
	fallback bool
	paused   time.Duration
	note     string
}

func (c *Compactor) eventFold(ctx context.Context, prev Summary, hasPrev bool, middle []Turn, focus string, force, fresh bool) (eventFolded, error) {
	// The summary model sees the original transcript (the stubbed copy is
	// used only for estimates and the kept tail).
	files := mergeFiles(previousFiles(prev.Content), filesFromTurns(middle))
	transcript := formatTranscript(middle)

	if paused := c.paused(); paused > 0 && !force {
		c.logf("compact: paused for %s, locking fallback summary", paused)
		return eventFolded{
			text:     fallbackSummary(middle),
			model:    "fallback",
			fallback: true,
			paused:   paused,
			note:     fmt.Sprintf("上下文压缩暂停 %s，已写入兜底摘要", roundDuration(paused)),
		}, nil
	}

	c.extractPreCompress(ctx, middle)

	req := Request{
		Model:      c.Model,
		Focus:      focus,
		Transcript: transcript,
		Files:      files,
		Limit:      c.maxSummaryRunes(),
	}
	if hasPrev && !fresh {
		req.Previous = prev.Content
	}

	text, model, err := c.ask(ctx, req)
	if err != nil && c.MainModel != "" && c.MainModel != c.Model {
		if ctx.Err() != nil {
			return eventFolded{}, ctx.Err()
		}
		c.logf("compact: summarizer failed (%v), retrying once on the main model", err)
		req.Model = c.MainModel
		text, model, err = c.ask(ctx, req)
	}
	if err != nil {
		if ctx.Err() != nil {
			return eventFolded{}, ctx.Err()
		}
		paused := c.penalize()
		c.logf("compact: both models failed (%v), locking fallback summary; paused for %s", err, paused)
		return eventFolded{
			text:     fallbackSummary(middle),
			model:    "fallback",
			fallback: true,
			paused:   paused,
			note:     fmt.Sprintf("摘要模型失败（%v），已写入兜底摘要", err),
		}, nil
	}
	c.recover()

	note := ""
	if utf8.RuneCountInString(text) > c.maxSummaryRunes() {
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
			note = fmt.Sprintf("摘要超过 %d 字符，已截断", c.maxSummaryRunes())
		}
	}
	return eventFolded{text: text, model: model, note: note}, nil
}
