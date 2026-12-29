package kb

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/driver"
)

func TestScanContentRejectsSecrets(t *testing.T) {
	cases := map[string]string{
		"private key":   "-----BEGIN RSA PRIVATE KEY-----\nabc",
		"aws key":       "key is AKIAIOSFODNN7EXAMPLE",
		"github token":  "token ghp_abcdefghijklmnopqrstuvwxyz123456",
		"openai key":    "use sk-abcdefghijklmnopqrstuvwx",
		"slack token":   "xoxb-1234567890-abcdef", // gitleaks:allow
		"password":      "password: hunter2",
		"api key":       "api_key=abcdef123456", // gitleaks:allow
		"national id":   "身份证 11010519491231002X",
		"access token":  "ACCESS_TOKEN: abcdef",
		"uppercase key": "SECRET=topsecret", // gitleaks:allow
	}
	for name, content := range cases {
		if err := ScanContent(content); err == nil {
			t.Errorf("%s: ScanContent(%q) = nil, want rejection", name, content)
		}
	}
}

func TestScanContentAllowsBenignText(t *testing.T) {
	for _, content := range []string{
		"项目使用 Go 1.27 和 SurrealDB",
		"用户偏好：回答用中文，先给结论",
		"sk-short",
		"password hint is not stored",
	} {
		if err := ScanContent(content); err != nil {
			t.Errorf("ScanContent(%q) = %v, want nil", content, err)
		}
	}
}

func TestToolsSchemaIsWellFormed(t *testing.T) {
	tools := Tools()
	if len(tools) != 32 {
		t.Fatalf("len(Tools()) = %d, want 32", len(tools))
	}
	seen := map[string]bool{}
	for _, tool := range tools {
		if tool.Name == "" || (tool.Name != "memory_search" && !strings.HasPrefix(tool.Name, "kb_")) {
			t.Fatalf("tool name %q must start with kb_ (or be the memory_search alias)", tool.Name)
		}
		if seen[tool.Name] {
			t.Fatalf("duplicate tool %q", tool.Name)
		}
		seen[tool.Name] = true
		if strings.TrimSpace(tool.Description) == "" {
			t.Errorf("tool %q has empty description", tool.Name)
		}
		if tool.InputSchema["type"] != "object" {
			t.Errorf("tool %q input schema type = %v", tool.Name, tool.InputSchema["type"])
		}
		if _, ok := tool.InputSchema["properties"].(map[string]any); !ok {
			t.Errorf("tool %q missing properties", tool.Name)
		}
		if _, ok := tool.InputSchema["required"].([]string); !ok {
			t.Errorf("tool %q missing required slice", tool.Name)
		}
	}
	for _, name := range []string{"kb_search", "kb_adopt", "kb_edit", "kb_merge", "kb_tidy", "kb_maintain", "kb_stats", "kb_doc_save", "kb_doc_search", "kb_doc_forget", "kb_doc_restore", "kb_attach_import", "kb_attach_list", "kb_project_save", "kb_project_list"} {
		if !seen[name] {
			t.Errorf("missing tool %q", name)
		}
	}
}

func TestRequireReasonAndAuditArgs(t *testing.T) {
	if _, err := requireReason(map[string]any{}); err == nil {
		t.Fatal("empty reason should fail")
	}
	if _, err := requireReason(map[string]any{"reason": "   "}); err == nil {
		t.Fatal("blank reason should fail")
	}
	reason, err := requireReason(map[string]any{"reason": " 用户确认 "})
	if err != nil || reason != "用户确认" {
		t.Fatalf("requireReason = %q, %v", reason, err)
	}

	long := strings.Repeat("长", auditStringMaxRunes+50)
	args := map[string]any{"content": long, "reason": "secret-ish", "n": 3}
	audited := auditArgs(args)
	if _, ok := audited["reason"]; ok {
		t.Fatal("auditArgs must drop reason (stored separately)")
	}
	if got := len([]rune(audited["content"].(string))); got != auditStringMaxRunes {
		t.Fatalf("auditArgs content runes = %d, want %d", got, auditStringMaxRunes)
	}
	if audited["n"] != 3 {
		t.Fatalf("auditArgs n = %v", audited["n"])
	}
}

