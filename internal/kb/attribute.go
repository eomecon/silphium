package kb

import (
	"context"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/memory"
	"github.com/eomecon/silphium/internal/store"
)

// EventSink is the append-only attribution surface (*store.Store in production).
type EventSink interface {
	InsertKBEvent(ctx context.Context, ev store.KBEvent) (string, error)
}

// MemoryAttributor is the subset of memory.Memory used by attribution. Keeping
// it narrow lets gateway and SDLC callers share the same accounting without
// exposing the whole memory service.
type MemoryAttributor interface {
	BumpCite(ctx context.Context, id string) (bool, error)
	RecordOutcome(ctx context.Context, id string, ok bool) error
}

// eventLister and memoryReader are optional capabilities attribution uses for
// the citation fallback and task_run binding. *store.Store and *memory.Memory
// implement them in production; narrow fakes can omit them and keep the
// explicit-citation path working.
type eventLister interface {
	ListKBEvents(ctx context.Context, f store.KBEventFilter) ([]store.KBEvent, error)
}

type memoryReader interface {
	Get(ctx context.Context, id string) (core.Item, error)
}

const maxCitationsPerAnswer = 50

// Citation fallback thresholds. A reply without [kb:<id>] is aligned against
// the memories that were injected or recalled this turn using character-bigram
// overlap (memory.BigramOverlap). The high bar matches memory.Restated's 0.6:
// only a reply that clearly carries the memory counts as an inferred citation.
// Weaker overlap still leaves an align event for audit but moves no counter, so
// a coincidental shared phrase cannot inflate cite/outcome statistics.
const (
	alignMinReplyRunes  = 12
	alignMinMemoryRunes = 8
	alignMinShared      = 4
	alignHighOverlap    = 0.6
	alignHighMinShared  = 5
	alignLowOverlap     = 0.35
	alignTopK           = 3
	alignMaxCandidates  = 20
	alignMaxEvents      = 50
)

// AlignmentCandidate is one injected or recalled memory row considered by the
// citation fallback.
type AlignmentCandidate struct {
	ID      string
	Content string
}

// AlignmentMatch is one scored candidate. Confidence is "high" when the reply
// reflects enough of the memory to count as an inferred citation, and "low"
// when it is only related enough to leave an audit note.
type AlignmentMatch struct {
	ID         string
	Score      float64
	Shared     int
	Confidence string
}

// InferCitations scores text against the candidates and returns matches sorted
// by score descending, breaking ties by candidate order. Short texts, short
// memories, and weak overlaps are rejected up front.
func InferCitations(text string, candidates []AlignmentCandidate) []AlignmentMatch {
	if utf8.RuneCountInString(strings.TrimSpace(text)) < alignMinReplyRunes {
		return nil
	}
	type indexed struct {
		match AlignmentMatch
		order int
	}
	matches := make([]indexed, 0, len(candidates))
	for i, cand := range candidates {
		id := strings.TrimSpace(cand.ID)
		content := strings.TrimSpace(cand.Content)
		if id == "" || utf8.RuneCountInString(content) < alignMinMemoryRunes {
			continue
		}
		shared, score := memory.BigramOverlap(text, content)
		if shared < alignMinShared {
			continue
		}
		confidence := ""
		switch {
		case score >= alignHighOverlap && shared >= alignHighMinShared:
			confidence = "high"
		case score >= alignLowOverlap:
			confidence = "low"
		default:
			continue
		}
		matches = append(matches, indexed{
			match: AlignmentMatch{ID: id, Score: score, Shared: shared, Confidence: confidence},
			order: i,
		})
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].match.Score != matches[j].match.Score {
			return matches[i].match.Score > matches[j].match.Score
		}
		return matches[i].order < matches[j].order
	})
	out := make([]AlignmentMatch, 0, len(matches))
	for _, m := range matches {
		out = append(out, m.match)
	}
	return out
}

// citationPattern matches the L2 citation token the prompt asks models to emit:
// [kb:<id>]. The id is whatever follows the prefix up to the closing bracket
// (normally memory:<record-id>).
var citationPattern = regexp.MustCompile(`\[kb:([^\]\s]+)\]`)

