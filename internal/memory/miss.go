package memory

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
)

const (
	// recallMissKind is the kb_event kind for a recall that returned nothing.
	// Keeping it separate from "search" lets a later query like
	// `kb_events kind=recall_miss` review real questions the store could not
	// answer without scanning every successful search.
	recallMissKind = "recall_miss"
	// RecallMissKind exposes the event kind so callers and tests can filter on
	// it without duplicating the literal.
	RecallMissKind = recallMissKind
	// maxRecallMissRunes bounds the stored query: enough to recognise the
	// question, short enough not to archive a whole prompt.
	maxRecallMissRunes = 200
	// recallMissTimeout bounds the event write; a miss must never fail or slow
	// down the recall that produced it.
	recallMissTimeout = 2 * time.Second
)

// secretPatterns scrub obvious credentials from a stored query. A recall miss
// is telemetry, not a transcript, so a pasted token must not outlive the call.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:sk|pk|rk|ghp|gho|ghs|ghu|glpat|xox[baprs])[-_][A-Za-z0-9_-]{6,}`),
	regexp.MustCompile(`(?i)\b(?:bearer|token)\s+[A-Za-z0-9._~+/=-]{8,}`),
	regexp.MustCompile(`(?i)\b(?:api[_-]?key|apikey|access[_-]?token|secret|password|passwd|pwd)\s*[:=]\s*\S+`),
}

// sanitizeQuery truncates and redacts a query for event storage.
func sanitizeQuery(text string, maxRunes int) string {
	text = strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	for _, re := range secretPatterns {
		text = re.ReplaceAllString(text, "[redacted]")
	}
	if maxRunes <= 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	return string(runes[:maxRunes]) + "…"
}

// recordRecallMiss appends one zero-hit recall to kb_event: when, which query
// (sanitised), where it came from, and whether the vector route was available.
// Best-effort by design — telemetry must not break recall.
func (m *Memory) recordRecallMiss(ctx context.Context, q core.Query, scopes []string, limit int, latency time.Duration) {
	origin := strings.TrimSpace(q.Source)
	if origin == "" {
		origin = "recall"
	}
	if scopes == nil {
		scopes = []string{}
	}
	missCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recallMissTimeout)
	defer cancel()
	_, _ = m.store.InsertKBEvent(missCtx, store.KBEvent{
		Kind:      recallMissKind,
		Tool:      "recall",
		Origin:    origin,
		Query:     sanitizeQuery(q.Text, maxRecallMissRunes),
		Payload:   map[string]any{"scopes": scopes, "limit": limit, "vector": m.vectorEnabled()},
		Outcome:   "miss",
		LatencyMS: int(latency.Milliseconds()),
	})
}
