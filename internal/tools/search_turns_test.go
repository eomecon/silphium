package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/store"
)

// fakeTurnSearcher records the arguments the tool sent and returns scripted
// hits, so the tool's formatting and defaulting can be tested without a database.
type fakeTurnSearcher struct {
	hits []store.TurnHit
	err  error

	calls []searchArg
}

type searchArg struct {
	session        string
	query          string
	fromSeq, toSeq int
	role           string
	limit          int
}

func (f *fakeTurnSearcher) SearchTurns(_ context.Context, sessionID, query string, fromSeq, toSeq int, role string, limit int) ([]store.TurnHit, error) {
	f.calls = append(f.calls, searchArg{session: sessionID, query: query, fromSeq: fromSeq, toSeq: toSeq, role: role, limit: limit})
	return f.hits, f.err
}

func TestSearchTurnsToolDefaultsToCurrentSession(t *testing.T) {
	searcher := &fakeTurnSearcher{hits: []store.TurnHit{
		{Seq: 3, Role: "user", Content: "约定：中文文档用全角标点。"},
	}}
	tool := NewSearchTurns(searcher, func() string { return "session:cur" })

	out, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"约定"}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(searcher.calls) != 1 {
		t.Fatalf("searcher calls = %d, want 1", len(searcher.calls))
	}
	call := searcher.calls[0]
	if call.session != "session:cur" {
		t.Fatalf("session = %q, want the current session", call.session)
	}
	if call.query != "约定" || call.limit != 5 {
		t.Fatalf("call = %+v, want query 约定 and default limit 5", call)
	}
	for _, want := range []string{"第 3 轮", "用户", "约定：中文文档用全角标点。"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

func TestSearchTurnsToolExplicitFilters(t *testing.T) {
	searcher := &fakeTurnSearcher{hits: []store.TurnHit{{Seq: 6, Role: "assistant", Content: "进度更新"}}}
	tool := NewSearchTurns(searcher, func() string { return "session:cur" })

	_, err := tool.Execute(context.Background(), json.RawMessage(
		`{"query":"进度","session":"session:other","from_seq":5,"to_seq":8,"role":"assistant","limit":20,"max_chars":100}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	call := searcher.calls[0]
	if call.session != "session:other" || call.fromSeq != 5 || call.toSeq != 8 || call.role != "assistant" || call.limit != 20 {
		t.Fatalf("call = %+v, want the explicit filters passed through", call)
	}
}

func TestSearchTurnsToolEmptyResult(t *testing.T) {
	tool := NewSearchTurns(&fakeTurnSearcher{}, func() string { return "session:cur" })
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"不存在"}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(out, "没有找到") {
		t.Fatalf("output = %q, want a clear empty-result sentence", out)
	}
}

func TestSearchTurnsToolClipsSnippet(t *testing.T) {
	long := strings.Repeat("长", 2000)
	searcher := &fakeTurnSearcher{hits: []store.TurnHit{{Seq: 1, Role: "user", Content: long}}}
	tool := NewSearchTurns(searcher, func() string { return "session:cur" })

	out, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"长","max_chars":100}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(out, "已截断") {
		t.Fatalf("a clipped snippet must say so:\n%s", out)
	}
	if len([]rune(out)) > 400 {
		t.Fatalf("output = %d runes, the snippet was not clipped", len([]rune(out)))
	}
}

func TestSearchTurnsToolValidates(t *testing.T) {
	tool := NewSearchTurns(&fakeTurnSearcher{}, func() string { return "session:cur" })

	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"query":""}`)); err == nil {
		t.Fatal("an empty query must fail")
	}
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"query":"x","role":"system"}`)); err == nil {
		t.Fatal("an unsupported role must fail")
	}
	noSession := NewSearchTurns(&fakeTurnSearcher{}, func() string { return "" })
	if _, err := noSession.Execute(context.Background(), json.RawMessage(`{"query":"x"}`)); err == nil {
		t.Fatal("no resolvable session and no explicit one must fail")
	}
}

// TestRegistryRegistersSearchTurns: the tool is only advertised when a searcher
// is wired, and Execute routes to it.
func TestRegistryRegistersSearchTurns(t *testing.T) {
	searcher := &fakeTurnSearcher{hits: []store.TurnHit{{Seq: 3, Role: "user", Content: "约定"}}}
	registry := NewRegistry(RegistryConfig{
		Runner:   &fakeRunner{},
		ExecRoot: t.TempDir(),
		Turns:    searcher,
		Session:  func() string { return "session:cur" },
	})

	var found bool
	for _, tool := range registry.List() {
		if tool.Name == "search_turns" {
			found = true
		}
	}
	if !found {
		t.Fatalf("search_turns is not advertised: %+v", registry.List())
	}

	out, err := registry.Execute(context.Background(), "search_turns", json.RawMessage(`{"query":"约定"}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(out, "第 3 轮") {
		t.Fatalf("registry did not route to the searcher:\n%s", out)
	}

	// Without a searcher the tool is absent and calling it errors.
	bare := NewRegistry(RegistryConfig{Runner: &fakeRunner{}, ExecRoot: t.TempDir()})
	for _, tool := range bare.List() {
		if tool.Name == "search_turns" {
			t.Fatal("search_turns advertised without a searcher")
		}
	}
	if _, err := bare.Execute(context.Background(), "search_turns", json.RawMessage(`{"query":"x"}`)); err == nil {
		t.Fatal("calling search_turns without a searcher must error")
	}
}
