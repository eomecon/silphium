package core

import (
	"context"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/llm"
)

// TestSummaryTravelsAsLabeledSystemMessageBeforeHistory pins the assembly rule
// from the design: pinned, recall, digest, then the verbatim window. The label
// matters as much as the position — a digest read as an instruction makes the
// model answer the old question.
func TestSummaryTravelsAsLabeledSystemMessageBeforeHistory(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Text: "好"})
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}}
	c := NewChat(client)
	runChat(t, c, Input{
		Text:    "现在的问题",
		Summary: "## 当前任务\n旧的摘要内容",
		History: []Message{
			{Role: "user", Content: "上一句"},
			{Role: "assistant", Content: "上一个回答"},
		},
	})

	msgs := client.req.Messages
	if len(msgs) != 4 {
		t.Fatalf("message count = %d, want summary + 2 history + current: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != "system" || !strings.Contains(msgs[0].Content, "旧的摘要内容") {
		t.Fatalf("summary message = %+v", msgs[0])
	}
	if !strings.Contains(msgs[0].Content, "不是当前指令") {
		t.Fatalf("the summary is not labelled as background: %q", msgs[0].Content)
	}
	if msgs[1].Content != "上一句" || msgs[3].Content != "现在的问题" {
		t.Fatalf("order is wrong: %+v", msgs)
	}
}

// TestEmptySummarySendsNothing keeps the no-summary case exactly as it was.
func TestEmptySummarySendsNothing(t *testing.T) {
	client := &fakeClient{run: func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Text: "好"})
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}}
	runChat(t, NewChat(client), Input{Text: "问", Summary: "   "})

	for _, message := range client.req.Messages {
		if message.Role == "system" {
			t.Fatalf("empty summary produced a system message: %+v", message)
		}
	}
}
