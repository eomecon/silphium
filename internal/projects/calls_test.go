package projects

import (
	"testing"
	"time"
)

func TestRepoTool(t *testing.T) {
	cases := []struct {
		name string
		want string
		ok   bool
	}{
		{"mcp__silphium-repo__repo_map", "repo_map", true},
		{"mcp__silphium-repo__repo_outline", "repo_outline", true},
		{"mcp__silphium-repo__repo_search_symbol", "repo_search_symbol", true},
		{"repo_map", "repo_map", true},
		{"mcp__other__repo_map", "repo_map", true},
		{"mcp__silphium-repo__cmdb_search", "cmdb_search", false},
		{"Bash", "Bash", false},
		{"", "", false},
	}
	for _, c := range cases {
		got, ok := repoTool(c.name)
		if got != c.want || ok != c.ok {
			t.Errorf("repoTool(%q) = %q, %v; want %q, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestAttributeCalls(t *testing.T) {
	base := realTempDir(t)
	pa := mkGitDir(t, base+"/a")
	pb := mkGitDir(t, base+"/b")
	projects := Merge([]Entry{
		{Path: pa, Source: SourceScan},
		{Path: pb, Source: SourceScan},
	})
	t1 := time.Date(2027, 1, 1, 8, 0, 0, 0, time.UTC)
	t2 := t1.Add(10 * time.Minute)
	rows := []CallRow{
		{SessionID: "s1", CreatedAt: t1, ToolCalls: `[{"id":"1","name":"mcp__silphium-repo__repo_map","arguments":"{}"},{"id":"2","name":"mcp__silphium-repo__repo_search_symbol","arguments":"{}"},{"id":"3","name":"Read","arguments":"{}"}]`},
		{SessionID: "s1", CreatedAt: t2, ToolCalls: `[{"id":"4","name":"repo_outline","arguments":"{}"}]`},
		{SessionID: "s1", CreatedAt: t2.Add(time.Minute), ToolCalls: `[{"id":"5","name":"mcp__silphium-repo__cmdb_list","arguments":"{}"}]`},
		// s2 is bound to pb but pb has no calls from it — below rows hit a and unattributed.
		{SessionID: "s2", CreatedAt: t1, ToolCalls: `[{"id":"6","name":"mcp__silphium-repo__repo_map","arguments":"{}"}]`},
		{SessionID: "unknown", CreatedAt: t2, ToolCalls: `[{"id":"7","name":"mcp__silphium-repo__repo_map","arguments":"{}"}]`},
		{SessionID: "s1", CreatedAt: t2, ToolCalls: `not json`},
	}
	bindings := []SessionBinding{
		{ID: "s1", Path: pa + "/"},
		{ID: "s2", Path: base + "/missing"}, // not in project list → unattributed
	}

	perProject, un := AttributeCalls(rows, bindings, projects)
	a, ok := perProject[pa]
	if !ok {
		t.Fatalf("no stats for binding session project %s: %+v", pa, perProject)
	}
	if a.Count != 3 {
		t.Errorf("a.Count = %d, want 3", a.Count)
	}
	if !a.LastAt.Equal(t2) {
		t.Errorf("a.LastAt = %v, want %v", a.LastAt, t2)
	}
	if a.ByTool["repo_map"] != 1 || a.ByTool["repo_outline"] != 1 || a.ByTool["repo_search_symbol"] != 1 {
		t.Errorf("a.ByTool = %v", a.ByTool)
	}
	if len(a.ByTool) != 3 {
		t.Errorf("a.ByTool should always carry the three fixed tool keys, got %v", a.ByTool)
	}
	if _, ok := perProject[pb]; ok {
		t.Errorf("project b should have no stats entry: %+v", perProject[pb])
	}
	if un.Count != 2 {
		t.Errorf("unattributed.Count = %d, want 2 (s2 + unknown; invalid JSON row ignored)", un.Count)
	}
	if !un.LastAt.Equal(t2) {
		t.Errorf("unattributed.LastAt = %v, want %v", un.LastAt, t2)
	}
	if un.ByTool["repo_map"] != 2 {
		t.Errorf("unattributed.ByTool = %v, want repo_map=2 (invalid JSON row must be ignored)", un.ByTool)
	}
}

func TestAttributeCallsEmpty(t *testing.T) {
	perProject, un := AttributeCalls(nil, nil, nil)
	if len(perProject) != 0 {
		t.Errorf("perProject = %+v, want empty", perProject)
	}
	if un.Count != 0 || !un.LastAt.IsZero() {
		t.Errorf("unattributed = %+v, want zero", un)
	}
	if un.ByTool["repo_map"] != 0 || un.ByTool["repo_outline"] != 0 || un.ByTool["repo_search_symbol"] != 0 {
		t.Errorf("unattributed.ByTool = %v, want fixed keys at 0", un.ByTool)
	}
}
