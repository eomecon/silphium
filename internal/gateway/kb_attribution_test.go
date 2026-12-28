package gateway

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
)

type kbEventChatStore struct {
	*fakeChatStore
	mu     sync.Mutex
	events []store.KBEvent
}

func (s *kbEventChatStore) InsertKBEvent(_ context.Context, ev store.KBEvent) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
	return "kb_event:1", nil
}

func TestLogInjectedAppendsEvent(t *testing.T) {
	st := &kbEventChatStore{fakeChatStore: &fakeChatStore{}}
	s := NewServer(newTestConfig("http://127.0.0.1:1"))
	s.store = st
	s.logInjected(context.Background(),
		store.Session{ID: "sess:1"}, store.Turn{ID: "turn:1"}, "中文标点",
		[]core.Item{{ID: "memory:a"}, {ID: "memory:b"}})
	if len(st.events) != 1 {
		t.Fatalf("events = %d, want 1", len(st.events))
	}
	ev := st.events[0]
	if ev.Kind != "inject" || ev.Origin != "chat" || ev.SessionID != "sess:1" || ev.TurnID != "turn:1" {
		t.Fatalf("event = %+v", ev)
	}
	if len(ev.HitIDs) != 2 || ev.HitIDs[0] != "memory:a" {
		t.Fatalf("hit ids = %v", ev.HitIDs)
	}
}

type fakeExtractor struct {
	mu   sync.Mutex
	last string
}

func (f *fakeExtractor) Candidates(_ context.Context, userText, reply string) []core.Candidate {
	f.mu.Lock()
	f.last = userText + "|" + reply
	f.mu.Unlock()
	return []core.Candidate{{Scope: "person", Type: "fact", Content: "用户偏好全角标点"}}
}

type fakeExtractingMemory struct {
	done chan struct{}
	once sync.Once

	mu    sync.Mutex
	cands []core.Candidate
}

func (f *fakeExtractingMemory) Recall(context.Context, core.Query) ([]core.Item, error) {
	return nil, nil
}

func (f *fakeExtractingMemory) Propose(_ context.Context, c core.Candidate) (string, error) {
	f.mu.Lock()
	f.cands = append(f.cands, c)
	f.mu.Unlock()
	if f.done != nil {
		f.once.Do(func() { close(f.done) })
	}
	return "memory:new", nil
}

func TestScheduleExtractionProducesCandidatesOnly(t *testing.T) {
	mem := &fakeExtractingMemory{done: make(chan struct{})}
	s := NewServer(newTestConfig("http://127.0.0.1:1"))
	s.memory = mem
	s.extractor = &fakeExtractor{}
	s.scheduleExtraction(
		store.Session{ID: "sess:1"},
		store.Turn{ID: "turn:1", Content: "以后中文标点都用全角"},
		"好的，记住了。",
	)
	select {
	case <-mem.done:
	case <-time.After(2 * time.Second):
		t.Fatal("async extraction did not run")
	}
	mem.mu.Lock()
	defer mem.mu.Unlock()
	if len(mem.cands) != 1 {
		t.Fatalf("proposed %d candidates, want 1", len(mem.cands))
	}
	c := mem.cands[0]
	if c.Origin != "extractor" || c.SourceTurn != "turn:1" || c.CreatedByTurn != "turn:1" {
		t.Fatalf("candidate = %+v", c)
	}
	if !strings.Contains(c.Content, "全角") {
		t.Fatalf("candidate content = %q", c.Content)
	}
}
