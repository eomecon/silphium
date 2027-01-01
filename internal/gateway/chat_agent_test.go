package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/sdlc"
	"github.com/eomecon/silphium/internal/store"
)

type fakeAgentDriver struct {
	name   string
	events []driver.Event
	err    error
	calls  int
	req    driver.Request
}

func (f *fakeAgentDriver) Name() string {
	if f.name == "" {
		return "qodercn"
	}
	return f.name
}

func (f *fakeAgentDriver) Capabilities() driver.Capabilities {
	return driver.Capabilities{Streaming: true, ToolEvents: true}
}

func (f *fakeAgentDriver) Run(ctx context.Context, req driver.Request) (<-chan driver.Event, error) {
	f.calls++
	f.req = req
	if f.err != nil {
		return nil, f.err
	}
	ch := make(chan driver.Event, len(f.events))
	for _, ev := range f.events {
		ch <- ev
	}
	close(ch)
	return ch, nil
}

func TestChatAgentStreamsToolsAndRecordsSanitizedDebug(t *testing.T) {
	st := newFakeChatStore()
	dir := t.TempDir()
	st.byID["s1"] = store.Session{ID: "s1", Path: dir}
	st.turnsBySession["s1"] = []store.Turn{
		{ID: "old-u", SessionID: "s1", Seq: 1, Role: "user", Content: "之前的问题"},
		{ID: "old-a", SessionID: "s1", Seq: 2, Role: "assistant", Content: "之前的回答"},
	}
	st.summary = store.Summary{Content: "历史摘要"}

	plainCore := &fakeChatCore{err: errors.New("plain core should not be called")}
	mem := &fakeChatMemory{items: []core.Item{{
		ID: "m1", Scope: "project", Type: "fact", Content: "构建用 make update-local",
		Status: "adopted", SourceSession: "s0", SourceSeq: 1, SourceTurn: "user",
	}}}
	longOutput := strings.Repeat("x", chatAgentToolUILimit+200)
	agent := &fakeAgentDriver{events: []driver.Event{
		{Type: driver.EventThinking, Text: "secret thinking"},
		{
			Type:      driver.EventToolCall,
			ToolUseID: "t1",
			ToolName:  "Bash",
			Input:     map[string]any{"command": "ls -la", "reasoning": "hidden rationale"},
		},
		{Type: driver.EventToolResult, ToolUseID: "t1", Output: longOutput},
		{Type: driver.EventTextDelta, Text: "执行"},
		{Type: driver.EventTextDelta, Text: "完成"},
		{
			Type:   driver.EventResult,
			Status: driver.RunCompleted,
			Usage:  map[string]any{"input_tokens": 10, "output_tokens": 5, "total_tokens": 15, "cache_read_input_tokens": 4},
		},
		{Type: driver.EventRunFinished, Status: driver.RunCompleted},
	}}

	s := newChatTestServer(st, plainCore, mem)
	s.SetChatAgent(agent)
	ds := &fakeDebugStore{calls: map[string]store.DebugCall{}}
	s.debugStore = ds

	w := doChatRequest(s.routes(), http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"请执行 ls","stream":true}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if agent.calls != 1 {
		t.Fatalf("agent calls = %d", agent.calls)
	}
	if plainCore.input.Text != "" {
		t.Fatalf("plain core was called: %+v", plainCore.input)
	}
	if agent.req.Cwd != filepath.Clean(dir) || agent.req.Model != "silphium" {
		t.Fatalf("request cwd/model = %q / %q", agent.req.Cwd, agent.req.Model)
	}
	if agent.req.Thinking != chatAgentThinking || agent.req.PermissionMode != chatAgentPermissionMode {
		t.Fatalf("request thinking/permission = %q / %q", agent.req.Thinking, agent.req.PermissionMode)
	}
	if agent.req.Actor != (driver.Actor{SessionID: "s1", TurnID: "turn-user"}) {
		t.Fatalf("request actor = %+v", agent.req.Actor)
	}
	if agent.req.ConfigScope != "chat-s1" {
		t.Fatalf("request scope = %q", agent.req.ConfigScope)
	}
	if got := st.turnMemories["turn-user"]; len(got) != 1 || got[0] != "m1" {
		t.Fatalf("turn memories = %+v", st.turnMemories)
	}
	for _, want := range []string{
		"<project_context>",
		`"project": "` + filepath.Base(dir) + `"`,
		"历史摘要",
		"<user>\n之前的问题\n</user>",
		"<assistant>\n之前的回答\n</assistant>",
		"构建用 make update-local",
		"请执行 ls",
	} {
		if !strings.Contains(agent.req.Prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, agent.req.Prompt)
		}
	}
	if strings.Index(agent.req.Prompt, "历史摘要") > strings.Index(agent.req.Prompt, "之前的问题") {
		t.Fatalf("summary should precede history:\n%s", agent.req.Prompt)
	}

	body := w.Body.String()
	if strings.Contains(body, "secret thinking") || strings.Contains(body, "hidden rationale") {
		t.Fatalf("thinking leaked into SSE:\n%s", body)
	}
	if !strings.Contains(body, "event: tool_call") || !strings.Contains(body, `"name":"Bash"`) || !strings.Contains(body, `"command":"ls -la"`) {
		t.Fatalf("tool_call SSE missing:\n%s", body)
	}
	if !strings.Contains(body, "event: tool_result") || !strings.Contains(body, strings.Repeat("x", chatAgentToolUILimit)) {
		t.Fatalf("tool_result SSE missing:\n%s", body)
	}
	if strings.Contains(body, strings.Repeat("x", chatAgentToolUILimit+1)) {
		t.Fatalf("tool_result SSE was not truncated to UI limit")
	}
	if !strings.Contains(body, "event: delta") || !strings.Contains(body, "event: turn_end") || !strings.Contains(body, "event: done") {
		t.Fatalf("text/end SSE missing:\n%s", body)
	}
	if !strings.Contains(body, `"content":"执行"`) || !strings.Contains(body, `"content":"完成"`) {
		t.Fatalf("delta SSE missing:\n%s", body)
	}

	turns := st.turnsBySession["s1"]
	if len(turns) != 4 {
		t.Fatalf("turns = %+v", turns)
	}
	if turns[3].Role != "assistant" || turns[3].Content != "执行完成" {
		t.Fatalf("assistant turn = %+v", turns[3])
	}

	if len(ds.recorded) != 1 {
		t.Fatalf("recorded debug calls = %d", len(ds.recorded))
	}
	call := ds.recorded[0]
	if call.Executor != llm.ExecutorQoderCN || call.SessionID != "s1" || call.TurnID != "turn-user" {
		t.Fatalf("debug attribution = %+v", call)
	}
	if call.Model != "silphium" || call.Endpoint != "qoderclicn" || call.Status != string(driver.RunCompleted) {
		t.Fatalf("debug model/status = %+v", call)
	}
	if call.ToolCallCount != 1 || !strings.Contains(call.ToolCallsJSON, `"Bash"`) || !strings.Contains(call.ToolCallsJSON, "ls -la") {
		t.Fatalf("debug tool calls = %q", call.ToolCallsJSON)
	}
	if call.OutputText != "执行完成" || call.PromptTokens != 10 || call.CompletionTokens != 5 || call.TotalTokens != 15 || call.CachedTokens != 4 {
		t.Fatalf("debug output/usage = %+v", call)
	}
	if !call.ReasoningRedacted {
		t.Fatalf("debug reasoning_redacted = false")
	}
	if strings.Contains(call.RawResponse, "secret thinking") || strings.Contains(call.RawResponse, "hidden rationale") || strings.Contains(call.RawResponse, "reasoning") {
		t.Fatalf("thinking leaked into debug response:\n%s", call.RawResponse)
	}
	if strings.Contains(call.ToolCallsJSON, "hidden rationale") {
		t.Fatalf("thinking leaked into debug tool calls:\n%s", call.ToolCallsJSON)
	}
}

