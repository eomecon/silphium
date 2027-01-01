package store

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/sdlc"
)

// TestProjectsReadQueries is the integration contract for the four read-only
// project-list queries. It writes tagged rows into silphium_test and removes
// them when done.
//
//	SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test -run TestProjectsReadQueries ./internal/store
func TestProjectsReadQueries(t *testing.T) {
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过集成测试")
	}
	ctx := context.Background()
	s, err := Open(ctx, Config{
		Endpoint:  endpoint,
		Username:  envOrTest("SILPHIUM_TEST_USER", "root"),
		Password:  envOrTest("SILPHIUM_TEST_PASS", "root"),
		Namespace: "silphium_test",
		Database:  "main",
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close(ctx) }()
	if _, err := s.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}

	tag := fmt.Sprintf("projects-test-%d", time.Now().UnixNano())
	wsPath := "/tmp/" + tag + "/ws"
	cleanup := func() {
		for _, q := range []string{
			fmt.Sprintf(`DELETE workspace WHERE name = '%s';`, tag),
			fmt.Sprintf(`DELETE work_item WHERE workspace = '%s';`, wsPath),
			fmt.Sprintf(`DELETE debug_call WHERE executor = '%s';`, tag),
		} {
			if _, err := list[map[string]any](ctx, s.db, q, nil); err != nil {
				t.Logf("cleanup %q: %v", q, err)
			}
		}
	}
	cleanup()
	defer cleanup()

	// Session bindings: a bound session shows up; an unbound one does not.
	bound, err := s.CreateSession(ctx, tag+" bound", "/tmp/"+tag+"/session")
	if err != nil {
		t.Fatalf("CreateSession bound: %v", err)
	}
	defer func() { _ = s.DeleteSession(ctx, bound.ID) }()
	unbound, err := s.CreateSession(ctx, tag+" unbound", "")
	if err != nil {
		t.Fatalf("CreateSession unbound: %v", err)
	}
	defer func() { _ = s.DeleteSession(ctx, unbound.ID) }()
	bindings, err := s.SessionBindings(ctx)
	if err != nil {
		t.Fatalf("SessionBindings: %v", err)
	}
	foundBound, foundUnbound := false, false
	for _, b := range bindings {
		if b.ID == bound.ID && b.Path == "/tmp/"+tag+"/session" {
			foundBound = true
		}
		if b.ID == unbound.ID {
			foundUnbound = true
		}
	}
	if !foundBound {
		t.Errorf("SessionBindings missing bound session %s", bound.ID)
	}
	if foundUnbound {
		t.Errorf("SessionBindings returned unbound session %s", unbound.ID)
	}

	// Workspaces.
	wsRows, err := list[workspaceRow](ctx, s.db, `
		CREATE workspace SET name = $name, path = $path, created_at = time::now(), updated_at = time::now();`,
		map[string]any{"name": tag, "path": wsPath})
	if err != nil || len(wsRows) == 0 {
		t.Fatalf("create workspace: %v (rows=%d)", err, len(wsRows))
	}
	workspaces, err := s.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("ListWorkspaces: %v", err)
	}
	foundWS := false
	for _, w := range workspaces {
		if w.Name == tag {
			foundWS = w.Path == wsPath && strings.HasPrefix(w.ID, "workspace:")
			break
		}
	}
	if !foundWS {
		t.Errorf("ListWorkspaces missing %s with path %s", tag, wsPath)
	}

	// Work item workspace directories.
	item, err := s.CreateWorkItem(ctx, sdlc.WorkItem{Title: tag, Workspace: wsPath})
	if err != nil {
		t.Fatalf("CreateWorkItem: %v", err)
	}
	dirs, err := s.WorkItemWorkspaces(ctx)
	if err != nil {
		t.Fatalf("WorkItemWorkspaces: %v", err)
	}
	seen := 0
	for _, d := range dirs {
		if d == wsPath {
			seen++
		}
	}
	if seen != 1 {
		t.Errorf("WorkItemWorkspaces has %d entries for %s, want 1", seen, wsPath)
	}
	if _, err := list[map[string]any](ctx, s.db, `DELETE type::record($id);`, map[string]any{"id": item.ID}); err != nil {
		t.Logf("cleanup work item: %v", err)
	}

	// Repo tool call rows: rows mentioning silphium-repo since the cutoff show
	// up; other tools and older rows do not.
	now := time.Now().UTC()
	if err := s.RecordDebugCall(ctx, DebugCall{
		CreatedAt: now.Add(-time.Hour), Executor: tag, SessionID: "sess-x", Status: "ok",
		ToolCallsJSON: `[{"id":"1","name":"mcp__silphium-repo__repo_map","arguments":"{}"}]`,
	}); err != nil {
		t.Fatalf("RecordDebugCall repo: %v", err)
	}
	if err := s.RecordDebugCall(ctx, DebugCall{
		CreatedAt: now.Add(-time.Hour), Executor: tag, SessionID: "sess-y", Status: "ok",
		ToolCallsJSON: `[{"id":"2","name":"mcp__other__tool","arguments":"{}"}]`,
	}); err != nil {
		t.Fatalf("RecordDebugCall other: %v", err)
	}
	rows, err := s.DebugCallToolRows(ctx, now.Add(-2*time.Hour))
	if err != nil {
		t.Fatalf("DebugCallToolRows: %v", err)
	}
	var mine []DebugCallToolRow
	for _, r := range rows {
		if r.SessionID == "sess-x" || r.SessionID == "sess-y" {
			mine = append(mine, r)
		}
	}
	if len(mine) != 1 || mine[0].SessionID != "sess-x" || !strings.Contains(mine[0].ToolCalls, "silphium-repo") {
		t.Errorf("DebugCallToolRows mine = %+v, want only sess-x", mine)
	}
	old, err := s.DebugCallToolRows(ctx, now.Add(24*time.Hour))
	if err != nil {
		t.Fatalf("DebugCallToolRows future cutoff: %v", err)
	}
	for _, r := range old {
		if r.SessionID == "sess-x" || r.SessionID == "sess-y" {
			t.Errorf("old row returned for future cutoff: %+v", r)
		}
	}
}
