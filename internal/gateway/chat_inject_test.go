package gateway

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/store"
)

// fakeDocKB is a KBService that also answers SearchDocs, recording the calls
// the chat injection makes.
type fakeDocKB struct {
	docInject fakeDocInjectState
}

type fakeDocInjectState struct {
	hits      []core.DocHit
	err       error
	calls     atomic.Int32
	lastQuery string
	lastLimit int
}

func (f *fakeDocKB) Call(context.Context, string, driver.Actor, map[string]any) (any, error) {
	return nil, errors.New("not used by injection")
}

func (f *fakeDocKB) SearchDocs(_ context.Context, query string, limit int) ([]core.DocHit, error) {
	f.docInject.calls.Add(1)
	f.docInject.lastQuery = query
	f.docInject.lastLimit = limit
	if f.docInject.err != nil {
		return nil, f.docInject.err
	}
	return f.docInject.hits, nil
}

func newDocInjectTestServer(t *testing.T, docInject bool, mem ChatMemory, kb KBService) *Server {
	t.Helper()
	cfg := newTestConfig("http://127.0.0.1:1")
	cfg.DocInject = docInject
	s := NewServer(cfg)
	s.SetChatDeps(nil, nil, mem)
	s.SetKB(kb)
	return s
}

func TestRecallChatBackgroundInjectsDocsAlongsideMemories(t *testing.T) {
	mem := &fakeChatMemory{items: []core.Item{{ID: "m1", Status: "adopted", Content: "记忆"}}}
	kb := &fakeDocKB{}
	kb.docInject.hits = []core.DocHit{{ID: "doc:1", Title: "手册", Content: "片段"}}
	s := newDocInjectTestServer(t, true, mem, kb)

	bg, err := s.recallChatBackground(context.Background(), "怎么部署", "gateway_chat")
	if err != nil {
		t.Fatalf("recallChatBackground: %v", err)
	}
	if len(bg.memories) != 1 || bg.memories[0].ID != "m1" {
		t.Fatalf("memories = %+v", bg.memories)
	}
	if len(bg.docs) != 1 || bg.docs[0].ID != "doc:1" {
		t.Fatalf("docs = %+v", bg.docs)
	}
	if got := kb.docInject.calls.Load(); got != 1 {
		t.Fatalf("SearchDocs calls = %d, want 1", got)
	}
	if kb.docInject.lastQuery != "怎么部署" {
		t.Fatalf("SearchDocs query = %q", kb.docInject.lastQuery)
	}
	if kb.docInject.lastLimit != chatBackgroundDocLimit {
		t.Fatalf("SearchDocs limit = %d, want %d", kb.docInject.lastLimit, chatBackgroundDocLimit)
	}
}

func TestRecallChatBackgroundNoHitsProducesNoDocs(t *testing.T) {
	s := newDocInjectTestServer(t, true, &fakeChatMemory{}, &fakeDocKB{})
	bg, err := s.recallChatBackground(context.Background(), "随便问问", "gateway_chat")
	if err != nil {
		t.Fatalf("recallChatBackground: %v", err)
	}
	if len(bg.docs) != 0 {
		t.Fatalf("docs = %+v, want none", bg.docs)
	}
}

func TestRecallChatBackgroundDocInjectSwitchOff(t *testing.T) {
	mem := &fakeChatMemory{items: []core.Item{{ID: "m1", Status: "adopted", Content: "记忆"}}}
	kb := &fakeDocKB{}
	kb.docInject.hits = []core.DocHit{{ID: "doc:1", Content: "片段"}}
	s := newDocInjectTestServer(t, false, mem, kb)

	bg, err := s.recallChatBackground(context.Background(), "怎么部署", "gateway_chat")
	if err != nil {
		t.Fatalf("recallChatBackground: %v", err)
	}
	if len(bg.memories) != 1 {
		t.Fatalf("memories = %+v, want memory-only injection", bg.memories)
	}
	if len(bg.docs) != 0 {
		t.Fatalf("docs = %+v, want none when doc_inject is off", bg.docs)
	}
	if got := kb.docInject.calls.Load(); got != 0 {
		t.Fatalf("SearchDocs calls = %d, want 0", got)
	}
}

func TestRecallChatBackgroundDocSearchErrorIsDropped(t *testing.T) {
	mem := &fakeChatMemory{items: []core.Item{{ID: "m1", Status: "adopted", Content: "记忆"}}}
	kb := &fakeDocKB{}
	kb.docInject.err = errors.New("db down")
	s := newDocInjectTestServer(t, true, mem, kb)

	bg, err := s.recallChatBackground(context.Background(), "怎么部署", "gateway_chat")
	if err != nil {
		t.Fatalf("doc search failure must not fail the turn: %v", err)
	}
	if len(bg.memories) != 1 || len(bg.docs) != 0 {
		t.Fatalf("bg = %+v", bg)
	}
}

func TestRecallChatBackgroundMemoryErrorStillReturned(t *testing.T) {
	mem := &fakeChatMemory{err: errors.New("memory down")}
	s := newDocInjectTestServer(t, true, mem, &fakeDocKB{})

	if _, err := s.recallChatBackground(context.Background(), "怎么部署", "gateway_chat"); err == nil {
		t.Fatal("memory recall error must surface, matching earlier behavior")
	}
}

