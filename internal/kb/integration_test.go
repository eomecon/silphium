package kb

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/memory"
	"github.com/eomecon/silphium/internal/store"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过知识库集成测试（需要真库）")
	}
	ctx := context.Background()
	st, err := store.Open(ctx, store.Config{
		Endpoint:  endpoint,
		Username:  envOr("SILPHIUM_TEST_USER", "root"),
		Password:  envOr("SILPHIUM_TEST_PASS", "root"),
		Namespace: "silphium_test",
		Database:  "main",
	})
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close(context.Background()) })
	if _, err := st.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	return st
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func cleanupKBTest(t *testing.T, st *store.Store, sessionID, turnID string, ids []string) {
	t.Helper()
	ctx := context.Background()
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, err := store.QueryMany[map[string]any](ctx, st,
			`DELETE type::record($id);`, map[string]any{"id": id}); err != nil {
			t.Logf("清理记忆 %s 失败: %v", id, err)
		}
	}
	for _, q := range []struct {
		sql  string
		vars map[string]any
	}{
		{`DELETE kb_event WHERE session_id = $sid;`, map[string]any{"sid": sessionID}},
		{`DELETE type::record($id);`, map[string]any{"id": turnID}},
		{`DELETE type::record($id);`, map[string]any{"id": sessionID}},
	} {
		if q.vars["sid"] == "" || q.vars["id"] == "" {
			continue
		}
		if _, err := store.QueryMany[map[string]any](ctx, st, q.sql, q.vars); err != nil {
			t.Logf("清理测试记录失败: %v", err)
		}
	}
}

func assertSuperseded(t *testing.T, st *store.Store, oldID, newID string) {
	t.Helper()
	type row struct {
		Status string `json:"status"`
		Linked bool   `json:"linked"`
	}
	rows, err := store.QueryMany[row](context.Background(), st,
		`SELECT status, superseded_by = type::record($new) AS linked FROM type::record($id);`,
		map[string]any{"id": oldID, "new": newID})
	if err != nil {
		t.Fatalf("query superseded_by %s: %v", oldID, err)
	}
	if len(rows) == 0 || rows[0].Status != "stale" || !rows[0].Linked {
		t.Fatalf("%s superseded = %+v, want stale linked to %s", oldID, rows, newID)
	}
}

func resultID(t *testing.T, result any) string {
	t.Helper()
	m, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("result type = %T, want map[string]any", result)
	}
	id, _ := m["id"].(string)
	if id == "" {
		t.Fatalf("result missing id: %v", m)
	}
	return id
}

func resultItem(t *testing.T, result any) ItemView {
	t.Helper()
	m, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("result type = %T, want map[string]any", result)
	}
	item, ok := m["item"].(ItemView)
	if !ok {
		t.Fatalf("result missing item: %v", m)
	}
	return item
}

