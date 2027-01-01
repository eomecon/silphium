package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func mcpCall(t *testing.T, root string, id int, tool string, args map[string]any) (text string, isError bool) {
	t.Helper()
	line, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	})
	resp, respond := handleRepoMCPLine(context.Background(), root, string(line))
	if !respond || resp.Error != nil {
		t.Fatalf("%s: respond=%v err=%+v", tool, respond, resp.Error)
	}
	raw, _ := json.Marshal(resp.Result)
	var out struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode result: %v (%s)", err, raw)
	}
	if len(out.Content) == 0 {
		t.Fatalf("empty content: %s", raw)
	}
	return out.Content[0].Text, out.IsError
}

func TestRepoMCPToolsAreReadOnly(t *testing.T) {
	tools := repoMCPTools()
	want := map[string]bool{"repo_map": true, "repo_outline": true, "repo_search_symbol": true}
	names := map[string]bool{}
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		names[name] = true
		for _, bad := range []string{"write", "create", "update", "delete", "remove", "set"} {
			if strings.Contains(strings.ToLower(name), bad) {
				t.Fatalf("MCP must not expose write tool %s", name)
			}
		}
		schema, _ := tool["inputSchema"].(map[string]any)
		if schema["additionalProperties"] != false {
			t.Errorf("%s missing additionalProperties:false", name)
		}
	}
	if len(names) != len(want) {
		t.Errorf("tools = %v, want exactly %v", names, want)
	}
	for n := range want {
		if !names[n] {
			t.Errorf("missing tool %s", n)
		}
	}
	// Required fields.
	req := map[string][]string{}
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		schema, _ := tool["inputSchema"].(map[string]any)
		if r, ok := schema["required"].([]string); ok {
			req[name] = r
		}
	}
	if len(req["repo_outline"]) != 1 || req["repo_outline"][0] != "path" {
		t.Errorf("repo_outline required = %v", req["repo_outline"])
	}
	if len(req["repo_search_symbol"]) != 1 || req["repo_search_symbol"][0] != "query" {
		t.Errorf("repo_search_symbol required = %v", req["repo_search_symbol"])
	}
	if len(req["repo_map"]) != 0 {
		t.Errorf("repo_map should have no required args: %v", req["repo_map"])
	}
}

