package protocol

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func mustJSON(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return m
}

func decodeBody(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("decode %q: %v", b, err)
	}
	return m
}

func TestConvertRequestAnthropicToOpenAI(t *testing.T) {
	raw := map[string]any{
		"model":      "silphium",
		"max_tokens": 1024,
		"stream":     true,
		"system":     []any{map[string]any{"type": "text", "text": "be brief"}},
		"tools": []any{map[string]any{
			"name":        "read_file",
			"description": "read a file",
			"input_schema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"path": map[string]any{"type": "string"}},
				"required":   []any{"path"},
			},
		}},
		"tool_choice": map[string]any{"type": "tool", "name": "read_file"},
		"messages": []any{
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "text", "text": "hello"},
			}},
			map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "thinking", "thinking": "pondering", "signature": "sig"},
				map[string]any{"type": "text", "text": "calling"},
				map[string]any{"type": "tool_use", "id": "toolu_1", "name": "read_file", "input": map[string]any{"path": "a.txt"}},
			}},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": "file body", "is_error": true},
				map[string]any{"type": "text", "text": "continue"},
			}},
		},
	}
	got, err := ConvertRequest(Anthropic, OpenAI, raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if got["model"] != "silphium" || got["max_tokens"] != 1024 || got["stream"] != true {
		t.Fatalf("unexpected basics: %+v", got)
	}
	opts, _ := got["stream_options"].(map[string]any)
	if opts == nil || opts["include_usage"] != true {
		t.Fatalf("missing include_usage: %+v", got)
	}
	msgs, _ := got["messages"].([]any)
	if len(msgs) != 5 {
		t.Fatalf("want 5 messages, got %d: %+v", len(msgs), msgs)
	}
	if m := msgs[0].(map[string]any); m["role"] != "system" || m["content"] != "be brief" {
		t.Fatalf("system msg mismatch: %+v", m)
	}
	if m := msgs[1].(map[string]any); m["role"] != "user" || m["content"] != "hello" {
		t.Fatalf("user msg mismatch: %+v", m)
	}
	assistant := msgs[2].(map[string]any)
	if assistant["role"] != "assistant" || assistant["content"] != "calling" {
		t.Fatalf("assistant mismatch: %+v", assistant)
	}
	if assistant["reasoning_content"] != "pondering" {
		t.Fatalf("missing reasoning: %+v", assistant)
	}
	tcs, _ := assistant["tool_calls"].([]any)
	if len(tcs) != 1 {
		t.Fatalf("missing tool_calls: %+v", assistant)
	}
	tc := tcs[0].(map[string]any)
	fn := tc["function"].(map[string]any)
	if tc["id"] != "toolu_1" || tc["type"] != "function" || fn["name"] != "read_file" || !strings.Contains(fn["arguments"].(string), "a.txt") {
		t.Fatalf("tool call mismatch: %+v", tc)
	}
	toolMsg := msgs[3].(map[string]any)
	if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != "toolu_1" || !strings.HasPrefix(toolMsg["content"].(string), "[tool error] ") || !strings.Contains(toolMsg["content"].(string), "file body") {
		t.Fatalf("tool msg mismatch: %+v", toolMsg)
	}
	if m := msgs[4].(map[string]any); m["role"] != "user" || m["content"] != "continue" {
		t.Fatalf("follow-up user msg mismatch: %+v", m)
	}
	tools, _ := got["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools mismatch: %+v", got["tools"])
	}
	tool := tools[0].(map[string]any)
	fn = tool["function"].(map[string]any)
	if tool["type"] != "function" || fn["name"] != "read_file" {
		t.Fatalf("tool schema mismatch: %+v", tool)
	}
	choice, _ := got["tool_choice"].(map[string]any)
	if choice["type"] != "function" || choice["function"].(map[string]any)["name"] != "read_file" {
		t.Fatalf("tool_choice mismatch: %+v", got["tool_choice"])
	}
}

