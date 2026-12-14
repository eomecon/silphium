package core

import (
	"context"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/llm"
)

// fakeMemory answers recall and records the query. pinned is the always-on
// channel's answer; skipped is what the budget could not fit.
type fakeMemory struct {
	items []Item
	err   error
	query Query

	pinned  []Item
	skipped []Item
	budget  int
}

func (m *fakeMemory) Recall(_ context.Context, q Query) ([]Item, error) {
	m.query = q
	return m.items, m.err
}

func (m *fakeMemory) Pinned(_ context.Context, limitChars int) ([]Item, []Item, error) {
	m.budget = limitChars
	if m.err != nil {
		return nil, nil, m.err
	}
	return m.pinned, m.skipped, nil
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

// TestChatReportsInjectedMemories: the run says which memories entered the
// prompt, once, before the model answers. That event is what the transport
// records on the turn and what the evaluation reads to tell "not recalled" from
// "recalled but unused".
func TestChatReportsInjectedMemories(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Text: "ok"})
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}}
	mem := &fakeMemory{
		pinned: []Item{{ID: "memory:p", Scope: "person", Type: "rule", Status: "adopted", Pinned: true, Content: "常驻的一条"}},
		items: []Item{
			{ID: "memory:r", Scope: "person", Type: "fact", Status: "adopted", Content: "召回的一条"},
			{ID: "memory:draft", Scope: "person", Type: "fact", Status: "candidate", Content: "候选不该算注入"},
		},
	}
	chat := NewChat(client)
	chat.Memory = mem

	events := runChat(t, chat, Input{Text: "问题"})

	var payload string
	seen := 0
	for _, ev := range events {
		if ev.Type != EventMemoryInjected {
			continue
		}
		seen++
		payload = string(ev.Payload)
	}
	if seen != 1 {
		t.Fatalf("memory.injected emitted %d times, want once: %+v", seen, events)
	}
	for _, want := range []string{"memory:p", "memory:r"} {
		if !strings.Contains(payload, want) {
			t.Fatalf("payload missing %q: %s", want, payload)
		}
	}
	if strings.Contains(payload, "memory:draft") {
		t.Fatalf("a candidate was reported as injected: %s", payload)
	}
	// It precedes the answer: the record is a snapshot of what the run sent,
	// not something derived afterwards.
	if events[0].Type == EventMemoryInjected {
		t.Fatalf("injection reported before run.start: %+v", events[0])
	}
}

// TestChatReportsNoInjectionWithNoMemory: the event is only emitted when
// something entered the prompt; an empty prompt has nothing to record.
func TestChatReportsNoInjectionWithNoMemory(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}}
	chat := NewChat(client)
	chat.Memory = &fakeMemory{}

	for _, ev := range runChat(t, chat, Input{Text: "hi"}) {
		if ev.Type == EventMemoryInjected {
			t.Fatalf("unexpected memory.injected: %s", ev.Payload)
		}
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

// TestChatInjectsPinnedEvenWhenTheInputDoesNotMatch is the M5a contract: the
// always-on channel is independent of relevance, so a convention is in the
// prompt on a turn that has nothing to do with it. Recall alone cannot do this —
// "今天几号" matches no rule.
func TestChatInjectsPinnedEvenWhenTheInputDoesNotMatch(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Text: "12 月 12 日"})
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}}
	mem := &fakeMemory{pinned: []Item{{
		ID: "memory:rule1", Scope: "person", Type: "rule", Status: "adopted", Pinned: true,
		Content: "中文文档统一用全角标点", Importance: 1,
	}}}
	chat := NewChat(client)
	chat.Memory = mem

	events := runChat(t, chat, Input{Text: "今天几号"})
	if end := lastEvent(t, events); !end.Ended() {
		t.Fatalf("run did not end done: %+v", end)
	}

	// The pinned channel owns the plan's budget.
	if mem.budget != pinnedBudget {
		t.Fatalf("pinned budget = %d, want %d", mem.budget, pinnedBudget)
	}

	msgs := client.req.Messages
	if len(msgs) != 2 || msgs[0].Role != "system" {
		t.Fatalf("messages = %+v, want system + user", msgs)
	}
	for _, want := range []string{"常驻约定", "memory:rule1", "中文文档统一用全角标点"} {
		if !strings.Contains(msgs[0].Content, want) {
			t.Fatalf("pinned block missing %q:\n%s", want, msgs[0].Content)
		}
	}
	// Nothing matched the input, so no recall block: the convention arrived
	// through the always-on channel alone.
	if strings.Contains(msgs[0].Content, "过往记录") {
		t.Fatalf("recall block appeared for an unrelated input:\n%s", msgs[0].Content)
	}
	if msgs[1].Content != "今天几号" {
		t.Fatalf("last message = %+v", msgs[1])
	}
	t.Logf("注入的 pinned 消息:\n%s", msgs[0].Content)
}

