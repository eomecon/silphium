package kb

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
)

const (
	// docInjectMaxHits caps how many documents automatic chat injection
	// carries; SearchDocs also refuses larger caller limits.
	docInjectMaxHits = 3
	// docInjectSnippetRunes caps one injected excerpt so a long document can
	// never be pasted into the prompt whole.
	docInjectSnippetRunes = 400
	// docSearchMaxHits caps the widened lookup triage uses (SearchDocsLimit).
	docSearchMaxHits = 20
)

// SearchDocs runs a full-text search over live (non-deleted) knowledge-base
// documents and returns clipped excerpts for automatic chat injection. It is
// read-only background lookup: unlike the kb_doc_search tool it does not write
// a read event to kb_event, because it runs on every chat turn and would bury
// the audited tool reads. Callers treat an error as "no hits".
func (s *Service) SearchDocs(ctx context.Context, query string, limit int) ([]core.DocHit, error) {
	if limit <= 0 || limit > docInjectMaxHits {
		limit = docInjectMaxHits
	}
	return s.SearchDocsLimit(ctx, query, limit)
}

// SearchDocsLimit is SearchDocs with a caller-chosen cap (up to
// docSearchMaxHits). Triage uses it to widen the candidate pool it shows the
// model; chat injection keeps using SearchDocs and its 3-hit cap.
func (s *Service) SearchDocsLimit(ctx context.Context, query string, limit int) ([]core.DocHit, error) {
	query = strings.TrimSpace(query)
	if !hasSearchRune(query) {
		return nil, nil
	}
	if limit <= 0 || limit > docSearchMaxHits {
		limit = docSearchMaxHits
	}
	docs, err := s.store.SearchKBDocs(ctx, query, store.KBDocFilter{Limit: limit})
	if err != nil {
		return nil, err
	}
	hits := make([]core.DocHit, 0, len(docs))
	for _, doc := range docs {
		hits = append(hits, core.DocHit{
			ID:      doc.ID,
			Title:   doc.Title,
			Scope:   doc.Scope,
			Content: docSnippet(doc.Body, query, docInjectSnippetRunes),
		})
	}
	return hits, nil
}

// hasSearchRune reports whether query carries anything the full-text index can
// match. Punctuation-only or emoji-only inputs are common chat turns and must
// not turn into a search request that fails upstream.
func hasSearchRune(query string) bool {
	for _, r := range query {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// docSnippet clips body to at most max runes, starting near the first match of
// query so the excerpt shows the relevant part instead of the document's
// opening. Ellipses mark clipped ends and count toward max.
func docSnippet(body, query string, max int) string {
	body = strings.TrimSpace(body)
	if max <= 0 {
		return ""
	}
	runes := []rune(body)
	if len(runes) <= max {
		return body
	}
	start := 0
	if offset := matchRuneOffset(body, query); offset > 0 {
		if lead := max / 4; offset > lead {
			start = offset - lead
		}
	}
	end := start + max
	if end > len(runes) {
		end = len(runes)
		start = end - max
	}
	window := runes[start:end]
	if start > 0 {
		window[0] = '…'
	}
	if end < len(runes) {
		window[len(window)-1] = '…'
	}
	return string(window)
}

// matchRuneOffset finds the first query token in body, case-insensitively, and
// returns its rune offset (-1 when nothing matches). The whole query is tried
// first, then whitespace-separated tokens of at least two runes.
func matchRuneOffset(body, query string) int {
	lowerBody := strings.ToLower(body)
	candidates := append([]string{strings.ToLower(strings.TrimSpace(query))}, tokenCandidates(query)...)
	for _, candidate := range candidates {
		if utf8.RuneCountInString(candidate) == 0 {
			continue
		}
		idx := strings.Index(lowerBody, candidate)
		if idx < 0 {
			continue
		}
		return utf8.RuneCountInString(lowerBody[:idx])
	}
	return -1
}

func tokenCandidates(query string) []string {
	fields := strings.Fields(strings.ToLower(query))
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if utf8.RuneCountInString(field) >= 2 {
			out = append(out, field)
		}
	}
	return out
}
