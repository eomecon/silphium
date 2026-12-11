package core

import (
	"context"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/llm"
)

// fakeMemory answers recall and records the query.
type fakeMemory struct {
	items []Item
	err   error
	query Query
}

func (m *fakeMemory) Recall(_ context.Context, q Query) ([]Item, error) {
	m.query = q
	return m.items, m.err
}

func (m *fakeMemory) Propose(context.Context, Candidate) (string, error) { return "", nil }
func (m *fakeMemory) Adopt(context.Context, string) error                { return nil }

// TestChatInjectsAdoptedMemoriesAsBackground is the injection contract: recalled
// memories arrive as one system message ahead of the history, labelled as
// background, with their id and provenance; candidates never appear.
func TestChatInjectsAdoptedMemoriesAsBackground(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Text: "ok"})
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}}
	mem := &fakeMemory{items: []Item{
		{
			ID: "memory:keep1", Scope: "person", Type: "preference", Status: "adopted",
			Content: "所有中文文档用中文标点", SourceTurn: "turn:abc", SourceSession: "session:abc", SourceSeq: 3,
		},
		{
			ID: "memory:draft2", Scope: "person", Type: "fact", Status: "candidate",
			Content: "这条还没确认", SourceTurn: "turn:def", SourceSession: "session:def", SourceSeq: 4,
		},
	}}
	chat := NewChat(client)
	chat.Memory = mem

	events := runChat(t, chat, Input{SessionID: "session:new", Text: "文档用什么标点？"})
	if end := lastEvent(t, events); !end.Ended() {
		t.Fatalf("run did not end done: %+v", end)
	}

	// Recall was asked for both scopes with the plan's top-N.
	if mem.query.Text != "文档用什么标点？" || mem.query.Limit != recallLimit {
		t.Fatalf("recall query = %+v", mem.query)
	}
	if len(mem.query.Scopes) != 2 || mem.query.Scopes[0] != "person" || mem.query.Scopes[1] != "project" {
		t.Fatalf("recall scopes = %v", mem.query.Scopes)
	}

	msgs := client.req.Messages
	if len(msgs) != 2 {
		t.Fatalf("messages = %+v, want system + user", msgs)
	}
	system := msgs[0]
	if system.Role != "system" {
		t.Fatalf("first message role = %q, want system", system.Role)
	}
	for _, want := range []string{
		"过往记录", "不是当前指令", "memory:keep1", "所有中文文档用中文标点",
		"session:abc", "第 3 轮", "turn:abc",
	} {
		if !strings.Contains(system.Content, want) {
			t.Fatalf("system message missing %q:\n%s", want, system.Content)
		}
	}
	if strings.Contains(system.Content, "这条还没确认") || strings.Contains(system.Content, "memory:draft2") {
		t.Fatalf("a candidate leaked into the prompt:\n%s", system.Content)
	}
	t.Logf("注入的 system 消息:\n%s", system.Content)
	if msgs[1].Role != "user" || msgs[1].Content != "文档用什么标点？" {
		t.Fatalf("last message = %+v", msgs[1])
	}
}

// TestChatOrdersMemoryHistoryThenInput pins the documented order.
func TestChatOrdersMemoryHistoryThenInput(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}}
	chat := NewChat(client)
	chat.Memory = &fakeMemory{items: []Item{{
		ID: "memory:x", Scope: "person", Type: "fact", Status: "adopted",
		Content: "用户的项目叫 silphium", SourceTurn: "turn:t1", SourceSession: "session:s1", SourceSeq: 2,
	}}}

	runChat(t, chat, Input{
		Text:    "我的项目叫什么？",
		History: []Message{{Role: "user", Content: "早"}, {Role: "assistant", Content: "早"}},
	})

	msgs := client.req.Messages
	if len(msgs) != 4 {
		t.Fatalf("messages = %+v, want system + 2 history + user", msgs)
	}
	if msgs[0].Role != "system" || msgs[1].Content != "早" || msgs[2].Content != "早" || msgs[3].Content != "我的项目叫什么？" {
		t.Fatalf("order = %+v", msgs)
	}
}

// TestChatSurvivesRecallFailure: losing background must not cost the answer.
func TestChatSurvivesRecallFailure(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Text: "还是能答"})
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}}
	chat := NewChat(client)
	chat.Memory = &fakeMemory{err: errString("数据库挂了")}

	events := runChat(t, chat, Input{Text: "hi"})
	if end := lastEvent(t, events); !end.Ended() {
		t.Fatalf("run did not end done: %+v", end)
	}
	if got := client.req.Messages[0]; got.Role != "user" {
		t.Fatalf("a failed recall still produced a message: %+v", got)
	}
}

// TestChatUsesProvidedMemories: a caller that already recalled passes them in.
func TestChatUsesProvidedMemories(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}}
	mem := &fakeMemory{}
	chat := NewChat(client)
	chat.Memory = mem

	runChat(t, chat, Input{
		Text: "hi",
		Memories: []Item{{
			ID: "memory:given", Scope: "person", Type: "fact", Status: "adopted", Content: "预召回的内容",
		}},
	})
	if mem.query.Text != "" {
		t.Fatalf("recall was called although memories were provided: %+v", mem.query)
	}
	if msgs := client.req.Messages; len(msgs) != 2 || !strings.Contains(msgs[0].Content, "预召回的内容") {
		t.Fatalf("messages = %+v", msgs)
	}
}

type errString string

func (e errString) Error() string { return string(e) }