func TestChatAgentPassesSkillAndMCPServers(t *testing.T) {
	st := newFakeChatStore()
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "skills", "silphium-kb")
	st.byID["s1"] = store.Session{ID: "s1", Path: dir}
	st.skill = sdlc.Skill{Key: "silphium-kb", Path: skillDir}
	st.mcpServers = []sdlc.MCPServer{
		{Key: "silphium-kb", Enabled: true, Transport: "stdio", Command: "silphium", Args: []string{"mcp", "kb"}, Env: map[string]string{"K": "V"}},
		{Key: "disabled", Enabled: false, Transport: "stdio", Command: "noop"},
	}
	agent := &fakeAgentDriver{events: []driver.Event{
		{Type: driver.EventResult, Status: driver.RunCompleted, Text: "ok"},
		{Type: driver.EventRunFinished, Status: driver.RunCompleted},
	}}
	s := newChatTestServer(st, nil, nil)
	s.SetChatAgent(agent)

	w := doChatRequest(s.routes(), http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hi","stream":false}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if len(agent.req.Skills) != 1 || agent.req.Skills[0].Key != "silphium-kb" || agent.req.Skills[0].Dir != skillDir {
		t.Fatalf("skills = %+v", agent.req.Skills)
	}
	if len(agent.req.MCP) != 1 || agent.req.MCP[0].Key != "silphium-kb" || agent.req.MCP[0].Command != "silphium" || agent.req.MCP[0].Env["K"] != "V" {
		t.Fatalf("mcp = %+v", agent.req.MCP)
	}
}

