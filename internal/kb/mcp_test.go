package kb

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/driver"
)

type fakeCaller struct {
	tool   string
	actor  driver.Actor
	args   map[string]any
	result any
	err    error
}

func (f *fakeCaller) Call(_ context.Context, tool string, actor driver.Actor, args map[string]any) (any, error) {
	f.tool = tool
	f.actor = actor
	f.args = args
	return f.result, f.err
}

func runMCPLines(t *testing.T, caller ToolCaller, actor driver.Actor, lines []string) []map[string]any {
	t.Helper()
	out := &strings.Builder{}
	in := strings.NewReader(strings.Join(lines, "\n") + "\n")
	if err := ServeStdio(context.Background(), caller, in, out, actor); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}
	var responses []map[string]any
	scanner := bufio.NewScanner(strings.NewReader(out.String()))
	for scanner.Scan() {
		line := scanner.Text()
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("stdout line is not JSON: %q: %v", line, err)
		}
		if msg["jsonrpc"] != "2.0" {
			t.Fatalf("jsonrpc = %v, want 2.0", msg["jsonrpc"])
		}
		responses = append(responses, msg)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan output: %v", err)
	}
	return responses
}

func TestMCPToolsListAdvertisesMemorySearchAlias(t *testing.T) {
	caller := &fakeCaller{result: map[string]any{"items": []string{}}}
	actor := driver.Actor{SessionID: "session:s1", TurnID: "turn:t1"}
	responses := runMCPLines(t, caller, actor, []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"memory_search","arguments":{"query":"go"}}}`,
	})
	if len(responses) != 3 {
		t.Fatalf("got %d responses, want 3", len(responses))
	}
	instructions := responses[0]["result"].(map[string]any)["instructions"].(string)
	if !strings.Contains(instructions, "memory_search") || !strings.Contains(instructions, "kb_search") {
		t.Fatalf("initialize instructions do not document memory_search alias: %q", instructions)
	}
	// memory_search is a stable alias of kb_search; never drop it from tools/list.
	tools := responses[1]["result"].(map[string]any)["tools"].([]any)
	found := false
	for _, raw := range tools {
		if raw.(map[string]any)["name"] == "memory_search" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("tools/list is missing the memory_search alias (stable host-compatibility alias, do not remove)")
	}
	if caller.tool != "memory_search" || caller.args["query"] != "go" {
		t.Fatalf("alias call = tool %q args %v", caller.tool, caller.args)
	}
}

func TestServeStdioProtocol(t *testing.T) {
	caller := &fakeCaller{result: map[string]any{"items": []string{"memory:a"}}}
	actor := driver.Actor{SessionID: "session:s1", TurnID: "turn:t1"}
	responses := runMCPLines(t, caller, actor, []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":"p1","method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"kb_search","arguments":{"query":"go"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"nope"}`,
		`{not json`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{}}`,
	})
	if len(responses) != 7 {
		t.Fatalf("got %d responses, want 7 (notification must not respond)", len(responses))
	}

	init := responses[0]
	if init["id"] != float64(1) {
		t.Fatalf("init id = %v", init["id"])
	}
	result := init["result"].(map[string]any)
	if result["protocolVersion"] != "2025-06-18" {
		t.Fatalf("protocolVersion = %v", result["protocolVersion"])
	}
	info := result["serverInfo"].(map[string]any)
	if info["name"] != "silphium-kb" {
		t.Fatalf("serverInfo = %v", info)
	}
	caps := result["capabilities"].(map[string]any)
	if _, ok := caps["tools"]; !ok {
		t.Fatalf("capabilities missing tools: %v", caps)
	}

	if responses[1]["id"] != "p1" {
		t.Fatalf("ping id = %v", responses[1]["id"])
	}
	if got := responses[1]["result"].(map[string]any); len(got) != 0 {
		t.Fatalf("ping result = %v", got)
	}

	list := responses[2]["result"].(map[string]any)
	tools := list["tools"].([]any)
	if len(tools) != 31 {
		t.Fatalf("tools/list = %d tools, want 31", len(tools))
	}
	if tools[0].(map[string]any)["name"] != "kb_search" {
		t.Fatalf("first tool = %v", tools[0])
	}

	call := responses[3]["result"].(map[string]any)
	if call["isError"] != false {
		t.Fatalf("tools/call isError = %v", call["isError"])
	}
	content := call["content"].([]any)[0].(map[string]any)
	if content["type"] != "text" {
		t.Fatalf("content type = %v", content["type"])
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(content["text"].(string)), &payload); err != nil {
		t.Fatalf("tool text not JSON: %v", err)
	}
	if len(payload["items"].([]any)) != 1 {
		t.Fatalf("payload = %v", payload)
	}
	if caller.tool != "kb_search" || caller.actor != actor || caller.args["query"] != "go" {
		t.Fatalf("caller saw tool=%q actor=%+v args=%v", caller.tool, caller.actor, caller.args)
	}

	unknown := responses[4]["error"].(map[string]any)
	if unknown["code"] != float64(mcpCodeMethodNotFound) {
		t.Fatalf("unknown method error = %v", unknown)
	}

	parseErr := responses[5]["error"].(map[string]any)
	if parseErr["code"] != float64(mcpCodeParse) {
		t.Fatalf("parse error = %v", parseErr)
	}
	if responses[5]["id"] != nil {
		t.Fatalf("parse error id = %v, want null", responses[5]["id"])
	}

	missing := responses[6]["error"].(map[string]any)
	if missing["code"] != float64(mcpCodeInvalidParams) {
		t.Fatalf("missing tool name error = %v", missing)
	}
}

func TestServeStdioToolErrorResult(t *testing.T) {
	caller := &fakeCaller{err: errors.New("缺少 reason")}
	responses := runMCPLines(t, caller, driver.Actor{}, []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kb_adopt","arguments":{"id":"memory:a"}}}`,
	})
	if len(responses) != 1 {
		t.Fatalf("got %d responses", len(responses))
	}
	result := responses[0]["result"].(map[string]any)
	if result["isError"] != true {
		t.Fatalf("isError = %v", result["isError"])
	}
	text := result["content"].([]any)[0].(map[string]any)["text"].(string)
	if text != "缺少 reason" {
		t.Fatalf("text = %q", text)
	}
}

func TestServeStdioInitializeDefaultVersion(t *testing.T) {
	responses := runMCPLines(t, &fakeCaller{}, driver.Actor{}, []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize"}`,
	})
	result := responses[0]["result"].(map[string]any)
	if result["protocolVersion"] != mcpProtocolVersion {
		t.Fatalf("default protocolVersion = %v", result["protocolVersion"])
	}
}

func TestServeStdioEmptyInputAndCancel(t *testing.T) {
	if err := ServeStdio(context.Background(), &fakeCaller{}, strings.NewReader("  \n\n"), io.Discard, driver.Actor{}); err != nil {
		t.Fatalf("blank input: %v", err)
	}

	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- ServeStdio(ctx, &fakeCaller{}, pr, io.Discard, driver.Actor{})
	}()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("ServeStdio cancel err = %v, want context.Canceled", err)
	}
}
