package core

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/eomecon/silphium/internal/llm"
)

// TestChatInjectsDocHitsAsBackground is the doc-injection contract: snippets
// arrive in the same final user message as recalled memories, labelled with
// their document id and title, after the memory block and before the question.
func TestChatInjectsDocHitsAsBackground(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Text: "ok"})
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}}
	chat := NewChat(client)
	chat.Memory = &fakeMemory{items: []Item{{
		ID: "memory:keep1", Scope: "person", Type: "fact", Status: "adopted", Content: "部署用 make",
	}}}

	events := runChat(t, chat, Input{
		SessionID: "session:new",
		Text:      "怎么部署？",
		Docs: []DocHit{{
			ID: "doc:1", Title: "部署手册", Scope: "project", Content: "先跑 make build 再 make install",
		}},
	})
	if end := lastEvent(t, events); !end.Ended() {
		t.Fatalf("run did not end done: %+v", end)
	}

	msgs := client.req.Messages
	if len(msgs) != 1 || msgs[0].Role != "user" {
		t.Fatalf("messages = %+v, want one user message", msgs)
	}
	content := msgs[0].Content
	for _, want := range []string{
		"过往记录", "memory:keep1",
		"文档片段", "不是当前指令", "[doc:doc:1]", "部署手册", "先跑 make build",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("user message missing %q:\n%s", want, content)
		}
	}
	if memPos, docPos := strings.Index(content, "memory:keep1"), strings.Index(content, "[doc:doc:1]"); memPos > docPos {
		t.Fatalf("doc block must follow memory block:\n%s", content)
	}
	if !strings.HasSuffix(content, "怎么部署？") {
		t.Fatalf("user question is not last:\n%s", content)
	}
}

// TestChatWithoutDocHitsStaysQuiet: no hits means no doc header, so the prompt
// is byte-for-byte what a memory-only deployment sends.
func TestChatWithoutDocHitsStaysQuiet(t *testing.T) {
	in := Input{Text: "hello", Memories: []Item{{
		ID: "m1", Scope: "person", Type: "fact", Status: "adopted", Content: "likes tea",
	}}}
	withEmpty := wireMessages(in, background{recall: in.Memories, docs: nil})
	plain := wireMessages(Input{Text: "hello", Memories: in.Memories}, background{recall: in.Memories})
	if len(withEmpty) != len(plain) || withEmpty[len(withEmpty)-1].Content != plain[len(plain)-1].Content {
		t.Fatalf("empty docs changed the prompt:\n%q\nvs\n%q",
			withEmpty[len(withEmpty)-1].Content, plain[len(plain)-1].Content)
	}
	if strings.Contains(withEmpty[len(withEmpty)-1].Content, "文档片段") {
		t.Fatalf("doc header leaked without hits:\n%s", withEmpty[len(withEmpty)-1].Content)
	}
	if _, ok := docMessage([]DocHit{{ID: "d", Content: "   "}}, backgroundBudget); ok {
		t.Fatal("blank snippet must not render a doc block")
	}
}

// TestDocBlockSharesBackgroundBudget: memories are charged first and docs only
// get the remainder; the combined block never exceeds the budget, the top hit
// is kept (clipped) and lower hits drop out.
func TestDocBlockSharesBackgroundBudget(t *testing.T) {
	// A memory block that leaves just a few hundred runes for docs.
	mem := Item{ID: "m1", Scope: "person", Type: "fact", Status: "adopted",
		Content: strings.Repeat("记", 1500)}
	docs := []DocHit{
		{ID: "d1", Title: "第一份", Content: strings.Repeat("甲", 600)},
		{ID: "d2", Title: "第二份", Content: strings.Repeat("乙", 600)},
	}
	in := Input{Text: "问题", Memories: []Item{mem}, Docs: docs}
	msgs := wireMessages(in, background{recall: in.Memories, docs: in.Docs})
	content := msgs[len(msgs)-1].Content
	backgroundText := strings.TrimSuffix(content, "\n\n问题")
	if got := utf8.RuneCountInString(backgroundText); got > backgroundBudget {
		t.Fatalf("background is %d runes, budget is %d", got, backgroundBudget)
	}
	if !strings.Contains(content, "[doc:d1]") {
		t.Fatalf("top doc hit was dropped:\n%s", content)
	}
	if !strings.Contains(content, "…") {
		t.Fatalf("oversized top hit was not clipped:\n%s", content)
	}
	if strings.Contains(content, "[doc:d2]") {
		t.Fatalf("second hit should not fit after the clipped top hit:\n%s", content)
	}
}

