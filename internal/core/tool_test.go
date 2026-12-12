package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/llm"
)

// scriptedClient replays a list of streams in order and records every request.
// One core run makes one request per tool round, so the index of the request is
// the round number.
type scriptedClient struct {
	scripts  []func(ctx context.Context, out chan<- llm.Chunk)
	requests []llm.Request
}

func (s *scriptedClient) Stream(ctx context.Context, req llm.Request) (<-chan llm.Chunk, error) {
	s.requests = append(s.requests, req)
	script := s.scripts[len(s.scripts)-1] // the last one repeats
	if idx := len(s.requests) - 1; idx < len(s.scripts) {
		script = s.scripts[idx]
	}
	out := make(chan llm.Chunk)
	go func() {
		defer close(out)
		script(ctx, out)
	}()
	return out, nil
}

// toolReply is a script step that asks for calls and then ends the stream.
func toolReply(calls ...llm.ToolCall) func(ctx context.Context, out chan<- llm.Chunk) {
	return func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{ToolCalls: calls})
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}
}

// textReply is a script step that streams text and ends the stream.
func textReply(text string) func(ctx context.Context, out chan<- llm.Chunk) {
	return func(ctx context.Context, out chan<- llm.Chunk) {
		sendChunk(ctx, out, llm.Chunk{Text: text})
		sendChunk(ctx, out, llm.Chunk{Done: true})
	}
}

// fakeTools serves one scripted tool and records what was asked of it.
type fakeTools struct {
	tool     Tool
	run      func(ctx context.Context, args json.RawMessage) (string, error)
	executed []string // arguments of each Execute call, in order
}

func (f *fakeTools) List() []Tool { return []Tool{f.tool} }

func (f *fakeTools) Execute(ctx context.Context, name string, args json.RawMessage) (string, error) {
	f.executed = append(f.executed, string(args))
	if f.run == nil {
		return "ok", nil
	}
	return f.run(ctx, args)
}

// timeTool is the canonical fake: it returns a fixed time and records calls.
func timeTool() *fakeTools {
	return &fakeTools{
		tool: Tool{
			Name:        "get_time",
			Description: "读取当前时间",
			Schema:      `{"type":"object","properties":{"tz":{"type":"string"}},"required":["tz"]}`,
			Capability:  "read",
		},
		run: func(context.Context, json.RawMessage) (string, error) { return "12:00", nil },
	}
}

// payloadOf decodes the JSON carried by an event.
func payloadOf(t *testing.T, ev Event) map[string]any {
	t.Helper()
	out := map[string]any{}
	if err := json.Unmarshal(ev.Payload, &out); err != nil {
		t.Fatalf("事件 %s 的 payload 不是合法 JSON: %v (%s)", ev.Type, err, ev.Payload)
	}
	return out
}