// TestRecallChatBackgroundRunsSearchInParallel: memory recall waits for the
// doc search to start; a serial implementation would deadlock and time out.
func TestRecallChatBackgroundRunsSearchInParallel(t *testing.T) {
	docStarted := make(chan struct{})
	mem := &blockingMemory{wait: docStarted}
	kb := &startSignalKB{started: docStarted}
	s := newDocInjectTestServer(t, true, mem, kb)

	done := make(chan error, 1)
	go func() {
		bg, err := s.recallChatBackground(context.Background(), "并行", "gateway_chat")
		if err == nil && (len(bg.memories) != 1 || len(bg.docs) != 1) {
			err = errors.New("missing background")
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			// Format without importing fmt to keep the failure message simple.
			t.Fatalf("recallChatBackground: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("memory recall and doc search did not run in parallel")
	}
}

type blockingMemory struct {
	wait chan struct{}
}

func (m *blockingMemory) Recall(ctx context.Context, _ core.Query) ([]core.Item, error) {
	select {
	case <-m.wait:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(2 * time.Second):
		return nil, errors.New("doc search never started")
	}
	return []core.Item{{ID: "m1", Status: "adopted"}}, nil
}

type startSignalKB struct {
	started chan struct{}
	once    atomic.Bool
}

func (k *startSignalKB) Call(context.Context, string, driver.Actor, map[string]any) (any, error) {
	return nil, errors.New("not used by injection")
}

func (k *startSignalKB) SearchDocs(context.Context, string, int) ([]core.DocHit, error) {
	if k.once.CompareAndSwap(false, true) {
		close(k.started)
	}
	return []core.DocHit{{ID: "doc:1", Content: "片段"}}, nil
}

// TestDocSearcherRequiresKBAndLiveConfig: without a KB service or with the
// switch off there is no searcher, so nothing is looked up.
func TestDocSearcherRequiresKBAndLiveConfig(t *testing.T) {
	s := newDocInjectTestServer(t, true, nil, nil)
	if s.docSearcher() != nil {
		t.Fatal("no KB service must mean no doc searcher")
	}
	s = newDocInjectTestServer(t, false, nil, &fakeDocKB{})
	if s.docSearcher() != nil {
		t.Fatal("doc_inject=false must mean no doc searcher")
	}
	s = newDocInjectTestServer(t, true, nil, &fakeDocKB{})
	if s.docSearcher() == nil {
		t.Fatal("KB service with doc_inject on must expose a searcher")
	}
}

// TestStreamChatPassesDocHitsToCore checks the handler wiring: a document hit
// from the KB search reaches core.Input.Docs alongside the recalled memories.
func TestStreamChatPassesDocHitsToCore(t *testing.T) {
	st := newFakeChatStore()
	st.byID["s1"] = store.Session{ID: "s1"}
	st.turnsBySession["s1"] = []store.Turn{{Seq: 1, Role: "user", Content: "prev"}}
	c := &fakeChatCore{events: []core.Event{{Type: core.EventRunEnd, State: core.RunDone}}}
	mem := &fakeChatMemory{items: []core.Item{{ID: "m1", Content: "remembered"}}}
	kb := &fakeDocKB{}
	kb.docInject.hits = []core.DocHit{{ID: "doc:7", Title: "运维手册", Content: "重启网关"}}

	cfg := newTestConfig("http://127.0.0.1:1")
	cfg.DocInject = true
	s := NewServer(cfg)
	s.SetChatDeps(st, c, mem)
	s.SetKB(kb)

	w := doChatRequest(s.routes(), http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"怎么重启"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if len(c.input.Docs) != 1 || c.input.Docs[0].ID != "doc:7" {
		t.Fatalf("core input docs = %+v", c.input.Docs)
	}
	if len(c.input.Memories) != 1 {
		t.Fatalf("core input memories = %+v", c.input.Memories)
	}
}

// TestChatAgentPromptCarriesDocHits checks the external-agent path: doc hits
// flatten into the prompt with the same labels as the plain chat path.
func TestChatAgentPromptCarriesDocHits(t *testing.T) {
	st := newFakeChatStore()
	st.byID["s1"] = store.Session{ID: "s1"}
	agent := &fakeAgentDriver{events: []driver.Event{
		{Type: driver.EventRunFinished, Status: driver.RunCompleted},
	}}
	kb := &fakeDocKB{}
	kb.docInject.hits = []core.DocHit{{ID: "doc:7", Title: "运维手册", Content: "重启网关"}}

	cfg := newTestConfig("http://127.0.0.1:1")
	cfg.DocInject = true
	s := NewServer(cfg)
	s.SetChatDeps(st, &fakeChatCore{}, nil)
	s.SetKB(kb)
	s.SetChatAgent(agent)

	w := doChatRequest(s.routes(), http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"怎么重启","stream":true}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	for _, want := range []string{"[doc:doc:7]", "运维手册", "重启网关"} {
		if !strings.Contains(agent.req.Prompt, want) {
			t.Fatalf("agent prompt missing %q:\n%s", want, agent.req.Prompt)
		}
	}
}