// TestChatPinnedAndRecallNeverDuplicateARow: a row that is both pinned and
// matched belongs to the always-on block only.
func TestChatPinnedAndRecallNeverDuplicateARow(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}}
	shared := Item{
		ID: "memory:both", Scope: "person", Type: "preference", Status: "adopted",
		Pinned: true, Content: "提交信息用中文写清楚原因",
		SourceTurn: "turn:t1", SourceSession: "session:s1", SourceSeq: 2,
	}
	mem := &fakeMemory{
		pinned: []Item{shared},
		items:  []Item{shared, {ID: "memory:only-hit", Scope: "person", Type: "fact", Status: "adopted", Content: "另一个命中的事实"}},
	}
	chat := NewChat(client)
	chat.Memory = mem

	runChat(t, chat, Input{Text: "提交信息怎么写"})

	var pinnedBlock, recallBlock string
	for _, m := range client.req.Messages {
		if m.Role != "system" {
			continue
		}
		switch {
		case strings.Contains(m.Content, pinnedHeader):
			pinnedBlock = m.Content
		case strings.Contains(m.Content, memoryHeader):
			recallBlock = m.Content
		}
	}
	if !strings.Contains(pinnedBlock, "提交信息用中文写清楚原因") {
		t.Fatalf("pinned block = %q", pinnedBlock)
	}
	if strings.Contains(recallBlock, "memory:both") {
		t.Fatalf("a pinned row was injected a second time as background:\n%s", recallBlock)
	}
	if !strings.Contains(recallBlock, "另一个命中的事实") {
		t.Fatalf("recall block lost its own hit:\n%s", recallBlock)
	}
	t.Logf("pinned:\n%s\n\nrecall:\n%s", pinnedBlock, recallBlock)
}

// TestChatReportsPinnedThatDidNotFit: the budget may drop rows, but never
// silently. What did not fit arrives as an event the transport prints.
func TestChatReportsPinnedThatDidNotFit(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}}
	mem := &fakeMemory{
		pinned: []Item{{ID: "memory:kept", Scope: "person", Type: "rule", Status: "adopted", Pinned: true, Content: "在预算内的一条"}},
		skipped: []Item{{ID: "memory:dropped", Scope: "person", Type: "rule", Status: "adopted", Pinned: true, Content: "因为预算被挤掉的一条"}},
	}
	chat := NewChat(client)
	chat.Memory = mem

	events := runChat(t, chat, Input{Text: "随便说点什么"})

	var payload string
	for _, ev := range events {
		if ev.Type == EventPinnedSkipped {
			payload = string(ev.Payload)
		}
	}
	if payload == "" {
		t.Fatalf("no pinned_skipped event: %+v", events)
	}
	for _, want := range []string{"memory:dropped", "因为预算被挤掉的一条"} {
		if !strings.Contains(payload, want) {
			t.Fatalf("event payload missing %q: %s", want, payload)
		}
	}
	if strings.Contains(payload, "memory:kept") {
		t.Fatalf("a row that fit was reported as skipped: %s", payload)
	}
	if msgs := client.req.Messages; !strings.Contains(msgs[0].Content, "在预算内的一条") {
		t.Fatalf("the kept row is missing from the prompt: %+v", msgs[0])
	}
}

// TestChatPinnedBeforeRecallBeforeHistory pins the documented order of the two
// memory blocks relative to history.
func TestChatPinnedBeforeRecallBeforeHistory(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}}
	mem := &fakeMemory{
		pinned: []Item{{ID: "memory:p", Scope: "person", Type: "rule", Status: "adopted", Pinned: true, Content: "常驻的一条"}},
		items:  []Item{{ID: "memory:r", Scope: "person", Type: "fact", Status: "adopted", Content: "召回的一条"}},
	}
	chat := NewChat(client)
	chat.Memory = mem

	runChat(t, chat, Input{
		Text:    "问题",
		History: []Message{{Role: "user", Content: "早"}},
	})

	msgs := client.req.Messages
	if len(msgs) != 4 {
		t.Fatalf("messages = %+v, want pinned + recall + history + user", msgs)
	}
	if !strings.Contains(msgs[0].Content, "常驻的一条") {
		t.Fatalf("message 0 is not the pinned block: %+v", msgs[0])
	}
	if !strings.Contains(msgs[1].Content, "召回的一条") {
		t.Fatalf("message 1 is not the recall block: %+v", msgs[1])
	}
	if msgs[2].Content != "早" || msgs[3].Content != "问题" {
		t.Fatalf("order = %+v", msgs)
	}
}

type errString string

func (e errString) Error() string { return string(e) }
