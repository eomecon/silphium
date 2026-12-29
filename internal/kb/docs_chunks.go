package kb

import (
	"context"

	"github.com/eomecon/silphium/internal/store"
)

// syncDocChunks replaces a document's searchable chunks and logs the failure
// on the current governance event. Called after every create/update/restore;
// the store also backfills docs whose chunked flag is still false.
func (s *Service) syncDocChunks(ctx context.Context, ev store.KBEvent, docID, body string) error {
	if err := s.store.ReplaceKBDocChunks(ctx, docID, body); err != nil {
		s.logError(ctx, ev, map[string]any{"id": docID}, "", err)
		return err
	}
	return nil
}

// docHitView is one hit in the kb_doc_search response. Every hit names its
// parent document (doc_id) so callers can trace a chunk back to the original
// doc. Match is "chunk" for a body/section match and "title" for a title-only
// match; only chunk hits carry chunk_id / index / heading / offset / text.
type docHitView struct {
	DocID     string  `json:"doc_id"`
	Title     string  `json:"title"`
	Scope     string  `json:"scope"`
	ProjectID string  `json:"project_id,omitempty"`
	Match     string  `json:"match"`
	ChunkID   string  `json:"chunk_id,omitempty"`
	Index     *int    `json:"index,omitempty"`
	Heading   string  `json:"heading,omitempty"`
	Offset    *int    `json:"offset,omitempty"`
	Text      string  `json:"text,omitempty"`
	Score     float64 `json:"score"`
}

func docHitViews(hits []store.KBDocHit) []docHitView {
	out := make([]docHitView, 0, len(hits))
	for _, hit := range hits {
		for _, c := range hit.Chunks {
			idx := c.Index
			off := c.Offset
			out = append(out, docHitView{
				DocID: hit.Doc.ID, Title: hit.Doc.Title, Scope: hit.Doc.Scope,
				ProjectID: hit.Doc.ProjectID, Match: "chunk",
				ChunkID: c.ID, Index: &idx, Heading: c.Heading, Offset: &off,
				Text: c.Text, Score: c.Score,
			})
		}
		if hit.TitleScore > 0 || len(hit.Chunks) == 0 {
			out = append(out, docHitView{
				DocID: hit.Doc.ID, Title: hit.Doc.Title, Scope: hit.Doc.Scope,
				ProjectID: hit.Doc.ProjectID, Match: "title", Score: hit.TitleScore,
			})
		}
	}
	return out
}