func eventsOfType(events []Event, typ EventType) []Event {
	var out []Event
	for _, ev := range events {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

// TestChatRunsToolRoundAndFeedsResultBack is the whole loop in one test: the
// model asks for a tool, the tool runs once, its result returns as a role=tool
// message, the model answers with text, and the run ends done.
func TestChatRunsToolRoundAndFeedsResultBack(t *testing.T) {
	client := &scriptedClient{scripts: []func(ctx context.Context, out chan<- llm.Chunk){
		func(ctx context.Context, out chan<- llm.Chunk) {
			sendChunk(ctx, out, llm.Chunk{Text: "我查一下。"})
			sendChunk(ctx, out, llm.Chunk{ToolCalls: []llm.ToolCall{
				{ID: "call_1", Name: "get_time", Arguments: `{"tz":"UTC"}`},
			}})
			sendChunk(ctx, out, llm.Chunk{Done: true})
		},
		textReply("现在是 12:00。"),
	}}
	tools := timeTool()
	chat := NewChat(client)
	chat.Tools = tools

	events := runChat(t, chat, Input{Text: "现在几点？"})

	if len(tools.executed) != 1 || tools.executed[0] != `{"tz":"UTC"}` {
		t.Fatalf("工具执行了 %v, 期望一次且参数完整", tools.executed)
	}

	calls := eventsOfType(events, EventToolCall)
	results := eventsOfType(events, EventToolResult)
	if len(calls) != 1 || len(results) != 1 {
		t.Fatalf("tool.call=%d tool.result=%d, 各期望 1 个: %+v", len(calls), len(results), events)
	}
	call := payloadOf(t, calls[0])
	if call["name"] != "get_time" || call["id"] != "call_1" || call["arguments"] != `{"tz":"UTC"}` {
		t.Fatalf("tool.call payload = %+v", call)
	}
	result := payloadOf(t, results[0])
	if result["ok"] != true || result["output"] != "12:00" {
		t.Fatalf("tool.result payload = %+v", result)
	}

	if len(client.requests) != 2 {
		t.Fatalf("请求了 %d 次, 期望 2 次", len(client.requests))
	}
	// The tools are advertised on both rounds.
	for i, req := range client.requests {
		if len(req.Tools) != 1 || req.Tools[0].Name != "get_time" {
			t.Fatalf("第 %d 次请求的 tools = %+v", i+1, req.Tools)
		}
		if req.Tools[0].Description != "读取当前时间" {
			t.Fatalf("第 %d 次请求缺少 description: %+v", i+1, req.Tools[0])
		}
	}
	// The second request replays the assistant call and the tool result.
	msgs := client.requests[1].Messages
	if len(msgs) != 3 {
		t.Fatalf("第二轮 messages = %+v, 期望 user + assistant + tool", msgs)
	}
	if msgs[1].Role != "assistant" || len(msgs[1].ToolCalls) != 1 || msgs[1].ToolCalls[0].ID != "call_1" {
		t.Fatalf("assistant 消息 = %+v", msgs[1])
	}
	if msgs[1].Content != "我查一下。" {
		t.Fatalf("assistant 的正文 = %q, 期望保留工具轮的文字", msgs[1].Content)
	}
	if msgs[2].Role != "tool" || msgs[2].ToolCallID != "call_1" || msgs[2].Content != "12:00" {
		t.Fatalf("tool 消息 = %+v", msgs[2])
	}

	end := lastEvent(t, events)
	if !end.Ended() {
		t.Fatalf("run.end = %+v, 期望 done", end)
	}
	// Both rounds' text reaches the transport; the final answer lands last.
	var text strings.Builder
	for _, ev := range eventsOfType(events, EventTextDelta) {
		text.WriteString(ev.Text)
	}
	if !strings.HasSuffix(text.String(), "现在是 12:00。") {
		t.Fatalf("流出的文本 = %q", text.String())
	}
}

// TestChatStopsAfterToolRoundLimit: a model that never stops calling tools must
// end failed with a code, after exactly the configured number of rounds.
func TestChatStopsAfterToolRoundLimit(t *testing.T) {
	client := &scriptedClient{scripts: []func(ctx context.Context, out chan<- llm.Chunk){
		toolReply(llm.ToolCall{ID: "call_1", Name: "get_time", Arguments: `{}`}),
	}}
	tools := timeTool()
	chat := NewChat(client)
	chat.Tools = tools
	chat.MaxToolRounds = 2

	events := runChat(t, chat, Input{Text: "现在几点？"})

	if len(tools.executed) != 2 {
		t.Fatalf("工具执行了 %d 次, 期望 2 次（轮数上限）", len(tools.executed))
	}
	if len(client.requests) != 3 {
		t.Fatalf("请求了 %d 次, 期望 3 次（第 3 次发现超限）", len(client.requests))
	}
	var sawError bool
	for _, ev := range events {
		if ev.Type == EventError && ev.Code == CodeToolRounds {
			sawError = true
		}
	}
	if !sawError {
		t.Fatalf("没有 tool_rounds_exceeded 错误事件: %+v", events)
	}
	end := lastEvent(t, events)
	if end.State != RunFailed || end.Code != CodeToolRounds {
		t.Fatalf("run.end = %+v, 期望 failed/tool_rounds_exceeded", end)
	}
	if end.Ended() {
		t.Fatal("超轮数的 run 不能算 done")
	}
}

// TestChatInvalidToolArgumentsIsNotFatal: broken JSON is reported as a failed
// tool result and handed back to the model, which may recover.
func TestChatInvalidToolArgumentsIsNotFatal(t *testing.T) {
	client := &scriptedClient{scripts: []func(ctx context.Context, out chan<- llm.Chunk){
		toolReply(llm.ToolCall{ID: "call_1", Name: "get_time", Arguments: `{"tz":`}),
		textReply("参数坏了，我直接回答。"),
	}}
	tools := timeTool()
	chat := NewChat(client)
	chat.Tools = tools

	events := runChat(t, chat, Input{Text: "现在几点？"})

	if len(tools.executed) != 0 {
		t.Fatalf("非法 JSON 不应进入工具: %v", tools.executed)
	}
	results := eventsOfType(events, EventToolResult)
	if len(results) != 1 {
		t.Fatalf("tool.result 数量 = %d: %+v", len(results), events)
	}
	result := payloadOf(t, results[0])
	if result["ok"] != false || !strings.Contains(result["output"].(string), "JSON") {
		t.Fatalf("tool.result = %+v, 期望失败并带 JSON 提示", result)
	}
	if len(client.requests) != 2 {
		t.Fatalf("请求了 %d 次, 期望继续到 2 次", len(client.requests))
	}
	// The failure is what the model sees as the tool result.
	msgs := client.requests[1].Messages
	last := msgs[len(msgs)-1]
	if last.Role != "tool" || !strings.Contains(last.Content, "工具执行失败") {
		t.Fatalf("回灌的 tool 消息 = %+v", last)
	}
	if end := lastEvent(t, events); !end.Ended() {
		t.Fatalf("run.end = %+v, 期望 done", end)
	}
}

// TestChatToolFailureIsFedBack: an error from the tool itself is a result, not
// a run failure.
func TestChatToolFailureIsFedBack(t *testing.T) {
	client := &scriptedClient{scripts: []func(ctx context.Context, out chan<- llm.Chunk){
		toolReply(llm.ToolCall{ID: "call_1", Name: "get_time", Arguments: `{}`}),
		textReply("工具挂了，我换一种说法。"),
	}}
	tools := timeTool()
	tools.run = func(context.Context, json.RawMessage) (string, error) {
		return "", errors.New("时钟服务不可用")
	}
	chat := NewChat(client)
	chat.Tools = tools

	events := runChat(t, chat, Input{Text: "现在几点？"})

	msgs := client.requests[1].Messages
	last := msgs[len(msgs)-1]
	if last.Role != "tool" || !strings.Contains(last.Content, "时钟服务不可用") {
		t.Fatalf("失败原因没有回灌: %+v", last)
	}
	results := eventsOfType(events, EventToolResult)
	result := payloadOf(t, results[0])
	if result["ok"] != false {
		t.Fatalf("tool.result = %+v, 期望 ok=false", result)
	}
	if end := lastEvent(t, events); !end.Ended() {
		t.Fatalf("工具失败不应终止整轮: %+v", end)
	}
}

// TestChatToolSchemaFallback: a tool with no usable schema is still advertised,
// with an empty object so the model can call it without arguments.
func TestChatToolSchemaFallback(t *testing.T) {
	client := &scriptedClient{scripts: []func(ctx context.Context, out chan<- llm.Chunk){
		textReply("ok"),
	}}
	tools := timeTool()
	tools.tool.Schema = ""
	chat := NewChat(client)
	chat.Tools = tools

	runChat(t, chat, Input{Text: "hi"})

	params := string(client.requests[0].Tools[0].Parameters)
	if !json.Valid([]byte(params)) || params != `{"type":"object","properties":{}}` {
		t.Fatalf("parameters = %q, 期望空对象 schema", params)
	}
}