func TestArgHelpers(t *testing.T) {
	args := map[string]any{
		"s":      "  hi ",
		"i":      7,
		"i64":    int64(8),
		"f":      9.0,
		"b":      true,
		"bfalse": "false",
		"list":   []any{"a", " b ", ""},
		"csv":    " x, y ,",
		"ss":     []string{"p", "q"},
	}
	if got := strArg(args, "s"); got != "hi" {
		t.Fatalf("strArg = %q", got)
	}
	if strArg(args, "missing") != "" {
		t.Fatal("missing strArg should be empty")
	}
	for key, want := range map[string]int{"i": 7, "i64": 8, "f": 9, "missing": 0} {
		if got := intArg(args, key); got != want {
			t.Errorf("intArg(%q) = %d, want %d", key, got, want)
		}
	}
	if !boolArg(args, "b") || boolArg(args, "bfalse") || boolArg(args, "missing") {
		t.Fatal("boolArg mismatch")
	}
	if got := strings.Join(stringsArg(args, "list"), ","); got != "a,b" {
		t.Fatalf("stringsArg list = %q", got)
	}
	if got := strings.Join(stringsArg(args, "csv"), ","); got != "x,y" {
		t.Fatalf("stringsArg csv = %q", got)
	}
	if got := strings.Join(stringsArg(args, "ss"), ","); got != "p,q" {
		t.Fatalf("stringsArg ss = %q", got)
	}
}

func TestOriginOfActor(t *testing.T) {
	cases := []struct {
		actor driver.Actor
		want  string
	}{
		{driver.Actor{}, "direct"},
		{driver.Actor{SessionID: "session:x"}, "chat"},
		{driver.Actor{WorkItemID: "work_item:x"}, "sdlc"},
		{driver.Actor{StageRunID: "stage_run:x"}, "sdlc"},
		{driver.Actor{DispatchID: "dispatch:x"}, "sdlc"},
	}
	for _, tc := range cases {
		if got := originOf(tc.actor); got != tc.want {
			t.Errorf("originOf(%+v) = %q, want %q", tc.actor, got, tc.want)
		}
	}
	if got := actorLabel(driver.Actor{SessionID: "session:x"}); got != "agent:chat" {
		t.Errorf("actorLabel = %q", got)
	}
}

func TestRevsArg(t *testing.T) {
	revs := revsArg(map[string]any{
		"revs": map[string]any{"memory:a": float64(2), "memory:b": 3},
	})
	if revs["memory:a"] != 2 || revs["memory:b"] != 3 {
		t.Fatalf("revsArg = %+v", revs)
	}
	if got := revsArg(map[string]any{}); len(got) != 0 {
		t.Fatalf("empty revsArg = %+v", got)
	}
}

// TestMemorySearchAliasMatchesKbSearch guards the stable host-compatibility
// alias memory_search. It is not redundant: MCP hosts (e.g. Alma) pick their
// memory tool by a memory_* name. Do not delete the alias to "clean up" the
// tool list; if this test fails after a tool-list change, restore
// memory_search in Tools()/Call() instead.
func TestMemorySearchAliasMatchesKbSearch(t *testing.T) {
	byName := map[string]ToolDef{}
	for _, tool := range Tools() {
		byName[tool.Name] = tool
	}
	canonical, ok := byName["kb_search"]
	if !ok {
		t.Fatal("kb_search tool is missing")
	}
	alias, ok := byName["memory_search"]
	if !ok {
		t.Fatal("memory_search alias is missing: it is a stable alias of kb_search and must not be removed")
	}
	if !reflect.DeepEqual(alias.InputSchema, canonical.InputSchema) {
		t.Fatalf("memory_search input schema = %#v, want same as kb_search %#v", alias.InputSchema, canonical.InputSchema)
	}
	if !strings.Contains(canonical.Description, "memory_search") {
		t.Errorf("kb_search description does not advertise the memory_search alias: %q", canonical.Description)
	}
	if !strings.Contains(alias.Description, "kb_search") {
		t.Errorf("memory_search description does not point at kb_search: %q", alias.Description)
	}

	// Both names must dispatch to the same handler. Validation errors fire
	// before the store is touched, so a zero Service is enough to compare.
	svc := &Service{}
	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{}, "缺少 query"},
		{map[string]any{"query": "x", "scope": "bogus"}, "未知 scope"},
	}
	for _, tc := range cases {
		for _, name := range []string{"kb_search", "memory_search"} {
			if _, err := svc.Call(context.Background(), name, driver.Actor{}, tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s(%v) error = %v, want %q", name, tc.args, err, tc.want)
			}
		}
	}
}

// TestAliasDocumentedInSkillAndInstructions keeps the alias discoverable in
// every agent-facing description; the alias is a contract, not a secret.
func TestAliasDocumentedInSkillAndInstructions(t *testing.T) {
	for name, text := range map[string]string{
		"BuiltinSkillMarkdown": BuiltinSkillMarkdown,
		"mcpInstructions":      mcpInstructions,
	} {
		if !strings.Contains(text, "memory_search") || !strings.Contains(text, "kb_search") {
			t.Errorf("%s must document memory_search as the alias of kb_search", name)
		}
	}
}
