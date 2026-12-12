package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/llm"
)

// TestLiveToolCallAgainstGateway is the end-to-end proof that tool calling works
// through the real gateway: a registered get_time tool, a model that asks for
// it, valid arguments, the result fed back, and a final answer that uses it.
//
// It never runs as part of the normal suite: set SILPHIUM_TEST_LIVE=1.
//
//	SILPHIUM_TEST_LIVE=1 go test -run TestLiveToolCallAgainstGateway -v ./internal/core
func TestLiveToolCallAgainstGateway(t *testing.T) {
	if os.Getenv("SILPHIUM_TEST_LIVE") == "" {
		t.Skip("SILPHIUM_TEST_LIVE 未设置，跳过真实网关测试")
	}

	cfg, err := llm.FromEnv()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	recorder := &recordingClient{inner: llm.NewOpenAI(cfg)}

	now := time.Now()
	// The ref marker is what proves the answer came from the tool rather than
	// from the model's own clock: it cannot be guessed and survives rephrasing.
	nonce := fmt.Sprintf("ref-%x", now.UnixNano()%0xffffff)
	stamp := now.Format("2006-01-02 15:04:05 MST") + " " + nonce
	tool := &liveTimeTool{stamp: stamp}

	chat := NewChat(recorder)
	chat.Tools = tool

	ctx, cancel := context.WithTimeout(context.Background(), cfg.Timeout)
	defer cancel()

	events, err := chat.Run(ctx, Input{
		Text: "请调用工具查出当前时间，然后用一句话告诉我现在几点，并在句末原样附上工具返回的 ref 值。",
		History: []Message{{
			Role:    "system",
			Content: "涉及当前时间、日期的问题必须调用工具，不要凭记忆回答。",
		}},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	var (
		reply  strings.Builder
		last   Event
		callEv []Event
		resEv  []Event
		texts  int
	)
	for ev := range events {
		switch ev.Type {
		case EventTextDelta:
			texts++
			reply.WriteString(ev.Text)
		case EventToolCall, EventToolResult:
			payload := map[string]any{}
			if err := json.Unmarshal(ev.Payload, &payload); err != nil {
				t.Fatalf("payload 不是合法 JSON: %v (%s)", err, ev.Payload)
			}
			t.Logf("%s: %v", ev.Type, payload)
			if ev.Type == EventToolCall {
				callEv = append(callEv, ev)
			} else {
				resEv = append(resEv, ev)
			}
		}
		last = ev
	}
	t.Logf("最终回答: %q", reply.String())

	if len(callEv) == 0 {
		t.Fatalf("模型没有发起 tool_call（tool.call 事件 0 个）。回答: %q", reply.String())
	}
	if len(tool.executed) == 0 {
		t.Fatal("工具没有被执行")
	}
	for i, args := range tool.executed {
		t.Logf("第 %d 次工具参数: %s", i+1, args)
		if !json.Valid([]byte(args)) {
			t.Fatalf("工具参数不是合法 JSON: %q", args)
		}
	}
	if len(resEv) == 0 || tool.returned == "" {
		t.Fatal("没有 tool.result 事件或工具没有返回值")
	}

	// The tool result travelled back as a role=tool message in the next request.
	if len(recorder.requests) < 2 {
		t.Fatalf("只请求了 %d 次，工具结果没有被回灌", len(recorder.requests))
	}
	fedBack := false
	for _, msg := range recorder.requests[1].Messages {
		if msg.Role == "tool" && strings.Contains(msg.Content, tool.returned) {
			fedBack = true
			t.Logf("回灌的 tool 消息: id=%s content=%q", msg.ToolCallID, msg.Content)
		}
	}
	if !fedBack {
		t.Fatalf("第二轮请求里没有带回工具结果 %q: %+v", tool.returned, recorder.requests[1].Messages)
	}

	// The answer must be built from what the tool returned: the ref marker
	// cannot be guessed, so its presence proves the value was used.
	answer := reply.String()
	if !strings.Contains(answer, nonce) {
		t.Fatalf("回答没有用上工具返回的 ref %q: %q", nonce, answer)
	}
	if !strings.Contains(answer, now.Format("2006")) && !strings.Contains(answer, "点") {
		t.Fatalf("回答里没有时间信息 %q: %q", stamp, answer)
	}
	if !last.Ended() {
		t.Fatalf("run.end = %+v, 期望 done", last)
	}
	if texts == 0 {
		t.Fatal("没有流出任何文本")
	}
}

// TestLivePlainChatKeepsMemoryRecall checks the M2 behaviour on the unchanged
// path: with tools enabled the plain conversation still injects recalled
// memories and answers normally.
func TestLivePlainChatKeepsMemoryRecall(t *testing.T) {
	if os.Getenv("SILPHIUM_TEST_LIVE") == "" {
		t.Skip("SILPHIUM_TEST_LIVE 未设置，跳过真实网关测试")
	}

	cfg, err := llm.FromEnv()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	recorder := &recordingClient{inner: llm.NewOpenAI(cfg)}
	mem := &fakeMemory{items: []Item{{
		ID: "memory:live1", Scope: "person", Type: "fact", Status: "adopted",
		Content: "用户的猫叫旺财。", SourceTurn: "turn:live1", SourceSession: "session:live1", SourceSeq: 1,
	}}}

	chat := NewChat(recorder)
	chat.Memory = mem
	chat.Tools = &liveTimeTool{stamp: time.Now().Format("2006-01-02 15:04:05 MST")}

	ctx, cancel := context.WithTimeout(context.Background(), cfg.Timeout)
	defer cancel()

	events, err := chat.Run(ctx, Input{Text: "我的猫叫什么名字？"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	var (
		reply strings.Builder
		last  Event
	)
	for ev := range events {
		if ev.Type == EventTextDelta {
			reply.WriteString(ev.Text)
		}
		last = ev
	}
	t.Logf("最终回答: %q", reply.String())

	msgs := recorder.requests[0].Messages
	if msgs[0].Role != "system" || !strings.Contains(msgs[0].Content, "旺财") {
		t.Fatalf("召回记忆没有注入: %+v", msgs)
	}
	if !strings.Contains(reply.String(), "旺财") {
		t.Fatalf("回答没有用上召回的记忆: %q", reply.String())
	}
	if !last.Ended() {
		t.Fatalf("run.end = %+v, 期望 done", last)
	}
}

// recordingClient wraps a real client and keeps every request for assertions.
type recordingClient struct {
	inner    llm.Client
	requests []llm.Request
}

func (r *recordingClient) Stream(ctx context.Context, req llm.Request) (<-chan llm.Chunk, error) {
	r.requests = append(r.requests, req)
	return r.inner.Stream(ctx, req)
}

// liveTimeTool is a real tool: it returns the clock reading captured at start,
// so the test can look for it in the answer.
type liveTimeTool struct {
	stamp    string
	returned string
	executed []string
}

func (l *liveTimeTool) List() []Tool {
	return []Tool{{
		Name:        "get_time",
		Description: "读取当前本地时间。任何时间、日期类问题都必须调用它，不要凭记忆回答。",
		Schema:      `{"type":"object","properties":{"tz":{"type":"string","description":"IANA 时区，可省略"}}}`,
		Capability:  "read",
	}}
}

func (l *liveTimeTool) Execute(_ context.Context, name string, args json.RawMessage) (string, error) {
	l.executed = append(l.executed, string(args))
	l.returned = l.stamp
	return l.stamp, nil
}
