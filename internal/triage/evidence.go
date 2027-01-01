package triage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/eomecon/silphium/internal/cmdb"
	"github.com/eomecon/silphium/internal/core"
)

// MemorySearcher is the part of *memory.Memory triage reads.
type MemorySearcher interface {
	Recall(ctx context.Context, q core.Query) ([]core.Item, error)
}

// CMDBReader is the part of *cmdb.Service triage reads.
type CMDBReader interface {
	Search(ctx context.Context, f cmdb.Filter) ([]cmdb.CISummary, bool, error)
	GetCI(ctx context.Context, key string) (cmdb.CI, error)
}

// KBDocSearcher is the part of *kb.Service triage reads.
type KBDocSearcher interface {
	SearchDocsLimit(ctx context.Context, query string, limit int) ([]core.DocHit, error)
}

// Sources are the read-only lookups triage draws evidence candidates from.
// Any field may be nil (that source simply contributes no candidates).
type Sources struct {
	Memory MemorySearcher
	CMDB   CMDBReader
	KB     KBDocSearcher
}

const (
	evidencePerSource = 5
	evidenceValueMax  = 800
	evidenceTitleMax  = 80
)

// candidate is one evidence candidate from the store; text is what the C3
// fact check matches draft values against (code-read content only — never
// model-written notes).
type candidate struct {
	Evidence
	text string
}

func clipRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

func contentHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(sum[:])[:12]
}

// queryText builds the search query for evidence lookups from the event.
func queryText(ev Event) string {
	text := strings.TrimSpace(ev.Title + "\n" + ev.Body)
	r := []rune(text)
	if len(r) > 1500 {
		text = string(r[:1500])
	}
	return text
}

// collect gathers evidence candidates from memory, CMDB and the knowledge
// base. A failing source is skipped: the triage still runs, just with fewer
// candidates.
func (src Sources) collect(ctx context.Context, ev Event) []candidate {
	query := queryText(ev)
	if strings.TrimSpace(query) == "" {
		return nil
	}
	var out []candidate
	if src.Memory != nil {
		items, err := src.Memory.Recall(ctx, core.Query{
			Text: query, Limit: evidencePerSource, Source: "triage",
		})
		if err == nil {
			for _, it := range items {
				if strings.TrimSpace(it.ID) == "" || strings.TrimSpace(it.Content) == "" {
					continue
				}
				title := "记忆"
				switch {
				case it.Scope != "" && it.Type != "":
					title = "记忆 · " + it.Scope + "/" + it.Type
				case it.Scope != "":
					title = "记忆 · " + it.Scope
				case it.Type != "":
					title = "记忆 · " + it.Type
				}
				value := clipRunes(it.Content, evidenceValueMax)
				out = append(out, candidate{
					Evidence: Evidence{
						Type: EvidenceMemory, RefID: it.ID, Title: clipRunes(title, evidenceTitleMax),
						Value: value, Version: contentHash(it.Content),
					},
					text: title + "\n" + value,
				})
			}
		}
	}
	if src.CMDB != nil {
		hits, _, err := src.CMDB.Search(ctx, cmdb.Filter{Q: query, Limit: evidencePerSource})
		if err == nil {
			for i, h := range hits {
				if i >= evidencePerSource {
					break
				}
				ci, err := src.CMDB.GetCI(ctx, h.Key)
				if err != nil {
					continue
				}
				title := ci.Name
				if title == "" {
					title = ci.Key
				}
				value := ciValue(ci)
				if value == "" {
					continue
				}
				out = append(out, candidate{
					Evidence: Evidence{
						Type: EvidenceCMDB, RefID: ci.Key, Title: clipRunes(title, evidenceTitleMax),
						Value:   clipRunes(value, evidenceValueMax),
						Version: ci.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
					},
					text: title + "\n" + value,
				})
			}
		}
	}
	if src.KB != nil {
		hits, err := src.KB.SearchDocsLimit(ctx, query, evidencePerSource)
		if err == nil {
			for _, h := range hits {
				if strings.TrimSpace(h.ID) == "" || strings.TrimSpace(h.Content) == "" {
					continue
				}
				title := h.Title
				if title == "" {
					title = h.ID
				}
				out = append(out, candidate{
					Evidence: Evidence{
						Type: EvidenceKB, RefID: h.ID, Title: clipRunes(title, evidenceTitleMax),
						Value: clipRunes(h.Content, evidenceValueMax), Version: contentHash(h.Content),
					},
					text: title + "\n" + h.Content,
				})
			}
		}
	}
	return out
}

// ciValue flattens a CI's attributes into a compact "key=value; …" string —
// the fact text a draft may quote from.
func ciValue(ci cmdb.CI) string {
	if len(ci.Attrs) == 0 {
		if len(ci.Labels) == 0 {
			return ""
		}
		keys := make([]string, 0, len(ci.Labels))
		for k := range ci.Labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, k+"="+ci.Labels[k])
		}
		return strings.Join(parts, "; ")
	}
	keys := make([]string, 0, len(ci.Attrs))
	for k := range ci.Attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%v", k, ci.Attrs[k]))
	}
	return strings.Join(parts, "; ")
}

func candidateKey(typ, refID string) string { return typ + "|" + refID }

// resolveEvidence turns the model's picks into evidence rows: value, version
// and title come from the store-read candidate, never from the model. Picks
// whose ref is not in the candidate pool are kept (with empty value) and
// returned as missing so C2 can fail on them.
func resolveEvidence(picks []GenerationEvidence, pool []candidate) (evidence []Evidence, missing []string) {
	byKey := make(map[string]candidate, len(pool))
	for _, c := range pool {
		byKey[candidateKey(c.Type, c.RefID)] = c
	}
	evidence = make([]Evidence, 0, len(picks))
	seen := map[string]bool{}
	for _, p := range picks {
		typ := strings.TrimSpace(p.Type)
		ref := strings.TrimSpace(p.RefID)
		key := candidateKey(typ, ref)
		if seen[key] {
			continue
		}
		seen[key] = true
		c, ok := byKey[key]
		if !ok {
			evidence = append(evidence, Evidence{
				Type: typ, RefID: ref, Title: ref, Value: "", Version: "", Note: strings.TrimSpace(p.Note),
			})
			missing = append(missing, typ+":"+ref)
			continue
		}
		ev := c.Evidence
		ev.Note = strings.TrimSpace(p.Note)
		evidence = append(evidence, ev)
	}
	return evidence, missing
}