// CitationIDs extracts unique cited memory ids in first-seen order.
func CitationIDs(text string) []string {
	matches := citationPattern.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		id := strings.TrimSpace(m[1])
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
		if len(out) >= maxCitationsPerAnswer {
			break
		}
	}
	return out
}

func eventFor(actor driver.Actor, kind, tool string) store.KBEvent {
	return store.KBEvent{
		Kind: kind, Tool: tool, Origin: originOf(actor),
		SessionID: actor.SessionID, TurnID: actor.TurnID, BotKey: actor.BotKey,
		WorkItemID: actor.WorkItemID, StageRunID: actor.StageRunID, DispatchID: actor.DispatchID,
	}
}

func uniqueIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// LogInjection appends the L1 injection event for one recall batch. The memory
// counters are moved by Recall; this records the attribution (who saw which
// ids for what query) that counters alone cannot answer.
func LogInjection(ctx context.Context, sink EventSink, actor driver.Actor, query string, ids []string) error {
	ids = uniqueIDs(ids)
	if sink == nil || len(ids) == 0 {
		return nil
	}
	ev := eventFor(actor, "inject", "recall")
	ev.Query = truncateRunes(strings.TrimSpace(query), auditStringMaxRunes)
	ev.TargetIDs = ids
	ev.HitIDs = ids
	ev.Outcome = "ok"
	ev.Payload = map[string]any{"count": len(ids)}
	_, err := sink.InsertKBEvent(ctx, ev)
	return err
}

// AttributeReply extracts [kb:<id>] citations from a finished assistant reply.
// Each existing cited row gets its L2 cite counter (and use_count), a cite
// event, and — when the turn completed — an L4 ok outcome backfilled from the
// reply's success. When the reply carries no explicit token, it falls back to
// aligning the text against the memories injected or recalled this turn; see
// inferReplyCitations. Returns the ids actually attributed.
func AttributeReply(ctx context.Context, sink EventSink, mem MemoryAttributor, actor driver.Actor, text string, success bool) []string {
	ids := CitationIDs(text)
	if len(ids) == 0 {
		return inferReplyCitations(ctx, sink, mem, actor, text, success)
	}
	if mem == nil {
		return nil
	}
	outcome := "ok"
	if !success {
		outcome = "error"
	}
	cited := make([]string, 0, len(ids))
	for _, id := range ids {
		exists, err := mem.BumpCite(ctx, id)
		if err != nil || !exists {
			continue
		}
		cited = append(cited, id)
		if sink != nil {
			ev := eventFor(actor, "cite", "chat_reply")
			ev.TargetIDs = []string{id}
			ev.Outcome = outcome
			ev.Payload = map[string]any{
				"chars": len(text),
				"who":   "auto",
				"why":   "reply carried an explicit [kb:<id>] citation",
			}
			_, _ = sink.InsertKBEvent(ctx, ev)
		}
		if success {
			if err := mem.RecordOutcome(ctx, id, true); err == nil && sink != nil {
				ev := eventFor(actor, "outcome", "auto_outcome")
				ev.TargetIDs = []string{id}
				ev.Outcome = "ok"
				ev.Payload = map[string]any{
					"source": "citation", "outcome": "ok",
					"who": "auto", "why": "completed reply cited the memory explicitly",
				}
				_, _ = sink.InsertKBEvent(ctx, ev)
			}
		}
	}
	return cited
}

