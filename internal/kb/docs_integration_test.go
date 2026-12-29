package kb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/store"
)

func resultDoc(t *testing.T, result any) docView {
	t.Helper()
	m, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("result type = %T, want map[string]any", result)
	}
	item, ok := m["item"].(docView)
	if !ok {
		t.Fatalf("result missing doc item: %v", m)
	}
	return item
}

func resultAttach(t *testing.T, result any) attachView {
	t.Helper()
	m, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("result type = %T, want map[string]any", result)
	}
	item, ok := m["attach"].(attachView)
	if !ok {
		item, ok = m["item"].(attachView)
	}
	if !ok {
		t.Fatalf("result missing attach item: %v", m)
	}
	return item
}

func resultProject(t *testing.T, result any) projectView {
	t.Helper()
	m, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("result type = %T, want map[string]any", result)
	}
	item, ok := m["item"].(projectView)
	if !ok {
		t.Fatalf("result missing project item: %v", m)
	}
	return item
}

func TestKBDocsAttachmentsProjectsLifecycle(t *testing.T) {
	st := openTestStore(t)
	svc := New(st)
	ctx := context.Background()
	marker := strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "")
	session, err := st.CreateSession(ctx, "kb 文档集成测试", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	turn, err := st.AppendTurn(ctx, session.ID, "user", "文档集成测试对话", false)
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

	// project create / get / update / stale rev
	projectKey := "kb-doc-it-" + marker
	projectRes, err := svc.Call(ctx, "kb_project_save", actor, map[string]any{
		"key": projectKey, "name": "文档集成项目", "description": "项目级知识",
		"path": "/tmp/kb-doc-it", "reason": "创建集成测试项目",
	})
	if err != nil {
		t.Fatalf("project_save create: %v", err)
	}
	project := resultProject(t, projectRes)
	track(project.ID)
	if project.Rev != 1 || project.Key != projectKey {
		t.Fatalf("created project = %+v", project)
	}
	gotProjectRes, err := svc.Call(ctx, "kb_project_get", actor, map[string]any{"key": projectKey})
	if err != nil {
		t.Fatalf("project_get: %v", err)
	}
	if got := resultProject(t, gotProjectRes); got.ID != project.ID {
		t.Fatalf("project_get id = %q, want %q", got.ID, project.ID)
	}
	updProjectRes, err := svc.Call(ctx, "kb_project_save", actor, map[string]any{
		"key": projectKey, "description": "更新后的项目描述", "rev": project.Rev,
		"reason": "更新项目描述",
	})
	if err != nil {
		t.Fatalf("project_save update: %v", err)
	}
	if got := resultProject(t, updProjectRes); got.Rev != 2 || got.Description != "更新后的项目描述" {
		t.Fatalf("updated project = %+v", got)
	}
	if _, err := svc.Call(ctx, "kb_project_save", actor, map[string]any{
		"key": projectKey, "description": "旧 rev 覆盖", "rev": project.Rev,
		"reason": "故意使用旧版本",
	}); err == nil || !strings.Contains(err.Error(), "版本冲突") {
		t.Fatalf("stale project update err = %v, want 版本冲突", err)
	}

	// doc create / get / search / list / update / rev conflict
	docTitle := "部署手册 " + marker
	docBody := "发版前必须运行 make check，并检查部署清单。" + marker
	docRes, err := svc.Call(ctx, "kb_doc_save", actor, map[string]any{
		"title": docTitle, "body": docBody, "project": projectKey,
		"tags": []string{"Ops", "ops", "release"}, "reason": "创建部署文档",
	})
	if err != nil {
		t.Fatalf("doc_save create: %v", err)
	}
	doc := resultDoc(t, docRes)
	track(doc.ID)
	if doc.Rev != 1 || doc.Version != 1 || doc.Status != "adopted" || doc.Scope != "project" {
		t.Fatalf("created doc = %+v", doc)
	}
	if doc.ProjectID != project.ID {
		t.Fatalf("doc project = %q, want %q", doc.ProjectID, project.ID)
	}
	if len(doc.Tags) != 2 || doc.Tags[0] != "ops" || doc.Tags[1] != "release" {
		t.Fatalf("doc tags = %v", doc.Tags)
	}
	gotDocRes, err := svc.Call(ctx, "kb_doc_get", actor, map[string]any{"id": doc.ID})
	if err != nil {
		t.Fatalf("doc_get: %v", err)
	}
	if got := resultDoc(t, gotDocRes); got.Title != docTitle || got.Body != docBody {
		t.Fatalf("doc_get = %+v", got)
	}
	searchRes, err := svc.Call(ctx, "kb_doc_search", actor, map[string]any{
		"query": "部署手册", "project": projectKey,
	})
	if err != nil {
		t.Fatalf("doc_search: %v", err)
	}
	if !containsDocID(searchRes, doc.ID) {
		t.Fatalf("doc_search missing %s: %+v", doc.ID, searchRes)
	}
	listRes, err := svc.Call(ctx, "kb_doc_list", actor, map[string]any{"project": projectKey})
	if err != nil {
		t.Fatalf("doc_list: %v", err)
	}
	if !containsDocID(listRes, doc.ID) {
		t.Fatalf("doc_list missing %s: %+v", doc.ID, listRes)
	}
	updDocRes, err := svc.Call(ctx, "kb_doc_save", actor, map[string]any{
		"id": doc.ID, "body": docBody + "\n补充：先备份。", "rev": doc.Rev,
		"reason": "补充部署步骤",
	})
	if err != nil {
		t.Fatalf("doc_save update: %v", err)
	}
	updated := resultDoc(t, updDocRes)
	if updated.Rev != 2 || updated.Version != 2 || !strings.Contains(updated.Body, "先备份") {
		t.Fatalf("updated doc = %+v", updated)
	}
	if _, err := svc.Call(ctx, "kb_doc_save", actor, map[string]any{
		"id": doc.ID, "title": "旧版本标题", "rev": doc.Rev, "reason": "故意旧版本",
	}); err == nil || !strings.Contains(err.Error(), "版本冲突") {
		t.Fatalf("stale doc update err = %v, want 版本冲突", err)
	}

	// near-duplicate doc conflict pair
	dupRes, err := svc.Call(ctx, "kb_doc_save", actor, map[string]any{
		"title": docTitle + "副本", "body": updated.Body, "project": projectKey,
		"reason": "创建近义文档用于冲突检测",
	})
	if err != nil {
		t.Fatalf("doc_save duplicate: %v", err)
	}
	dup := resultDoc(t, dupRes)
	track(dup.ID)
	confRes, err := svc.Call(ctx, "kb_conflicts", actor, nil)
	if err != nil {
		t.Fatalf("conflicts: %v", err)
	}
	if !hasDocConflict(confRes, doc.ID, dup.ID) {
		t.Fatalf("conflicts missing doc pair %s/%s: %+v", doc.ID, dup.ID, confRes)
	}

	// attachment import / get / list
	dir := t.TempDir()
	attPath := filepath.Join(dir, "deploy.md")
	attContent := "发版流程附件内容，唯一标记 " + marker
	if err := os.WriteFile(attPath, []byte(attContent), 0o644); err != nil {
		t.Fatalf("write attachment: %v", err)
	}
	attRes, err := svc.Call(ctx, "kb_attach_import", actor, map[string]any{
		"path": attPath, "project": projectKey, "reason": "导入部署附件",
	})
	if err != nil {
		t.Fatalf("attach_import: %v", err)
	}
	att := resultAttach(t, attRes)
	attMap := attRes.(map[string]any)
	attDoc, ok := attMap["doc"].(docView)
	if !ok || attDoc.ID == "" {
		t.Fatalf("attach_import missing doc: %+v", attRes)
	}
	track(att.ID)
	track(attDoc.ID)
	sum := sha256.Sum256([]byte(attContent))
	if att.SHA256 != hex.EncodeToString(sum[:]) || att.Size != len(attContent) || att.DocID != attDoc.ID {
		t.Fatalf("attach = %+v, doc = %+v", att, attDoc)
	}
	if att.Name != "deploy.md" || !strings.HasPrefix(att.Mime, "text/") {
		t.Fatalf("attach name/mime = %q %q", att.Name, att.Mime)
	}
	if !strings.Contains(attDoc.Body, attContent) || attDoc.ProjectID != project.ID {
		t.Fatalf("attachment doc = %+v", attDoc)
	}
	attSearch, err := svc.Call(ctx, "kb_doc_search", actor, map[string]any{
		"query": "唯一标记", "project": projectKey,
	})
	if err != nil {
		t.Fatalf("doc_search attachment: %v", err)
	}
	if !containsDocID(attSearch, attDoc.ID) {
		t.Fatalf("attachment doc not searchable: %+v", attSearch)
	}
	gotAttRes, err := svc.Call(ctx, "kb_attach_get", actor, map[string]any{"id": att.ID})
	if err != nil {
		t.Fatalf("attach_get: %v", err)
	}
	if got := resultAttach(t, gotAttRes); got.SHA256 != att.SHA256 {
		t.Fatalf("attach_get = %+v", got)
	}
	attListRes, err := svc.Call(ctx, "kb_attach_list", actor, map[string]any{"doc_id": attDoc.ID})
	if err != nil {
		t.Fatalf("attach_list: %v", err)
	}
	if !containsAttachID(attListRes, att.ID) {
		t.Fatalf("attach_list missing %s: %+v", att.ID, attListRes)
	}
	secretPath := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("password: hunter2"), 0o600); err != nil {
		t.Fatalf("write secret file: %v", err)
	}
	if _, err := svc.Call(ctx, "kb_attach_import", actor, map[string]any{
		"path": secretPath, "reason": "尝试导入含密钥文件",
	}); err == nil || !strings.Contains(err.Error(), "密钥") {
		t.Fatalf("secret attachment err = %v, want secret rejection", err)
	}

	// doc soft delete / restore, shared event vocabulary
	forgetRes, err := svc.Call(ctx, "kb_doc_forget", actor, map[string]any{
		"id": doc.ID, "rev": updated.Rev, "reason": "文档暂时下线",
	})
	if err != nil {
		t.Fatalf("doc_forget: %v", err)
	}
	forgotten := resultDoc(t, forgetRes)
	if forgotten.Status != "deleted" || forgotten.DeletedAt == nil || forgotten.Rev != 3 {
		t.Fatalf("forgotten doc = %+v", forgotten)
	}
	emptySearch, err := svc.Call(ctx, "kb_doc_search", actor, map[string]any{
		"query": "部署手册", "project": projectKey,
	})
	if err != nil {
		t.Fatalf("doc_search after forget: %v", err)
	}
	if containsDocID(emptySearch, doc.ID) {
		t.Fatalf("deleted doc still in default search: %+v", emptySearch)
	}
	deletedList, err := svc.Call(ctx, "kb_doc_list", actor, map[string]any{
		"status": "deleted", "project": projectKey,
	})
	if err != nil {
		t.Fatalf("doc_list deleted: %v", err)
	}
	if !containsDocID(deletedList, doc.ID) {
		t.Fatalf("deleted doc missing from deleted list: %+v", deletedList)
	}
	restoreRes, err := svc.Call(ctx, "kb_doc_restore", actor, map[string]any{
		"id": doc.ID, "rev": forgotten.Rev, "reason": "恢复文档",
	})
	if err != nil {
		t.Fatalf("doc_restore: %v", err)
	}
	if restored := resultDoc(t, restoreRes); restored.Status != "adopted" || restored.DeletedAt != nil || restored.Rev != 4 {
		t.Fatalf("restored doc = %+v", restored)
	}

	// stats + events use the same attribution fields for docs/docs/attachments/projects
	statsRes, err := svc.Call(ctx, "kb_stats", actor, map[string]any{"days": 7})
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	statsMap := statsRes.(map[string]any)
	docStats, ok := statsMap["docs"].(store.KBDocStats)
	if !ok || docStats.Total < 2 || docStats.ByStatus["adopted"] < 2 {
		t.Fatalf("doc stats = %#v", statsMap["docs"])
	}
	if attStats, ok := statsMap["attachments"].(store.KBAttachStats); !ok || attStats.Total < 1 {
		t.Fatalf("attach stats = %#v", statsMap["attachments"])
	}
	if projStats, ok := statsMap["projects"].(store.KBProjectStats); !ok || projStats.Total < 1 {
		t.Fatalf("project stats = %#v", statsMap["projects"])
	}

	events, err := st.ListKBEvents(ctx, store.KBEventFilter{SessionID: sid, Limit: 500})
	if err != nil {
		t.Fatalf("ListKBEvents: %v", err)
	}
	wantKinds := []string{
		"project_save", "project_get", "doc_save", "doc_search", "doc_get",
		"doc_list", "attach_import", "attach_get", "attach_list",
		"doc_forget", "doc_restore", "conflicts",
	}
	gotKinds := map[string]bool{}
	for _, ev := range events {
		gotKinds[ev.Kind] = true
		if ev.SessionID != sid || ev.TurnID != tid || ev.Origin != "chat" || ev.BotKey != "kb-it" {
			t.Fatalf("event attribution = %+v", ev)
		}
		if ev.Kind == "doc_save" && ev.Payload["reason"] == nil {
			t.Fatalf("doc_save event missing reason payload: %+v", ev.Payload)
		}
	}
	for _, kind := range wantKinds {
		if !gotKinds[kind] {
			t.Errorf("missing event kind %q", kind)
		}
	}
	for _, ev := range events {
		if ev.Kind == "doc_save" && ev.Tool != "kb_doc_save" {
			t.Fatalf("doc_save tool = %q", ev.Tool)
		}
	}
}