func TestConvertRequestOpenAIToAnthropic(t *testing.T) {
	raw := map[string]any{
		"model": "silphium",
		"messages": []any{
			map[string]any{"role": "system", "content": "sys"},
			map[string]any{"role": "user", "content": "hi"},
			map[string]any{"role": "assistant", "content": "calling", "tool_calls": []any{
				map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "ls", "arguments": "{\"dir\":\".\"}"}},
			}},
			map[string]any{"role": "tool", "tool_call_id": "call_1", "content": "out", "is_error": true},
		},
		"tools": []any{map[string]any{"type": "function", "function": map[string]any{
			"name":        "ls",
			"description": "list",
			"parameters":  map[string]any{"type": "object"},
		}}},
		"tool_choice": map[string]any{"type": "function", "function": map[string]any{"name": "ls"}},
	}
	got, err := ConvertRequest(OpenAI, Anthropic, raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if got["system"] != "sys" {
		t.Fatalf("system mismatch: %+v", got)
	}
	msgs, _ := got["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("want 3 messages, got %d: %+v", len(msgs), msgs)
	}
	assistant := msgs[1].(map[string]any)
	blocks := assistant["content"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("assistant blocks: %+v", blocks)
	}
	if blocks[0].(map[string]any)["type"] != "text" || blocks[1].(map[string]any)["type"] != "tool_use" {
		t.Fatalf("assistant block order: %+v", blocks)
	}
	tu := blocks[1].(map[string]any)
	// The converter preserves tool_use semantics while adapting field names.
	if tu["name"] != "ls" || tu["id"] != "call_1" {
		t.Fatalf("tool_use mismatch: %+v", tu)
	}
	user := msgs[2].(map[string]any)
	ubs := user["content"].([]any)
	if len(ubs) != 1 || ubs[0].(map[string]any)["type"] != "tool_result" {
		t.Fatalf("tool_result mismatch: %+v", ubs)
	}
	tr := ubs[0].(map[string]any)
	if tr["tool_use_id"] != "call_1" || !strings.Contains(tr["content"].(string), "out") {
		t.Fatalf("tool_result fields: %+v", tr)
	}
	tools, _ := got["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools: %+v", got["tools"])
	}
	tool := tools[0].(map[string]any)
	if tool["name"] != "ls" || tool["input_schema"] == nil {
		t.Fatalf("tool schema mismatch: %+v", tool)
	}
	choice, _ := got["tool_choice"].(map[string]any)
	if choice["type"] != "tool" || choice["name"] != "ls" {
		t.Fatalf("tool_choice mismatch: %+v", got["tool_choice"])
	}
}

func TestConvertRequestResponsesToOpenAI(t *testing.T) {
	raw := map[string]any{
		"model":        "silphium",
		"instructions": "sys",
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "hi"}}},
			map[string]any{"type": "function_call", "call_id": "call_1", "name": "ls", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "call_1", "output": "out"},
		},
		"tools": []any{map[string]any{
			"type":        "function",
			"name":        "ls",
			"description": "list",
			"parameters":  map[string]any{"type": "object"},
		}},
	}
	got, err := ConvertRequest(Responses, OpenAI, raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	msgs, _ := got["messages"].([]any)
	if len(msgs) != 4 {
		t.Fatalf("want 4 messages, got %d: %+v", len(msgs), msgs)
	}
	if msgs[0].(map[string]any)["role"] != "system" || msgs[0].(map[string]any)["content"] != "sys" {
		t.Fatalf("system mismatch: %+v", msgs[0])
	}
	if msgs[1].(map[string]any)["content"] != "hi" {
		t.Fatalf("user mismatch: %+v", msgs[1])
	}
	assistant := msgs[2].(map[string]any)
	tcs, _ := assistant["tool_calls"].([]any)
	if len(tcs) != 1 || tcs[0].(map[string]any)["id"] != "call_1" {
		t.Fatalf("assistant tool_calls mismatch: %+v", assistant)
	}
	toolMsg := msgs[3].(map[string]any)
	if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != "call_1" || toolMsg["content"] != "out" {
		t.Fatalf("tool msg mismatch: %+v", toolMsg)
	}
	tools, _ := got["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["function"].(map[string]any)["name"] != "ls" {
		t.Fatalf("tools mismatch: %+v", got["tools"])
	}
}

