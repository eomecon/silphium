package kb

import (
	"context"
	"regexp"
	"strings"

	"github.com/eomecon/silphium/internal/driver"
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

const maxCitationsPerAnswer = 50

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
// reply's success. Returns the ids actually attributed.
func AttributeReply(ctx context.Context, sink EventSink, mem MemoryAttributor, actor driver.Actor, text string, success bool) []string {
	ids := CitationIDs(text)
	if len(ids) == 0 || mem == nil {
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
			ev.Payload = map[string]any{"chars": len(text)}
			_, _ = sink.InsertKBEvent(ctx, ev)
		}
		if success {
			if err := mem.RecordOutcome(ctx, id, true); err == nil && sink != nil {
				ev := eventFor(actor, "outcome", "auto_outcome")
				ev.TargetIDs = []string{id}
				ev.Outcome = "ok"
				ev.Payload = map[string]any{"source": "citation", "outcome": "ok"}
				_, _ = sink.InsertKBEvent(ctx, ev)
			}
		}
	}
	return cited
}
