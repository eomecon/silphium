package kb

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/store"
)

// TestKBGovernanceTidyDropStaleProjects exercises the governance tools that the
// lifecycle integration test does not reach: tidy (dry-run + apply), drop,
// stale, and project_list. It needs a live SurrealDB and skips without
// SILPHIUM_TEST_ENDPOINT, like the other integration tests.
func TestKBGovernanceTidyDropStaleProjects(t *testing.T) {
	st := openTestStore(t)
	svc := New(st)
	ctx := context.Background()
	marker := strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "")
	session, err := st.CreateSession(ctx, "kb 治理集成测试", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	turn, err := st.AppendTurn(ctx, session.ID, "user", "治理集成测试对话", false)
	if err != nil {
		t.Fatalf("AppendTurn: %v", err)
	}
	actor := driver.Actor{SessionID: session.ID, TurnID: turn.ID, BotKey: "kb-it"}

	var created []string
	t.Cleanup(func() { cleanupKBTest(t, st, session.ID, turn.ID, created) })
	track := func(id string) string {
		if id != "" {
			created = append(created, id)
		}
		return id
	}

	// Three near-duplicates with a shared long body and a small differing tail
	// so Similar() groups them and their total runes clear the 200-rune floor.
	// They are written directly: kb_propose collapses paraphrases before they
	// can pile up, and tidy exists precisely to clean rows that got there by
	// another path.
	base := "集成测试合并候选条目：关于发布流程的共同约定，发布之前必须运行完整测试套件，" +
		"在变更日志中记录版本号与回滚步骤，并在合并请求里写明验证结果与影响范围"
	var clusterIDs []string
	for i, tail := range []string{"（甲）", "（乙）", "（丙）"} {
		type idRow struct {
			ID string `json:"id"`
		}
		rows, err := store.QueryMany[idRow](ctx, st,
			`CREATE memory SET scope = 'person', type = 'reference', status = 'candidate',
				content = $content, dedupe = $dedupe, origin = 'agent', importance = 0.5,
				created_at = time::now() RETURN type::string(id) AS id;`,
			map[string]any{
				"content": base + tail + " " + marker,
				"dedupe":  "kb-it-" + marker + "-" + tail,
			})
		if err != nil || len(rows) == 0 {
			t.Fatalf("seed cluster member %d: %v", i, err)
		}
		clusterIDs = append(clusterIDs, track(rows[0].ID))
	}

	// Tidy dry-run reports the cluster and does not mutate anything.
	planRes, err := svc.Call(ctx, "kb_tidy", actor, map[string]any{"apply": false})
	if err != nil {
		t.Fatalf("tidy dry-run: %v", err)
	}
	plan, ok := planRes.(map[string]any)
	if !ok || plan["apply"] != false {
		t.Fatalf("tidy dry-run result = %#v", planRes)
	}
	planClusters, ok := plan["clusters"].([]clusterView)
	if !ok {
		t.Fatalf("tidy dry-run clusters type = %T", plan["clusters"])
	}
	foundCluster := false
	for _, c := range planClusters {
		if containsAll(c.IDs, clusterIDs) {
			foundCluster = true
		}
	}
	if !foundCluster {
		t.Fatalf("tidy plan missing cluster %v: %+v", clusterIDs, planClusters)
	}

	// Tidy apply needs a reason.
	if _, err := svc.Call(ctx, "kb_tidy", actor, map[string]any{"apply": true}); err == nil {
		t.Fatal("tidy apply without reason accepted")
	}
	applyRes, err := svc.Call(ctx, "kb_tidy", actor, map[string]any{
		"apply": true, "reason": "集成测试：合并重复候选",
	})
	if err != nil {
		t.Fatalf("tidy apply: %v", err)
	}
	applied, ok := applyRes.(map[string]any)
	if !ok || applied["apply"] != true {
		t.Fatalf("tidy apply result = %#v", applyRes)
	}
	merged, ok := applied["merged"].([]map[string]any)
	if !ok || len(merged) == 0 {
		t.Fatalf("tidy apply merged = %#v", applied["merged"])
	}
	mergedFound := false
	for _, m := range merged {
		oldIDs, _ := m["old_ids"].([]string)
		if !containsAll(oldIDs, clusterIDs) {
			continue
		}
		mergedFound = true
		newID, _ := m["id"].(string)
		track(newID)
		for _, oldID := range clusterIDs {
			assertSuperseded(t, st, oldID, newID)
		}
	}
	if !mergedFound {
		t.Fatalf("tidy apply did not merge %v: %#v", clusterIDs, merged)
	}

	// Drop: a candidate is retired to stale; an adopted row refuses to drop.
	dropRes, err := svc.Call(ctx, "kb_propose", actor, map[string]any{
		"content": "集成测试待作废条目 " + marker, "type": "fact", "reason": "集成测试：生成待作废候选",
	})
	if err != nil {
		t.Fatalf("propose for drop: %v", err)
	}
	dropID := track(resultID(t, dropRes))
	if _, err := svc.Call(ctx, "kb_drop", actor, map[string]any{
		"id": dropID, "reason": "集成测试：作废候选",
	}); err != nil {
		t.Fatalf("drop candidate: %v", err)
	}
	listed, err := svc.Call(ctx, "kb_list", actor, map[string]any{"status": "stale", "limit": 500})
	if err != nil {
		t.Fatalf("list stale: %v", err)
	}
	listMap, _ := listed.(map[string]any)
	items, _ := listMap["items"].([]ItemView)
	droppedSeen := false
	for _, it := range items {
		if it.ID == dropID {
			droppedSeen = true
			if it.Status != "stale" {
				t.Fatalf("dropped item status = %q, want stale", it.Status)
			}
		}
	}
	if !droppedSeen {
		t.Fatalf("dropped item %s missing from stale list", dropID)
	}

	adoptRes, err := svc.Call(ctx, "kb_propose", actor, map[string]any{
		"content": "集成测试已入册记忆不可 drop " + marker, "type": "fact", "reason": "集成测试：生成已入册候选",
	})
	if err != nil {
		t.Fatalf("propose for adopt: %v", err)
	}
	adoptID := track(resultID(t, adoptRes))
	if _, err := svc.Call(ctx, "kb_adopt", actor, map[string]any{
		"id": adoptID, "reason": "集成测试：入册",
	}); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	if _, err := svc.Call(ctx, "kb_drop", actor, map[string]any{
		"id": adoptID, "reason": "集成测试：尝试作废已入册",
	}); err == nil || !strings.Contains(err.Error(), "不能 drop") {
		t.Fatalf("drop adopted err = %v, want refusal", err)
	}

	// Stale: capped age_days is echoed and the item list is well-formed.
	staleRes, err := svc.Call(ctx, "kb_stale", actor, map[string]any{"age_days": 9999})
	if err != nil {
		t.Fatalf("stale: %v", err)
	}
	staleMap, ok := staleRes.(map[string]any)
	if !ok || staleMap["age_days"] != 365 {
		t.Fatalf("stale result = %#v", staleRes)
	}
	if _, ok := staleMap["items"].([]ItemView); !ok {
		t.Fatalf("stale items type = %T", staleMap["items"])
	}

	// project_list returns the project created for this test.
	key := "kb-gov-it-" + marker
	projRes, err := svc.Call(ctx, "kb_project_save", actor, map[string]any{
		"key": key, "name": "治理集成项目", "description": "治理测试项目", "reason": "集成测试：创建项目",
	})
	if err != nil {
		t.Fatalf("project_save: %v", err)
	}
	project := resultProject(t, projRes)
	track(project.ID)
	listRes, err := svc.Call(ctx, "kb_project_list", actor, map[string]any{"limit": 500})
	if err != nil {
		t.Fatalf("project_list: %v", err)
	}
	listMap2, ok := listRes.(map[string]any)
	if !ok {
		t.Fatalf("project_list result = %#v", listRes)
	}
	projects, ok := listMap2["items"].([]projectView)
	if !ok {
		t.Fatalf("project_list items type = %T", listMap2["items"])
	}
	projectSeen := false
	for _, p := range projects {
		if p.ID == project.ID {
			projectSeen = true
		}
	}
	if !projectSeen {
		t.Fatalf("project %s missing from project_list", project.ID)
	}
}

func containsAll(have, want []string) bool {
	set := make(map[string]bool, len(have))
	for _, id := range have {
		set[id] = true
	}
	for _, id := range want {
		if !set[id] {
			return false
		}
	}
	return true
}