func TestConvertResponseOpenAIToAnthropic(t *testing.T) {
	body := []byte(`{
		"id":"chatcmpl-1",
		"model":"deepseek",
		"choices":[{"index":0,"message":{
			"role":"assistant",
			"reasoning_content":"think",
			"content":"hello",
			"tool_calls":[{"id":"call_1","type":"function","function":{"name":"ls","arguments":"{\"a\":1}"}}]
		},"finish_reason":"tool_calls"}],
		"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110,"prompt_tokens_details":{"cached_tokens":20}}
	}`)
	out, err := ConvertResponse(Anthropic, OpenAI, body)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	got := decodeBody(t, out)
	if got["type"] != "message" || got["role"] != "assistant" || got["model"] != "deepseek" || got["stop_reason"] != "tool_use" {
		t.Fatalf("response mismatch: %+v", got)
	}
	content, _ := got["content"].([]any)
	if len(content) != 3 {
		t.Fatalf("content blocks: %+v", content)
	}
	thinking := content[0].(map[string]any)
	if thinking["type"] != "thinking" || thinking["thinking"] != "think" {
		t.Fatalf("thinking mismatch: %+v", thinking)
	}
	text := content[1].(map[string]any)
	if text["type"] != "text" || text["text"] != "hello" {
		t.Fatalf("text mismatch: %+v", text)
	}
	tool := content[2].(map[string]any)
	if tool["type"] != "tool_use" || tool["id"] != "call_1" || tool["name"] != "ls" {
		t.Fatalf("tool mismatch: %+v", tool)
	}
	if inp := tool["input"].(map[string]any); inp["a"] != float64(1) {
		t.Fatalf("tool input mismatch: %+v", inp)
	}
	usage := got["usage"].(map[string]any)
	if usage["input_tokens"] != float64(80) || usage["output_tokens"] != float64(10) || usage["cache_read_input_tokens"] != float64(20) || usage["cache_creation_input_tokens"] != float64(0) {
		t.Fatalf("usage mismatch: %+v", usage)
	}
}

func TestConvertResponseAnthropicToOpenAI(t *testing.T) {
	body := []byte(`{
		"id":"msg_1",
		"model":"claude",
		"role":"assistant",
		"content":[
			{"type":"thinking","thinking":"hmm","signature":"sig"},
			{"type":"text","text":"hi"},
			{"type":"tool_use","id":"toolu_1","name":"ls","input":{"dir":"."}}
		],
		"stop_reason":"tool_use",
		"usage":{"input_tokens":30,"output_tokens":7,"cache_read_input_tokens":5,"cache_creation_input_tokens":2}
	}`)
	out, err := ConvertResponse(OpenAI, Anthropic, body)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	got := decodeBody(t, out)
	if got["object"] != "chat.completion" || got["model"] != "claude" {
		t.Fatalf("response mismatch: %+v", got)
	}
	choices := got["choices"].([]any)
	choice := choices[0].(map[string]any)
	if choice["finish_reason"] != "tool_calls" {
		t.Fatalf("finish mismatch: %+v", choice)
	}
	msg := choice["message"].(map[string]any)
	if msg["role"] != "assistant" || msg["content"] != "hi" || msg["reasoning_content"] != "hmm" {
		t.Fatalf("message mismatch: %+v", msg)
	}
	tcs, _ := msg["tool_calls"].([]any)
	if len(tcs) != 1 {
		t.Fatalf("tool_calls: %+v", msg)
	}
	tc := tcs[0].(map[string]any)
	if tc["id"] != "toolu_1" || tc["function"].(map[string]any)["name"] != "ls" {
		t.Fatalf("tool call mismatch: %+v", tc)
	}
	usage := got["usage"].(map[string]any)
	if usage["prompt_tokens"] != float64(37) || usage["completion_tokens"] != float64(7) || usage["total_tokens"] != float64(44) {
		t.Fatalf("usage mismatch: %+v", usage)
	}
	details, _ := usage["prompt_tokens_details"].(map[string]any)
	if details == nil || details["cached_tokens"] != float64(5) {
		t.Fatalf("cached usage mismatch: %+v", usage)
	}
}

