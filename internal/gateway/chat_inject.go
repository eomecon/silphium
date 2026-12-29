package gateway

import (
	"context"
	"sync"

	"github.com/eomecon/silphium/internal/core"
)

// chatBackgroundDocLimit is how many document snippets the automatic injection
// asks for per turn.
const chatBackgroundDocLimit = 3

// chatDocSearcher is the subset of kb.Service the chat injection needs.
// It is optional: a Server without it (or with kb.doc_inject off) injects
// memories only.
type chatDocSearcher interface {
	SearchDocs(ctx context.Context, query string, limit int) ([]core.DocHit, error)
}

// chatBackground is the per-turn dynamic context shared by the chat paths.
type chatBackground struct {
	memories []core.Item
	docs     []core.DocHit
}

// recallChatBackground fetches recalled memories and knowledge-base document
// hits for one user turn in parallel, so doc search adds no latency beyond the
// slower of the two lookups. source names the calling surface (gateway_chat,
// gateway_agent) for recall telemetry.
//
// A memory recall failure is returned, as before. A doc search failure is
// dropped: snippets are optional background and must never cost an answer.
func (s *Server) recallChatBackground(ctx context.Context, text, source string) (chatBackground, error) {
	var bg chatBackground
	var memErr error
	var wg sync.WaitGroup

	if s.memory != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			bg.memories, memErr = s.memory.Recall(ctx, core.Query{Text: text, Limit: 5, Source: source})
		}()
	}
	if searcher := s.docSearcher(); searcher != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			docs, err := searcher.SearchDocs(ctx, text, chatBackgroundDocLimit)
			if err == nil {
				bg.docs = docs
			}
		}()
	}
	wg.Wait()
	if memErr != nil {
		return chatBackground{}, memErr
	}
	return bg, nil
}

// docSearcher returns the KB search backend when doc injection is enabled.
func (s *Server) docSearcher() chatDocSearcher {
	if s.config == nil || !s.config.DocInject {
		return nil
	}
	searcher, _ := s.kb.(chatDocSearcher)
	return searcher
}