// inferReplyCitations is the citation fallback for replies that omitted the
// [kb:<id>] token. It aligns the reply against the ids injected or recalled in
// this turn (inject and search events of the same turn). High-confidence
// matches become inferred citations that move cite/outcome counters; low
// confidence matches only leave a skipped align event. Every event carries
// who=auto and why so the inference is distinguishable from an explicit cite.
func inferReplyCitations(ctx context.Context, sink EventSink, mem MemoryAttributor, actor driver.Actor, text string, success bool) []string {
	if sink == nil || mem == nil || actor.TurnID == "" || strings.TrimSpace(text) == "" {
		return nil
	}
	candidates := turnAlignmentCandidates(ctx, sink, mem, actor)
	if len(candidates) == 0 {
		return nil
	}
	matches := InferCitations(text, candidates)
	if len(matches) == 0 {
		return nil
	}
	outcome := "ok"
	if !success {
		outcome = "error"
	}
	cited := make([]string, 0, alignTopK)
	high, low := 0, 0
	for _, m := range matches {
		if m.Confidence != "high" {
			if low >= alignTopK {
				continue
			}
			low++
			ev := eventFor(actor, "align", "auto_align")
			ev.TargetIDs = []string{m.ID}
			ev.Outcome = "skipped"
			ev.Payload = map[string]any{
				"source":     "inferred_citation",
				"confidence": m.Confidence,
				"counted":    false,
				"score":      roundScore(m.Score),
				"shared":     m.Shared,
				"chars":      len(text),
				"who":        "auto",
				"why":        "reply overlaps the injected memory below the citation threshold",
			}
			_, _ = sink.InsertKBEvent(ctx, ev)
			continue
		}
		if high >= alignTopK {
			continue
		}
		exists, err := mem.BumpCite(ctx, m.ID)
		if err != nil || !exists {
			continue
		}
		high++
		cited = append(cited, m.ID)
		ev := eventFor(actor, "cite", "auto_align")
		ev.TargetIDs = []string{m.ID}
		ev.Outcome = outcome
		ev.Payload = map[string]any{
			"source":     "inferred_citation",
			"confidence": m.Confidence,
			"counted":    true,
			"score":      roundScore(m.Score),
			"shared":     m.Shared,
			"chars":      len(text),
			"who":        "auto",
			"why":        "reply aligns with an injected or recalled memory without an explicit token",
		}
		_, _ = sink.InsertKBEvent(ctx, ev)
		if success {
			if err := mem.RecordOutcome(ctx, m.ID, true); err == nil {
				oev := eventFor(actor, "outcome", "auto_outcome")
				oev.TargetIDs = []string{m.ID}
				oev.Outcome = "ok"
				oev.Payload = map[string]any{
					"source":     "inferred_citation",
					"confidence": m.Confidence,
					"score":      roundScore(m.Score),
					"outcome":    "ok",
					"who":        "auto",
					"why":        "inferred citation on a completed reply",
				}
				_, _ = sink.InsertKBEvent(ctx, oev)
			}
		}
	}
	return cited
}

// turnAlignmentCandidates collects the memory rows injected or recalled for
// this turn and loads their contents for scoring. It needs both an event
// listing sink and a readable memory store; a fake missing either simply gets
// no fallback.
func turnAlignmentCandidates(ctx context.Context, sink EventSink, mem MemoryAttributor, actor driver.Actor) []AlignmentCandidate {
	lister, ok := sink.(eventLister)
	if !ok {
		return nil
	}
	reader, ok := mem.(memoryReader)
	if !ok {
		return nil
	}
	ids := turnRecalledIDs(ctx, lister, actor.TurnID)
	out := make([]AlignmentCandidate, 0, len(ids))
	for _, id := range ids {
		if len(out) >= alignMaxCandidates {
			break
		}
		item, err := reader.Get(ctx, id)
		if err != nil || strings.TrimSpace(item.Content) == "" {
			continue
		}
		out = append(out, AlignmentCandidate{ID: id, Content: item.Content})
	}
	return out
}

// turnRecalledIDs returns the ids injected into the prompt or recalled by a
// read tool in the given turn, in first-seen order (inject before search).
func turnRecalledIDs(ctx context.Context, lister eventLister, turnID string) []string {
	if turnID == "" {
		return nil
	}
	var ids []string
	for _, kind := range []string{"inject", "search", "get"} {
		evs, err := lister.ListKBEvents(ctx, store.KBEventFilter{Kind: kind, TurnID: turnID, Limit: alignMaxEvents})
		if err != nil {
			continue
		}
		for _, ev := range evs {
			ids = append(ids, ev.TargetIDs...)
			ids = append(ids, ev.HitIDs...)
		}
	}
	return uniqueIDs(ids)
}

func roundScore(score float64) float64 {
	return math.Round(score*1000) / 1000
}