func TestConvertResponseBuiltResponsesObject(t *testing.T) {
	var decoded Response
	decoded.ID = "msg_1"
	decoded.Model = "deepseek"
	decoded.Content = "hi"
	decoded.Reasoning = "hmm"
	decoded.Finish = "tool_calls"
	decoded.ToolCalls = []ToolCall{{ID: "call_1", Name: "ls", Arguments: "{}"}}
	decoded.Usage = Usage{PromptTokens: 10, CompletionTokens: 4, TotalTokens: 14}
	out, err := EncodeResponse(Responses, &decoded, "deepseek")
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	got := decodeBody(t, out)
	if got["object"] != "response" || got["status"] != "completed" || got["model"] != "deepseek" {
		t.Fatalf("responses mismatch: %+v", got)
	}
	output := got["output"].([]any)
	if len(output) != 3 {
		t.Fatalf("output: %+v", output)
	}
	reasoning := output[0].(map[string]any)
	if reasoning["type"] != "reasoning" || reasoning["status"] != "completed" {
		t.Fatalf("reasoning item: %+v", reasoning)
	}
	content := reasoning["content"].([]any)
	if len(content) != 1 || content[0].(map[string]any)["type"] != "reasoning_text" || content[0].(map[string]any)["text"] != "hmm" {
		t.Fatalf("reasoning content: %+v", reasoning["content"])
	}
	msg := output[1].(map[string]any)
	if msg["type"] != "message" {
		t.Fatalf("message item: %+v", msg)
	}
	fc := output[2].(map[string]any)
	if fc["type"] != "function_call" || fc["call_id"] != "call_1" || fc["name"] != "ls" {
		t.Fatalf("function_call item: %+v", fc)
	}
	usage := got["usage"].(map[string]any)
	if usage["input_tokens"] != float64(10) || usage["output_tokens"] != float64(4) {
		t.Fatalf("usage: %+v", usage)
	}
}

func TestConvertError(t *testing.T) {
	anthropicErr := ConvertError(Anthropic, http.StatusBadRequest, []byte(`{"error":{"message":"bad model","type":"invalid_request_error"}}`))
	got := decodeBody(t, anthropicErr)
	if got["type"] != "error" || got["error"].(map[string]any)["message"] != "bad model" {
		t.Fatalf("anthropic error: %+v", got)
	}
	if got["error"].(map[string]any)["type"] != "invalid_request_error" {
		t.Fatalf("anthropic error type: %+v", got)
	}

	openaiErr := ConvertError(OpenAI, http.StatusTooManyRequests, []byte(`{"error":{"message":"slow down","type":"rate_limit_error","code":"rate_limit"}}`))
	got = decodeBody(t, openaiErr)
	if got["error"].(map[string]any)["message"] != "slow down" {
		t.Fatalf("openai error: %+v", got)
	}

	plainErr := ConvertError(Anthropic, http.StatusBadGateway, []byte("upstream down"))
	got = decodeBody(t, plainErr)
	if got["type"] != "error" || got["error"].(map[string]any)["message"] != "upstream down" {
		t.Fatalf("plain error conversion: %+v", got)
	}
}

