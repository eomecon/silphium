package gateway

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/extract"
	"github.com/eomecon/silphium/internal/kb"
	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/store"
)

// ChatExtractor turns a finished exchange into candidate memories. It is the
// async fallback behind the agent's own KB skill: candidates only, never
// auto-adopted.
type ChatExtractor interface {
	Candidates(ctx context.Context, userText, reply string) []core.Candidate
}

type chatCandidateProposer interface {
	Propose(ctx context.Context, c core.Candidate) (string, error)
}

// SetChatExtractor injects the async candidate extractor used after chat
// replies. Optional: a nil extractor disables the fallback.
func (s *Server) SetChatExtractor(ext ChatExtractor) {
	s.extractor = ext
}

// BuildChatExtractor creates the candidate extractor from the current provider
// config. SILPHIUM_EXTRACT_MODEL wins; otherwise extract.DefaultModel is tried,
// then the gateway default model so a minimal config still gets fallback.
func (s *Server) BuildChatExtractor() ChatExtractor {
	rt := s.rt.Load()
	if rt == nil || len(rt.providers) == 0 {
		return nil
	}
	models := make([]string, 0, 3)
	if m := strings.TrimSpace(os.Getenv("SILPHIUM_EXTRACT_MODEL")); m != "" {
		models = append(models, m)
	}
	models = append(models, extract.DefaultModel)
	if m := strings.TrimSpace(rt.defaultModel); m != "" {
		models = append(models, m)
	}
	seen := map[string]bool{}
	for _, model := range models {
		if model == "" || seen[model] {
			continue
		}
		seen[model] = true
		target, resolved, err := rt.resolveTarget(model)
		if err != nil {
			continue
		}
		client := llm.NewOpenAI(llm.Config{
			BaseURL: target.upstream,
			Model:   resolved,
			APIKey:  target.apiKey,
			Timeout: 20 * time.Second,
		})
		return extract.New(client, resolved)
	}
	return nil
}

func (s *Server) kbEventSink() kb.EventSink {
	if sink, ok := s.store.(kb.EventSink); ok {
		return sink
	}
	return nil
}

// logInjected records the L1 injection event for rows recalled into a chat
// prompt. Counters are moved by memory.Recall; this adds attribution.
func (s *Server) logInjected(ctx context.Context, sess store.Session, turn store.Turn, query string, memories []core.Item) {
	if len(memories) == 0 {
		return
	}
	ids := make([]string, 0, len(memories))
	for _, item := range memories {
		if item.ID != "" {
			ids = append(ids, item.ID)
		}
	}
	actor := driver.Actor{SessionID: sess.ID, TurnID: turn.ID}
	if err := kb.LogInjection(ctx, s.kbEventSink(), actor, query, ids); err != nil {
		fmt.Printf("gateway: log kb inject: %v\n", err)
	}
}

// attributeReply parses [kb:<id>] from the finished reply and writes L2 cite +
// L4 outcome attribution. Failures are logged, never returned: the user's
// answer is already stored.
func (s *Server) attributeReply(ctx context.Context, sess store.Session, turn store.Turn, reply string) {
	mem, ok := s.memory.(kb.MemoryAttributor)
	if !ok || strings.TrimSpace(reply) == "" {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	actor := driver.Actor{SessionID: sess.ID, TurnID: turn.ID}
	kb.AttributeReply(cctx, s.kbEventSink(), mem, actor, reply, true)
}

// scheduleExtraction launches the async candidate fallback after a completed
// reply. Detached from the request context on purpose; candidates land in the
// pending list for governance.
func (s *Server) scheduleExtraction(sess store.Session, turn store.Turn, reply string) {
	if s.extractor == nil || strings.TrimSpace(reply) == "" || strings.TrimSpace(turn.Content) == "" {
		return
	}
	userText := turn.Content
	turnID := turn.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		candidates := s.extractor.Candidates(ctx, userText, reply)
		if len(candidates) == 0 {
			return
		}
		proposer, ok := s.memory.(chatCandidateProposer)
		if !ok {
			return
		}
		for _, cand := range candidates {
			if strings.TrimSpace(cand.Content) == "" {
				continue
			}
			cand.Origin = "extractor"
			if cand.SourceTurn == "" {
				cand.SourceTurn = turnID
			}
			if cand.CreatedByTurn == "" {
				cand.CreatedByTurn = turnID
			}
			if _, err := proposer.Propose(ctx, cand); err != nil {
				fmt.Printf("gateway: async memory extraction: %v\n", err)
			}
		}
	}()
}