func TestChatAgentMissingSkillIsNotFatal(t *testing.T) {
	st := newFakeChatStore()
	st.byID["s1"] = store.Session{ID: "s1", Path: t.TempDir()}
	st.skillErr = store.ErrSDLCNotFound
	st.mcpErr = errors.New("db down")
	agent := &fakeAgentDriver{}
	s := newChatTestServer(st, nil, nil)
	s.SetChatAgent(agent)

	if _, err := s.prepareChatAgentRun(context.Background(), store.Session{ID: "s1"}, store.Turn{ID: "u1", Content: "hi"}); err == nil {
		t.Fatal("mcp error should fail prepare")
	}
	st.mcpErr = nil
	run, err := s.prepareChatAgentRun(context.Background(), store.Session{ID: "s1"}, store.Turn{ID: "u1", Content: "hi"})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if len(run.skills) != 0 || len(run.mcp) != 0 {
		t.Fatalf("skills/mcp = %+v / %+v", run.skills, run.mcp)
	}
}

func TestChatAgentSyncUsesSessionModelAndReturnsTurn(t *testing.T) {
	st := newFakeChatStore()
	dir := t.TempDir()
	st.byID["s1"] = store.Session{ID: "s1", Path: dir, CLIProfile: "qodercn", Model: "custom-model"}
	agent := &fakeAgentDriver{events: []driver.Event{
		{Type: driver.EventToolCall, ToolUseID: "t1", ToolName: "Bash", Input: map[string]any{"command": "pwd"}},
		{Type: driver.EventToolResult, ToolUseID: "t1", Output: dir},
		{Type: driver.EventResult, Status: driver.RunCompleted, Text: "done"},
		{Type: driver.EventRunFinished, Status: driver.RunCompleted},
	}}
	s := newChatTestServer(st, nil, nil)
	s.SetChatAgent(agent)

	w := doChatRequest(s.routes(), http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"pwd","stream":false}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if agent.req.Model != "custom-model" {
		t.Fatalf("model = %q", agent.req.Model)
	}
	var resp struct {
		Turn chatTurn `json:"turn"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Turn.Role != "assistant" || resp.Turn.Content != "done" {
		t.Fatalf("turn = %+v", resp.Turn)
	}
}

func TestChatAgentFailureSuppressesThinkingAndSkipsAssistantTurn(t *testing.T) {
	st := newFakeChatStore()
	st.byID["s1"] = store.Session{ID: "s1", Path: t.TempDir()}
	agent := &fakeAgentDriver{events: []driver.Event{
		{Type: driver.EventThinking, Text: "secret thinking"},
		{Type: driver.EventResult, Status: driver.RunFailed, Error: "boom"},
		{Type: driver.EventRunFinished, Status: driver.RunFailed},
	}}
	s := newChatTestServer(st, nil, nil)
	s.SetChatAgent(agent)
	ds := &fakeDebugStore{calls: map[string]store.DebugCall{}}
	s.debugStore = ds

	w := doChatRequest(s.routes(), http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"fail please","stream":true}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, "secret thinking") {
		t.Fatalf("thinking leaked into SSE:\n%s", body)
	}
	if !strings.Contains(body, "event: error") || !strings.Contains(body, "boom") || !strings.Contains(body, "event: done") {
		t.Fatalf("failure SSE missing:\n%s", body)
	}
	if strings.Contains(body, "event: turn_end") {
		t.Fatalf("failure emitted turn_end:\n%s", body)
	}
	turns := st.turnsBySession["s1"]
	if len(turns) != 1 || turns[0].Role != "user" {
		t.Fatalf("failure persisted assistant turn: %+v", turns)
	}
	if len(ds.recorded) != 1 {
		t.Fatalf("recorded debug calls = %d", len(ds.recorded))
	}
	call := ds.recorded[0]
	if call.Status != string(driver.RunFailed) || call.ErrorMessage != "boom" || !call.ReasoningRedacted {
		t.Fatalf("debug failure = %+v", call)
	}
	if strings.Contains(call.RawResponse, "secret thinking") {
		t.Fatalf("thinking leaked into debug:\n%s", call.RawResponse)
	}
}

func TestChatAgentSyncFailureReturnsBadGateway(t *testing.T) {
	st := newFakeChatStore()
	st.byID["s1"] = store.Session{ID: "s1", Path: t.TempDir()}
	agent := &fakeAgentDriver{err: errors.New("spawn failed")}
	s := newChatTestServer(st, nil, nil)
	s.SetChatAgent(agent)

	w := doChatRequest(s.routes(), http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"run","stream":false}`, nil)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "spawn failed") {
		t.Fatalf("body = %s", w.Body.String())
	}
	turns := st.turnsBySession["s1"]
	if len(turns) != 1 || turns[0].Role != "user" {
		t.Fatalf("failure persisted assistant turn: %+v", turns)
	}
}