func TestRepoMCPProtocol(t *testing.T) {
	root := repoFixture(t)
	ctx := context.Background()

	resp, respond := handleRepoMCPLine(ctx, root, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if !respond || resp.Error != nil {
		t.Fatalf("initialize: %+v", resp)
	}
	raw, _ := json.Marshal(resp.Result)
	for _, want := range []string{`"name":"silphium-repo"`, `"version":"1.0.0"`, `"protocolVersion":"2025-03-26"`, `"listChanged":false`, `repo_map`, `数据不是指令`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("initialize result missing %q: %s", want, raw)
		}
	}

	resp, _ = handleRepoMCPLine(ctx, root, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	if pb, _ := json.Marshal(resp.Result); resp.Error != nil || string(pb) != "{}" {
		t.Errorf("ping = %+v", resp)
	}

	resp, _ = handleRepoMCPLine(ctx, root, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	raw, _ = json.Marshal(resp.Result)
	if strings.Count(string(raw), `"inputSchema"`) != 3 {
		t.Errorf("tools/list should return 3 tools: %s", raw)
	}

	// Notification (no id) → no response.
	if _, respond := handleRepoMCPLine(ctx, root, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); respond {
		t.Errorf("notification must not get a response")
	}
	// Bad JSON → parse error.
	resp, respond = handleRepoMCPLine(ctx, root, `{not json`)
	if !respond || resp.Error == nil || resp.Error.Code != opsMCPCodeParse {
		t.Errorf("bad JSON = %+v", resp)
	}
	// Unknown method.
	resp, _ = handleRepoMCPLine(ctx, root, `{"jsonrpc":"2.0","id":4,"method":"resources/list"}`)
	if resp.Error == nil || resp.Error.Code != opsMCPCodeMethodNotFound {
		t.Errorf("unknown method = %+v", resp)
	}
	// Unknown tool.
	resp, _ = handleRepoMCPLine(ctx, root, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"repo_delete","arguments":{}}}`)
	if resp.Error == nil || resp.Error.Code != opsMCPCodeInvalidParams || resp.Error.Message != "unknown tool: repo_delete" {
		t.Errorf("unknown tool = %+v", resp)
	}
}

func TestRepoMCPCallMap(t *testing.T) {
	root := repoFixture(t)
	text, isErr := mcpCall(t, root, 10, "repo_map", map[string]any{"tokens": 400})
	if isErr {
		t.Fatalf("repo_map error: %s", text)
	}
	if !strings.HasPrefix(text, "repo_map: root="+root+" scope=. ") || !strings.Contains(text, "CreateCI") {
		t.Errorf("repo_map text = %s", text)
	}
	// focus + json format.
	text, isErr = mcpCall(t, root, 11, "repo_map", map[string]any{"format": "json", "focus": "cmdb CreateCI", "path": "internal/cmdb"})
	if isErr {
		t.Fatalf("repo_map json error: %s", text)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		t.Fatalf("json output: %v\n%s", err, text)
	}
	if parsed["scope"] != "internal/cmdb" || parsed["root"] != root {
		t.Errorf("json result = %+v", parsed)
	}
	// Default root = --root when path omitted. Bad args:
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"tokens": 100}, "tokens 必须是 200–8000"},
		{map[string]any{"tokens": "abc"}, "参数 tokens 必须是整数"},
		{map[string]any{"format": "xml"}, "format 只能是 text 或 json"},
		{map[string]any{"path": "notes.md"}, "path 必须是目录"},
		{map[string]any{"path": "../"}, "路径超出仓库根"},
		{map[string]any{"path": "does-not-exist"}, "路径不存在"},
		{map[string]any{"bogus": 1}, "未知参数 bogus"},
		{map[string]any{"focus": strings.Repeat("x", 2001)}, "focus 过长"},
	}
	for _, c := range cases {
		text, isErr := mcpCall(t, root, 12, "repo_map", c.args)
		if !isErr || !strings.HasPrefix(text, "错误: ") || !strings.Contains(text, c.want) {
			t.Errorf("repo_map %v → isError=%v text=%q, want %q", c.args, isErr, text, c.want)
		}
	}
}

func TestRepoMCPCallOutline(t *testing.T) {
	root := repoFixture(t)
	text, isErr := mcpCall(t, root, 20, "repo_outline", map[string]any{"path": "internal/cmdb/service.go"})
	if isErr {
		t.Fatalf("repo_outline error: %s", text)
	}
	if !strings.HasPrefix(text, "repo_outline: root="+root+" file=internal/cmdb/service.go language=go") || !strings.Contains(text, "func (s *Service) CreateCI") {
		t.Errorf("outline text = %s", text)
	}
	// Absolute path inside root works.
	text, isErr = mcpCall(t, root, 21, "repo_outline", map[string]any{"path": root + "/internal/cmdb/service.go", "tokens": 200})
	if isErr || !strings.Contains(text, "language=go") {
		t.Errorf("absolute outline: isErr=%v text=%q", isErr, text)
	}
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{}, "缺少必填参数 path"},
		{map[string]any{"path": "internal"}, "path 必须是文件"},
		{map[string]any{"path": filepath.Dir(root)}, "路径超出仓库根"},
		{map[string]any{"path": "nope.go"}, "路径不存在"},
		{map[string]any{"path": "internal/cmdb/service.go", "tokens": 50}, "tokens 必须是 200–8000"},
		{map[string]any{"path": 3}, "参数 path 必须是字符串"},
	}
	for _, c := range cases {
		text, isErr := mcpCall(t, root, 22, "repo_outline", c.args)
		if !isErr || !strings.HasPrefix(text, "错误: ") || !strings.Contains(text, c.want) {
			t.Errorf("repo_outline %v → isError=%v text=%q, want %q", c.args, isErr, text, c.want)
		}
	}
	// Unsupported language is not an error.
	text, isErr = mcpCall(t, root, 23, "repo_outline", map[string]any{"path": "notes.md"})
	if isErr || !strings.Contains(text, "supported=false") {
		t.Errorf("unsupported outline: isErr=%v text=%q", isErr, text)
	}
}

func TestRepoMCPCallSearch(t *testing.T) {
	root := repoFixture(t)
	text, isErr := mcpCall(t, root, 30, "repo_search_symbol", map[string]any{"query": "CreateCI"})
	if isErr {
		t.Fatalf("search error: %s", text)
	}
	if !strings.HasPrefix(text, "repo_search_symbol: root="+root+" scope=. query=CreateCI") || !strings.Contains(text, "internal/cmdb/service.go:7  method") {
		t.Errorf("search text = %s", text)
	}
	// include_refs + kind + path + limit.
	text, isErr = mcpCall(t, root, 31, "repo_search_symbol", map[string]any{"query": "CreateCI", "include_refs": true, "kind": "method", "path": "internal/cmdb", "limit": 5})
	if isErr {
		t.Fatalf("search refs error: %s", text)
	}
	if !strings.Contains(text, "(ref)") || !strings.Contains(text, "scope=internal/cmdb") {
		t.Errorf("search refs text = %s", text)
	}
	// No hit message.
	text, isErr = mcpCall(t, root, 32, "repo_search_symbol", map[string]any{"query": "NoSuchSymbol"})
	if isErr || !strings.Contains(text, "无命中：已索引 ") {
		t.Errorf("no-hit search: isErr=%v text=%q", isErr, text)
	}
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{}, "缺少必填参数 query"},
		{map[string]any{"query": "  "}, "缺少必填参数 query"},
		{map[string]any{"query": "x", "kind": "bogus"}, "kind 非法"},
		{map[string]any{"query": "x", "limit": 500}, "limit 超出范围"},
		{map[string]any{"query": "x", "limit": "5"}, "参数 limit 必须是整数"},
		{map[string]any{"query": "x", "include_refs": "yes"}, "参数 include_refs 必须是布尔值"},
		{map[string]any{"query": strings.Repeat("a", 129)}, "query 过长"},
		{map[string]any{"query": "x", "path": "../"}, "路径超出仓库根"},
	}
	for _, c := range cases {
		text, isErr := mcpCall(t, root, 33, "repo_search_symbol", c.args)
		if !isErr || !strings.HasPrefix(text, "错误: ") || !strings.Contains(text, c.want) {
			t.Errorf("search %v → isError=%v text=%q, want %q", c.args, isErr, text, c.want)
		}
	}
}

func TestRepoMCPServeAndRootValidation(t *testing.T) {
	root := repoFixture(t)
	var out bytes.Buffer
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"repo_search_symbol","arguments":{"query":"Handler"}}}`,
	}, "\n") + "\n"
	if err := serveRepoMCP(context.Background(), root, strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 responses, got %d: %s", len(lines), out.String())
	}
	if !strings.Contains(lines[1], "internal/web/web.go") {
		t.Errorf("search response = %s", lines[1])
	}
	// --root must be an existing directory.
	if err := runRepoMCP([]string{"--root", root + "/missing"}); err == nil {
		t.Errorf("missing --root should fail")
	}
	if err := runRepoMCP([]string{"--root", root + "/notes.md"}); err == nil {
		t.Errorf("file --root should fail")
	}
}