func TestKBGovernanceLifecycle(t *testing.T) {
	st := openTestStore(t)
	svc := New(st)
	ctx := context.Background()
	marker := strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "")
	session, err := st.CreateSession(ctx, "kb 集成测试", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	turn, err := st.AppendTurn(ctx, session.ID, "user", "集成测试对话", false)
	if err != nil {
		t.Fatalf("AppendTurn: %v", err)
	}
	sid, tid := session.ID, turn.ID
	actor := driver.Actor{SessionID: sid, TurnID: tid, BotKey: "kb-it"}

	var created []string
	t.Cleanup(func() { cleanupKBTest(t, st, sid, tid, created) })
	track := func(id string) string {
		created = append(created, id)
		return id
	}

	// propose → candidate with attribution and audit event
	content := "集成测试偏好：文档统一使用中文标点 " + marker
	res, err := svc.Call(ctx, "kb_propose", actor, map[string]any{
		"content": content, "scope": "person", "type": "preference", "reason": "集成测试",
	})
	if err != nil {
		t.Fatalf("propose: %v", err)
	}
	firstID := track(resultID(t, res))
	first := resultItem(t, res)
	if first.Status != "candidate" || first.Origin != "agent" {
		t.Fatalf("proposed item = %+v", first)
	}
	if first.SourceTurn != tid {
		t.Fatalf("source_turn = %q, want %q", first.SourceTurn, tid)
	}

	events, err := st.ListKBEvents(ctx, store.KBEventFilter{SessionID: sid, Kind: "propose"})
	if err != nil {
		t.Fatalf("ListKBEvents: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("propose events = %d, want 1", len(events))
	}
	ev := events[0]
	if ev.Origin != "chat" || ev.TurnID != tid || ev.BotKey != "kb-it" {
		t.Fatalf("propose event = %+v", ev)
	}
	if ev.Payload["reason"] != "集成测试" {
		t.Fatalf("propose event reason = %v", ev.Payload["reason"])
	}

	// adopt with rev check
	res, err = svc.Call(ctx, "kb_adopt", actor, map[string]any{
		"id": firstID, "rev": first.Rev, "reason": "集成测试入册",
	})
	if err != nil {
		t.Fatalf("adopt: %v", err)
	}
	adopted := resultItem(t, res)
	if adopted.Status != "adopted" || adopted.AdoptedBy != "agent:chat" || adopted.Rev <= first.Rev {
		t.Fatalf("adopted item = %+v", adopted)
	}

	// stale rev is rejected and logged as an error event without mutating
	if _, err := svc.Call(ctx, "kb_adopt", actor, map[string]any{
		"id": firstID, "rev": first.Rev, "reason": "过期版本",
	}); err == nil || !strings.Contains(err.Error(), "版本冲突") {
		t.Fatalf("stale rev adopt err = %v", err)
	}
	errEvents, err := st.ListKBEvents(ctx, store.KBEventFilter{SessionID: sid, Kind: "adopt_error"})
	if err != nil {
		t.Fatalf("ListKBEvents adopt_error: %v", err)
	}
	if len(errEvents) != 1 || errEvents[0].Outcome != "error" {
		t.Fatalf("adopt_error events = %+v", errEvents)
	}

	// edit: old row goes stale, new row is adopted
	editedContent := "集成测试偏好：文档统一使用全角中文标点 " + marker
	res, err = svc.Call(ctx, "kb_edit", actor, map[string]any{
		"id": firstID, "rev": adopted.Rev, "content": editedContent, "reason": "补充标点要求",
	})
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	editMap := res.(map[string]any)
	if editMap["previous_id"] != firstID {
		t.Fatalf("edit previous_id = %v, want %s", editMap["previous_id"], firstID)
	}
	editedID := track(editMap["id"].(string))
	if editedID == firstID {
		t.Fatal("edit must create a new row")
	}
	edited := resultItem(t, res)
	if edited.Status != "adopted" || edited.Content != editedContent {
		t.Fatalf("edited item = %+v", edited)
	}
	old, err := svc.mem.Get(ctx, firstID)
	if err != nil {
		t.Fatalf("get old after edit: %v", err)
	}
	if old.Status != "stale" {
		t.Fatalf("old after edit = %+v", old)
	}
	assertSuperseded(t, st, firstID, editedID)

	// pin / unpin / forget / restore
	res, err = svc.Call(ctx, "kb_pin", actor, map[string]any{"id": editedID, "reason": "常驻"})
	if err != nil {
		t.Fatalf("pin: %v", err)
	}
	if !resultItem(t, res).Pinned {
		t.Fatal("pin did not set pinned")
	}
	res, err = svc.Call(ctx, "kb_unpin", actor, map[string]any{"id": editedID, "reason": "取消常驻"})
	if err != nil {
		t.Fatalf("unpin: %v", err)
	}
	if resultItem(t, res).Pinned {
		t.Fatal("unpin did not clear pinned")
	}
	res, err = svc.Call(ctx, "kb_forget", actor, map[string]any{"id": editedID, "reason": "用户要求遗忘"})
	if err != nil {
		t.Fatalf("forget: %v", err)
	}
	if resultItem(t, res).Status != "deleted" {
		t.Fatalf("forget status = %q", resultItem(t, res).Status)
	}
	res, err = svc.Call(ctx, "kb_restore", actor, map[string]any{"id": editedID, "reason": "误删恢复"})
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if resultItem(t, res).Status != "adopted" {
		t.Fatalf("restore status = %q", resultItem(t, res).Status)
	}

	// record outcomes
	if _, err = svc.Call(ctx, "kb_record", actor, map[string]any{"id": editedID, "outcome": "ok", "note": "有用"}); err != nil {
		t.Fatalf("record ok: %v", err)
	}
	res, err = svc.Call(ctx, "kb_record", actor, map[string]any{"id": editedID, "outcome": "fail", "note": "过期"})
	if err != nil {
		t.Fatalf("record fail: %v", err)
	}
	recorded := resultItem(t, res)
	if recorded.OKCount != 1 || recorded.FailCount != 1 {
		t.Fatalf("outcome counters = ok:%d fail:%d", recorded.OKCount, recorded.FailCount)
	}

	// second memory + merge
	res, err = svc.Call(ctx, "kb_propose", actor, map[string]any{
		"content": "集成测试项目约定：提交信息用中文写清楚原因 " + marker,
		"scope":   "project", "type": "convention", "reason": "集成测试",
	})
	if err != nil {
		t.Fatalf("propose second: %v", err)
	}
	secondID := track(resultID(t, res))
	second := resultItem(t, res)
	if _, err = svc.Call(ctx, "kb_adopt", actor, map[string]any{
		"id": secondID, "rev": second.Rev, "reason": "集成测试入册",
	}); err != nil {
		t.Fatalf("adopt second: %v", err)
	}
	mergedContent := "集成测试项目约定：文档统一使用全角中文标点，提交信息用中文写清楚原因 " + marker
	res, err = svc.Call(ctx, "kb_merge", actor, map[string]any{
		"ids":     []any{editedID, secondID},
		"content": mergedContent,
		"reason":  "合并重复约定",
	})
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	mergeMap := res.(map[string]any)
	mergedID := track(mergeMap["id"].(string))
	merged := resultItem(t, res)
	if merged.Status != "adopted" || merged.Content != mergedContent {
		t.Fatalf("merged item = %+v", merged)
	}
	for _, oldID := range []string{editedID, secondID} {
		it, err := svc.mem.Get(ctx, oldID)
		if err != nil {
			t.Fatalf("get %s after merge: %v", oldID, err)
		}
		if it.Status != "stale" {
			t.Fatalf("%s after merge = %+v", oldID, it)
		}
		assertSuperseded(t, st, oldID, mergedID)
	}

	// read tools: get / search / list / events / stats
	res, err = svc.Call(ctx, "kb_get", actor, map[string]any{"id": mergedID})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if resultItem(t, res).ID != mergedID {
		t.Fatalf("get id = %s", resultItem(t, res).ID)
	}
	res, err = svc.Call(ctx, "kb_search", actor, map[string]any{"query": "中文标点", "limit": 20})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	searchMap := res.(map[string]any)
	found := false
	for _, it := range searchMap["items"].([]ItemView) {
		if it.ID == mergedID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("search did not return merged row %s", mergedID)
	}
	res, err = svc.Call(ctx, "kb_list", actor, map[string]any{"status": "adopted", "scope": "project", "limit": 500})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	listMap := res.(map[string]any)
	if _, ok := listMap["items"].([]ItemView); !ok {
		t.Fatalf("list items type = %T", listMap["items"])
	}

	res, err = svc.Call(ctx, "kb_events", actor, map[string]any{"target_id": editedID, "limit": 50})
	if err != nil {
		t.Fatalf("events tool: %v", err)
	}
	eventsMap := res.(map[string]any)
	if eventsMap["count"].(int) < 6 {
		t.Fatalf("edited row events count = %v", eventsMap["count"])
	}
	evList := eventsMap["events"].([]EventView)
	kinds := map[string]int{}
	for _, e := range evList {
		kinds[e.Kind]++
	}
	for _, want := range []string{"merge", "pin", "unpin", "forget", "restore", "record"} {
		if kinds[want] == 0 {
			t.Fatalf("edited row missing %s event: %v", want, kinds)
		}
	}

	res, err = svc.Call(ctx, "kb_stats", actor, map[string]any{"days": 1})
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	statsMap := res.(map[string]any)
	memStats, ok := statsMap["memory"].(memory.GovernanceStats)
	if !ok {
		t.Fatalf("stats memory type = %T", statsMap["memory"])
	}
	if memStats.OK < 1 || memStats.Fail < 1 || memStats.Total < 1 {
		t.Fatalf("stats memory = %+v", memStats)
	}
	summary, ok := statsMap["events"].(eventSummary)
	if !ok {
		t.Fatalf("stats events type = %T", statsMap["events"])
	}
	if summary.ByOrigin["chat"] < 1 || summary.ByKind["propose"] < 2 || summary.ByKind["merge"] < 1 {
		t.Fatalf("stats events = %+v", summary)
	}
}