func containsDocID(result any, id string) bool {
	m, ok := result.(map[string]any)
	if !ok {
		return false
	}
	items, ok := m["items"].([]docView)
	if !ok {
		if raw, ok := m["items"].([]any); ok {
			for _, item := range raw {
				if d, ok := item.(docView); ok && d.ID == id {
					return true
				}
			}
		}
		return false
	}
	for _, item := range items {
		if item.ID == id {
			return true
		}
	}
	return false
}

func containsAttachID(result any, id string) bool {
	m, ok := result.(map[string]any)
	if !ok {
		return false
	}
	items, ok := m["items"].([]attachView)
	if !ok {
		return false
	}
	for _, item := range items {
		if item.ID == id {
			return true
		}
	}
	return false
}

func hasDocConflict(result any, aID, bID string) bool {
	m, ok := result.(map[string]any)
	if !ok {
		return false
	}
	items, ok := m["conflicts"].([]conflictView)
	if !ok {
		return false
	}
	for _, item := range items {
		if item.Kind == "doc" && ((item.AID == aID && item.BID == bID) || (item.AID == bID && item.BID == aID)) {
			return true
		}
	}
	return false
}

func TestKBDocMutationCap(t *testing.T) {
	st := openTestStore(t)
	svc := New(st)
	ctx := context.Background()
	session, err := st.CreateSession(ctx, "kb 文档配额测试", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	turn, err := st.AppendTurn(ctx, session.ID, "user", "文档配额测试", false)
	if err != nil {
		t.Fatalf("AppendTurn: %v", err)
	}
	actor := driver.Actor{SessionID: session.ID, TurnID: turn.ID, BotKey: "kb-it"}
	var created []string
	t.Cleanup(func() { cleanupKBTest(t, st, session.ID, turn.ID, created) })

	for i := 0; i < maxMutationsPerTurn; i++ {
		res, err := svc.Call(ctx, "kb_doc_save", actor, map[string]any{
			"title": "配额文档 " + string(rune('A'+i)), "reason": "批量写入配额测试",
		})
		if err != nil {
			t.Fatalf("doc %d: %v", i, err)
		}
		created = append(created, resultDoc(t, res).ID)
	}
	_, err = svc.Call(ctx, "kb_doc_save", actor, map[string]any{
		"title": "超限文档", "reason": "超出单轮配额",
	})
	if err == nil || !strings.Contains(err.Error(), "单轮治理变更已达上限") {
		t.Fatalf("cap error = %v, want 单轮治理变更已达上限", err)
	}
}

// TestSearchDocsForInjection checks the automatic-injection search: active
// documents come back as clipped snippets, deleted ones drop out, and blank or
// punctuation-only queries never touch the index.
func TestSearchDocsForInjection(t *testing.T) {
	st := openTestStore(t)
	svc := New(st)
	ctx := context.Background()
	marker := strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "")
	session, err := st.CreateSession(ctx, "kb 注入检索集成测试", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	turn, err := st.AppendTurn(ctx, session.ID, "user", "注入检索对话", false)
	if err != nil {
		t.Fatalf("AppendTurn: %v", err)
	}
	sid, tid := session.ID, turn.ID
	actor := driver.Actor{SessionID: sid, TurnID: tid, BotKey: "kb-it"}
	var created []string
	t.Cleanup(func() { cleanupKBTest(t, st, sid, tid, created) })

	title := "注入检索手册 " + marker
	body := strings.Repeat("开场铺垫。", 200) + "部署前必须运行 make check 并核对清单。" + marker
	res, err := svc.Call(ctx, "kb_doc_save", actor, map[string]any{
		"title": title, "body": body, "reason": "创建注入检索测试文档",
	})
	if err != nil {
		t.Fatalf("doc_save: %v", err)
	}
	doc := resultDoc(t, res)
	created = append(created, doc.ID)

	hits, err := svc.SearchDocs(ctx, "注入检索手册 "+marker, 0)
	if err != nil {
		t.Fatalf("SearchDocs: %v", err)
	}
	found := false
	for _, hit := range hits {
		if hit.ID != doc.ID {
			continue
		}
		found = true
		if hit.Title != title {
			t.Fatalf("hit title = %q, want %q", hit.Title, title)
		}
		if n := utf8.RuneCountInString(hit.Content); n > docInjectSnippetRunes {
			t.Fatalf("snippet is %d runes, want <= %d", n, docInjectSnippetRunes)
		}
		if !strings.Contains(hit.Content, marker) {
			t.Fatalf("snippet lost the matched tail: %q", hit.Content)
		}
	}
	if !found {
		t.Fatalf("SearchDocs missing %s: %+v", doc.ID, hits)
	}

	if got, err := svc.SearchDocs(ctx, "???", 0); err != nil || len(got) != 0 {
		t.Fatalf("punctuation query = %+v, %v; want empty nil", got, err)
	}

	if _, err := svc.Call(ctx, "kb_doc_forget", actor, map[string]any{
		"id": doc.ID, "reason": "软删除以验证注入不召回",
	}); err != nil {
		t.Fatalf("doc_forget: %v", err)
	}
	hits, err = svc.SearchDocs(ctx, "注入检索手册 "+marker, 0)
	if err != nil {
		t.Fatalf("SearchDocs after forget: %v", err)
	}
	for _, hit := range hits {
		if hit.ID == doc.ID {
			t.Fatalf("deleted doc %s was still injected", doc.ID)
		}
	}
}