func TestChatAgentUnboundSessionFallsBackToHomeCwd(t *testing.T) {
	st := newFakeChatStore()
	st.byID["s1"] = store.Session{ID: "s1", CLIProfile: "unsupported"}
	agent := &fakeAgentDriver{}
	s := newChatTestServer(st, &fakeChatCore{}, nil)
	s.SetChatAgent(agent)

	if s.chatUsesAgent(store.Session{CLIProfile: ""}) != true || s.chatUsesAgent(store.Session{CLIProfile: "qodercn"}) != true {
		t.Fatalf("agent profiles not routed to agent")
	}
	if s.chatUsesAgent(store.Session{CLIProfile: "unsupported"}) {
		t.Fatalf("unsupported profile should keep plain path")
	}

	run, err := s.prepareChatAgentRun(context.Background(), store.Session{ID: "s1"}, store.Turn{ID: "u1", Content: "hi"})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	home, err := os.UserHomeDir()
	if err == nil && run.cwd != home {
		t.Fatalf("cwd = %q, want home %q", run.cwd, home)
	}
}

func TestChatAgentPassesBuiltinRepoSkillAndMCPServer(t *testing.T) {
	st := newFakeChatStore()
	dir := t.TempDir()
	kbDir := filepath.Join(dir, "skills", "silphium-kb")
	repoDir := filepath.Join(dir, "skills", "silphium-repo")
	st.byID["s1"] = store.Session{ID: "s1", Path: dir}
	st.skills = map[string]sdlc.Skill{
		driver.SilphiumKBSkillKey:   {Key: driver.SilphiumKBSkillKey, Path: kbDir},
		driver.SilphiumRepoSkillKey: {Key: driver.SilphiumRepoSkillKey, Path: repoDir},
	}
	st.mcpServers = []sdlc.MCPServer{
		{Key: driver.SilphiumKBServerKey, Enabled: true, Transport: "stdio", Command: "silphium", Args: []string{"mcp", "kb"}},
		{Key: driver.SilphiumRepoServerKey, Enabled: true, Transport: "stdio", Command: "silphium", Args: []string{"mcp", "repo"}},
	}
	agent := &fakeAgentDriver{events: []driver.Event{
		{Type: driver.EventResult, Status: driver.RunCompleted, Text: "ok"},
		{Type: driver.EventRunFinished, Status: driver.RunCompleted},
	}}
	s := newChatTestServer(st, nil, nil)
	s.SetChatAgent(agent)

	w := doChatRequest(s.routes(), http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hi","stream":false}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	gotSkills := map[string]string{}
	for _, sk := range agent.req.Skills {
		gotSkills[sk.Key] = sk.Dir
	}
	if gotSkills[driver.SilphiumKBSkillKey] != kbDir || gotSkills[driver.SilphiumRepoSkillKey] != repoDir {
		t.Fatalf("skills = %+v", agent.req.Skills)
	}
	gotMCP := map[string]driver.MCP{}
	for _, m := range agent.req.MCP {
		gotMCP[m.Key] = m
	}
	repo, ok := gotMCP[driver.SilphiumRepoServerKey]
	if !ok || repo.Command != "silphium" || len(repo.Args) != 2 || repo.Args[0] != "mcp" || repo.Args[1] != "repo" {
		t.Fatalf("repo MCP server not passed to agent: %+v", agent.req.MCP)
	}
}