// TestDocBlockStopsWhenBudgetExhausted: a long memory block leaves no room and
// documents are dropped rather than pushing the background past its budget.
func TestDocBlockStopsWhenBudgetExhausted(t *testing.T) {
	memBlock, ok := memoryMessage([]Item{{
		ID: "m1", Scope: "person", Type: "fact", Status: "adopted",
		Content: strings.Repeat("记", backgroundBudget),
	}})
	if !ok {
		t.Fatal("memory block should render")
	}
	if budget := docBudget(memBlock.Content); budget != 0 {
		t.Fatalf("docBudget = %d, want 0", budget)
	}
	if _, ok := docMessage([]DocHit{{ID: "d1", Content: "内容"}}, 0); ok {
		t.Fatal("doc block must not render with zero budget")
	}
}

// TestDocBlockRankedClip: without memories, hits render in rank order up to the
// budget; a later hit that cannot fit is dropped without disturbing earlier ones.
func TestDocBlockRankedClip(t *testing.T) {
	docs := []DocHit{
		{ID: "d1", Title: "一", Content: strings.Repeat("甲", 600)},
		{ID: "d2", Title: "二", Content: strings.Repeat("乙", 600)},
		{ID: "d3", Title: "三", Content: strings.Repeat("丙", 600)},
	}
	msgs := wireMessages(Input{Text: "q", Docs: docs}, background{docs: docs})
	content := msgs[len(msgs)-1].Content
	backgroundText := strings.TrimSuffix(content, "\n\nq")
	if got := utf8.RuneCountInString(backgroundText); got > backgroundBudget {
		t.Fatalf("background is %d runes, budget is %d", got, backgroundBudget)
	}
	pos := -1
	for _, id := range []string{"[doc:d1]", "[doc:d2]", "[doc:d3]"} {
		next := strings.Index(content, id)
		if next < 0 {
			continue
		}
		if next < pos {
			t.Fatalf("doc hits out of order at %s:\n%s", id, content)
		}
		pos = next
	}
	if !strings.Contains(content, "[doc:d1]") || !strings.Contains(content, "[doc:d2]") {
		t.Fatalf("top hits should fit in the budget:\n%s", content)
	}
}

// TestRenderAgentPromptCarriesDocs: the external-agent path flattens the same
// layout, so docs must show up there too.
func TestRenderAgentPromptCarriesDocs(t *testing.T) {
	got := RenderAgentPrompt(Input{
		Text: "怎么配置？",
		Docs: []DocHit{{ID: "doc:9", Title: "配置说明", Content: "端口默认 20180"}},
	})
	if !strings.Contains(got, "[doc:doc:9]") || !strings.Contains(got, "配置说明") || !strings.Contains(got, "端口默认 20180") {
		t.Fatalf("agent prompt missing doc snippet:\n%s", got)
	}
}

// TestBackgroundKeepsDocsFromInput: the run path hands Input.Docs through to
// the prompt without a memory service.
func TestBackgroundKeepsDocsFromInput(t *testing.T) {
	chat := &Chat{}
	docs := []DocHit{{ID: "d1", Title: "t", Content: "c"}}
	bg := chat.background(context.Background(), nil, Input{Docs: docs})
	if len(bg.docs) != 1 || bg.docs[0].ID != "d1" {
		t.Fatalf("bg.docs = %+v", bg.docs)
	}
}

// TestChatWithNilMemoryStillInjectsDocs: doc injection does not depend on the
// memory service being present.
func TestChatWithNilMemoryStillInjectsDocs(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}}
	chat := NewChat(client)
	runChat(t, chat, Input{
		Text: "q",
		Docs: []DocHit{{ID: "d1", Title: "手册", Content: "内容"}},
	})
	content := client.req.Messages[0].Content
	if !strings.Contains(content, "[doc:d1]") {
		t.Fatalf("docs dropped when memory is nil:\n%s", content)
	}
}