func TestAnthropicStreamToOpenAIWriter(t *testing.T) {
	upstreamSSE := strings.Join([]string{
		"event: message_start",
		`data: {"type":"message_start","message":{"id":"msg_1","model":"claude","usage":{"input_tokens":10,"cache_read_input_tokens":5,"output_tokens":1}}}`,
		"",
		"event: content_block_start",
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		"",
		"event: content_block_delta",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`,
		"",
		"event: content_block_stop",
		`data: {"type":"content_block_stop","index":0}`,
		"",
		"event: content_block_start",
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_1","name":"read","input":{}}}`,
		"",
		"event: content_block_delta",
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`,
		"",
		"event: content_block_delta",
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"a\"}"}}`,
		"",
		"event: content_block_stop",
		`data: {"type":"content_block_stop","index":1}`,
		"",
		"event: message_delta",
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":7}}`,
		"",
		"event: message_stop",
		`data: {"type":"message_stop"}`,
		"",
	}, "\n")

	rec := httptest.NewRecorder()
	writer, err := NewStreamWriter(OpenAI, rec, "silphium")
	if err != nil {
		t.Fatalf("writer: %v", err)
	}
	result, err := ParseStream(Anthropic, strings.NewReader(upstreamSSE), writer.Write)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	writer.SetMeta(result.ID, result.Model)
	if err := writer.Finish(result.FinishReason, result.Usage); err != nil {
		t.Fatalf("finish: %v", err)
	}

	events := parseSSEData(t, rec.Body.String())
	if len(events) < 5 {
		t.Fatalf("too few events: %d\n%s", len(events), rec.Body.String())
	}
	first := events[0]
	if first["id"] != "msg_1" || first["model"] != "claude" {
		t.Fatalf("meta mismatch: %+v", first)
	}
	firstChoice := first["choices"].([]any)[0].(map[string]any)
	if firstChoice["delta"].(map[string]any)["role"] != "assistant" {
		t.Fatalf("missing role: %+v", first)
	}
	sawText, sawTool := false, false
	for _, ev := range events {
		choices, _ := ev["choices"].([]any)
		if len(choices) == 0 {
			continue
		}
		ch := choices[0].(map[string]any)
		delta := ch["delta"].(map[string]any)
		if delta["content"] == "hi" {
			sawText = true
		}
		if tcs, ok := delta["tool_calls"].([]any); ok && len(tcs) == 1 {
			tc := tcs[0].(map[string]any)
			if tc["index"] != float64(0) {
				t.Fatalf("tool index should be remapped to 0, got %+v", tc)
			}
			if tc["id"] == "toolu_1" && tc["function"].(map[string]any)["name"] == "read" {
				sawTool = true
			}
		}
	}
	if !sawText || !sawTool {
		t.Fatalf("text=%v tool=%v response:\n%s", sawText, sawTool, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"finish_reason":"tool_calls"`) {
		t.Fatalf("missing tool_calls finish:\n%s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"prompt_tokens":15`) || !strings.Contains(rec.Body.String(), `"completion_tokens":7`) {
		t.Fatalf("missing usage:\n%s", rec.Body.String())
	}
	if !strings.HasSuffix(strings.TrimSpace(rec.Body.String()), "data: [DONE]") {
		t.Fatalf("missing DONE:\n%s", rec.Body.String())
	}
	if result.FinishReason != "tool_calls" {
		t.Fatalf("finish reason: %q", result.FinishReason)
	}
	if result.Usage == nil || result.Usage.PromptTokens != 15 || result.Usage.CompletionTokens != 7 || result.Usage.CachedTokens != 5 {
		t.Fatalf("result usage: %+v", result.Usage)
	}
}

func TestOpenAIStreamToAnthropicWriter(t *testing.T) {
	upstreamSSE := strings.Join([]string{
		`data: {"id":"chatcmpl-1","model":"deepseek","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl-1","model":"deepseek","choices":[{"index":0,"delta":{"reasoning_content":"think"},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl-1","model":"deepseek","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl-1","model":"deepseek","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read","arguments":""}}]},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl-1","model":"deepseek","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\"a\"}"}}]},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl-1","model":"deepseek","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		"",
		`data: {"id":"chatcmpl-1","model":"deepseek","choices":[],"usage":{"prompt_tokens":20,"completion_tokens":5,"total_tokens":25,"prompt_tokens_details":{"cached_tokens":4}}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")

	rec := httptest.NewRecorder()
	writer, err := NewStreamWriter(Anthropic, rec, "silphium")
	if err != nil {
		t.Fatalf("writer: %v", err)
	}
	result, err := ParseStream(OpenAI, strings.NewReader(upstreamSSE), writer.Write)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	writer.SetMeta(result.ID, result.Model)
	if err := writer.Finish(result.FinishReason, result.Usage); err != nil {
		t.Fatalf("finish: %v", err)
	}

	events := parseAnthropicSSE(t, rec.Body.String())
	byType := map[string][]map[string]any{}
	for _, ev := range events {
		typ, _ := ev.data["type"].(string)
		byType[typ] = append(byType[typ], ev.data)
	}
	if len(byType["message_start"]) != 1 {
		t.Fatalf("message_start missing:\n%s", rec.Body.String())
	}
	msg := byType["message_start"][0]["message"].(map[string]any)
	if msg["id"] != "chatcmpl-1" || msg["model"] != "deepseek" {
		t.Fatalf("message meta: %+v", msg)
	}
	starts := byType["content_block_start"]
	if len(starts) != 3 {
		t.Fatalf("want thinking,text,tool starts, got %d:\n%s", len(starts), rec.Body.String())
	}
	if starts[0]["content_block"].(map[string]any)["type"] != "thinking" {
		t.Fatalf("first block: %+v", starts[0])
	}
	if starts[1]["content_block"].(map[string]any)["type"] != "text" {
		t.Fatalf("second block: %+v", starts[1])
	}
	toolBlock := starts[2]["content_block"].(map[string]any)
	if toolBlock["type"] != "tool_use" || toolBlock["id"] != "call_1" || toolBlock["name"] != "read" {
		t.Fatalf("tool block: %+v", toolBlock)
	}
	// Every start must be closed before message_delta.
	if gotStops := len(byType["content_block_stop"]); gotStops != 3 {
		t.Fatalf("want 3 stops, got %d:\n%s", gotStops, rec.Body.String())
	}
	md := byType["message_delta"][0]
	delta := md["delta"].(map[string]any)
	if delta["stop_reason"] != "tool_use" {
		t.Fatalf("stop_reason mismatch: %+v", md)
	}
	usage := md["usage"].(map[string]any)
	if usage["input_tokens"] != float64(16) || usage["output_tokens"] != float64(5) || usage["cache_read_input_tokens"] != float64(4) {
		t.Fatalf("usage mismatch: %+v", usage)
	}
	if len(byType["message_stop"]) != 1 {
		t.Fatalf("message_stop missing:\n%s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "event: error") {
		t.Fatalf("unexpected error event:\n%s", rec.Body.String())
	}
}

func TestOpenAIStreamEmbeddedError(t *testing.T) {
	upstreamSSE := "data: {\"error\":{\"message\":\"quota exceeded\",\"type\":\"insufficient_quota\"}}\n\n"
	rec := httptest.NewRecorder()
	writer, err := NewStreamWriter(Anthropic, rec, "silphium")
	if err != nil {
		t.Fatalf("writer: %v", err)
	}
	_, err = ParseStream(OpenAI, strings.NewReader(upstreamSSE), writer.Write)
	if err == nil || !strings.Contains(err.Error(), "quota exceeded") {
		t.Fatalf("want embedded error, got %v", err)
	}
}

func TestConvertRequestOpenAIToAnthropicUnsignedThinking(t *testing.T) {
	raw := map[string]any{
		"model": "deepseek-v4-pro",
		"messages": []any{
			map[string]any{
				"role":              "assistant",
				"content":           "",
				"reasoning_content": "plan",
				"tool_calls": []any{
					map[string]any{"id": "call_1", "type": "function", "function": map[string]any{"name": "ls", "arguments": "{}"}},
				},
			},
			map[string]any{"role": "tool", "tool_call_id": "call_1", "content": "ok"},
		},
	}
	got, err := ConvertRequest(OpenAI, Anthropic, raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	msgs := got["messages"].([]any)
	assistant := msgs[0].(map[string]any)
	blocks := assistant["content"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("blocks: %+v", blocks)
	}
	thinking := blocks[0].(map[string]any)
	if thinking["type"] != "thinking" || thinking["thinking"] != "plan" {
		t.Fatalf("thinking block: %+v", thinking)
	}
	if _, ok := thinking["signature"]; ok {
		t.Fatalf("unsigned thinking should omit signature: %+v", thinking)
	}
	if blocks[1].(map[string]any)["type"] != "tool_use" {
		t.Fatalf("tool_use block: %+v", blocks[1])
	}
}

func TestConvertRequestResponsesReasoningInput(t *testing.T) {
	raw := map[string]any{
		"model": "deepseek-v4-pro",
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "hi"},
			map[string]any{"type": "reasoning", "content": []any{
				map[string]any{"type": "reasoning_text", "text": "think"},
			}},
			map[string]any{"type": "message", "role": "assistant", "content": "calling"},
			map[string]any{"type": "reasoning", "summary": []any{
				map[string]any{"type": "summary_text", "text": "more"},
			}},
			map[string]any{"type": "function_call", "call_id": "call_1", "name": "ls", "arguments": "{}"},
		},
	}
	got, err := ConvertRequest(Responses, OpenAI, raw)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	msgs := got["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("want 3 messages, got %d: %+v", len(msgs), msgs)
	}
	assistant := msgs[1].(map[string]any)
	if assistant["reasoning_content"] != "think" {
		t.Fatalf("assistant reasoning: %+v", assistant)
	}
	callMsg := msgs[2].(map[string]any)
	if callMsg["reasoning_content"] != "more" {
		t.Fatalf("function_call reasoning: %+v", callMsg)
	}
}

func TestDeepSeekUsageCacheFields(t *testing.T) {
	body := []byte(`{
		"id":"chatcmpl-1",
		"model":"deepseek-v4-pro",
		"choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],
		"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110,"prompt_cache_hit_tokens":60,"prompt_cache_miss_tokens":40}
	}`)
	anthOut, err := ConvertResponse(Anthropic, OpenAI, body)
	if err != nil {
		t.Fatalf("convert anthropic: %v", err)
	}
	anth := decodeBody(t, anthOut)
	usage := anth["usage"].(map[string]any)
	if usage["input_tokens"] != float64(40) || usage["cache_read_input_tokens"] != float64(60) {
		t.Fatalf("anthropic usage: %+v", usage)
	}
	respOut, err := ConvertResponse(Responses, OpenAI, body)
	if err != nil {
		t.Fatalf("convert responses: %v", err)
	}
	resp := decodeBody(t, respOut)
	rusage := resp["usage"].(map[string]any)
	details, _ := rusage["input_tokens_details"].(map[string]any)
	if rusage["input_tokens"] != float64(100) || details == nil || details["cached_tokens"] != float64(60) {
		t.Fatalf("responses usage: %+v", rusage)
	}
}

func TestResponsesStreamWriterReasoning(t *testing.T) {
	rec := httptest.NewRecorder()
	writer, err := NewStreamWriter(Responses, rec, "deepseek-v4-pro")
	if err != nil {
		t.Fatalf("writer: %v", err)
	}
	if err := writer.Write(Chunk{ID: "chatcmpl-1", Model: "deepseek-v4-pro", Reasoning: "step "}); err != nil {
		t.Fatalf("write reasoning 1: %v", err)
	}
	if err := writer.Write(Chunk{Reasoning: "two"}); err != nil {
		t.Fatalf("write reasoning 2: %v", err)
	}
	if err := writer.Write(Chunk{Content: "answer"}); err != nil {
		t.Fatalf("write content: %v", err)
	}
	if err := writer.Finish("stop", &Usage{PromptTokens: 10, CompletionTokens: 4, TotalTokens: 14}); err != nil {
		t.Fatalf("finish: %v", err)
	}
	events := parseSSEDataWithEvents(t, rec.Body.String())
	var types []string
	for _, ev := range events {
		types = append(types, ev.event)
		if strings.Contains(rec.Body.String(), "[DONE]") {
			t.Fatal("responses stream must not emit [DONE]")
		}
	}
	expected := []string{
		"response.created", "response.in_progress",
		"response.output_item.added", "response.content_part.added", "response.reasoning_text.delta",
		"response.reasoning_text.delta", "response.reasoning_text.done", "response.content_part.done",
		"response.output_item.done", "response.output_item.added", "response.content_part.added",
		"response.output_text.delta", "response.output_text.done", "response.content_part.done",
		"response.output_item.done", "response.completed",
	}
	if len(types) != len(expected) {
		t.Fatalf("event types = %v, want %v", types, expected)
	}
	for i := range expected {
		if types[i] != expected[i] {
			t.Fatalf("event[%d] = %q, want %q (all=%v)", i, types[i], expected[i], types)
		}
	}
	var completed map[string]any
	for _, ev := range events {
		if ev.event == "response.completed" {
			completed = ev.data
		}
	}
	resp := completed["response"].(map[string]any)
	output := resp["output"].([]any)
	if len(output) != 2 {
		t.Fatalf("output: %+v", output)
	}
	reasoning := output[0].(map[string]any)
	if reasoning["type"] != "reasoning" {
		t.Fatalf("output[0]: %+v", reasoning)
	}
	content := reasoning["content"].([]any)
	if len(content) != 1 || content[0].(map[string]any)["text"] != "step two" {
		t.Fatalf("reasoning content: %+v", reasoning["content"])
	}
	if output[1].(map[string]any)["type"] != "message" {
		t.Fatalf("output[1]: %+v", output[1])
	}
}

func TestResponsesStreamWriterOrdering(t *testing.T) {
	rec := httptest.NewRecorder()
	writer, err := NewStreamWriter(Responses, rec, "deepseek")
	if err != nil {
		t.Fatalf("writer: %v", err)
	}
	if err := writer.Write(Chunk{ID: "chatcmpl-1", Model: "deepseek", ToolCalls: []ToolCallDelta{{
		Index: 0, ID: "call_1", Type: "function", Name: "ls", Arguments: "{}",
	}}}); err != nil {
		t.Fatalf("write tool: %v", err)
	}
	if err := writer.Write(Chunk{Content: "after"}); err != nil {
		t.Fatalf("write text: %v", err)
	}
	if err := writer.Finish("tool_calls", &Usage{PromptTokens: 10, CompletionTokens: 4, TotalTokens: 14}); err != nil {
		t.Fatalf("finish: %v", err)
	}
	events := parseSSEDataWithEvents(t, rec.Body.String())
	var types []string
	for _, ev := range events {
		types = append(types, ev.event)
	}
	if len(types) < 10 || types[0] != "response.created" || types[len(types)-1] != "response.completed" {
		t.Fatalf("unexpected event sequence: %v", types)
	}
	completed := events[len(events)-1].data
	output := completed["response"].(map[string]any)["output"].([]any)
	if len(output) != 2 {
		t.Fatalf("output items: %+v", output)
	}
	if output[0].(map[string]any)["type"] != "function_call" || output[1].(map[string]any)["type"] != "message" {
		t.Fatalf("output order should follow output_index: %+v", output)
	}
}

type sseData struct {
	event string
	data  map[string]any
}

func parseSSEDataWithEvents(t *testing.T, body string) []sseData {
	t.Helper()
	var out []sseData
	var event string
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "event: ") {
			event = strings.TrimPrefix(line, "event: ")
		}
		if strings.HasPrefix(line, "data: ") {
			payload := strings.TrimPrefix(line, "data: ")
			if payload == "[DONE]" {
				continue
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(payload), &m); err != nil {
				t.Fatalf("bad sse payload %q: %v", payload, err)
			}
			out = append(out, sseData{event: event, data: m})
		}
	}
	return out
}

func parseSSEData(t *testing.T, body string) []map[string]any {
	t.Helper()
	events := parseSSEDataWithEvents(t, body)
	out := make([]map[string]any, 0, len(events))
	for _, ev := range events {
		out = append(out, ev.data)
	}
	return out
}

func parseAnthropicSSE(t *testing.T, body string) []sseData {
	t.Helper()
	return parseSSEDataWithEvents(t, body)
}
