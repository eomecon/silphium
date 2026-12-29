package kb

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/kbchunk"
	"github.com/eomecon/silphium/internal/store"
)

func searchResult(t *testing.T, res any) (items []docView, hits []docHitView, counts map[string]any) {
	t.Helper()
	m, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("search result = %T, want map[string]any", res)
	}
	rawItems, ok := m["items"].([]docView)
	if !ok {
		t.Fatalf("search items = %T, want []docView", m["items"])
	}
	rawHits, ok := m["hits"].([]docHitView)
	if !ok {
		t.Fatalf("search hits = %T, want []docHitView", m["hits"])
	}
	return rawItems, rawHits, m
}

func TestKBDocChunksSearchLifecycle(t *testing.T) {
	st := openTestStore(t)
	svc := New(st)
	ctx := context.Background()
	marker := strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "")
	uniqueProjectKey := "chunk-" + marker

	session, err := st.CreateSession(ctx, "kb chunk 集成测试", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	turn, err := st.AppendTurn(ctx, session.ID, "user", "文档分块测试对话", false)
	if err != nil {
		t.Fatalf("AppendTurn: %v", err)
	}
	actor := driver.Actor{SessionID: session.ID, TurnID: turn.ID, BotKey: "kb-chunk-test"}
	var created []string
	t.Cleanup(func() {
		for _, id := range created {
			_, _ = store.QueryMany[map[string]any](ctx, st,
				`DELETE doc_chunk WHERE doc = type::record($id);`, map[string]any{"id": id})
		}
		cleanupKBTest(t, st, session.ID, turn.ID, created)
	})

	// The zh analyzer splits letters from digits, so tokens must differ in
	// their alphabetic part or OR-ing terms would match on digits alone.
	suffix := strings.Map(func(r rune) rune { return 'a' + (r - '0') }, marker)

	// --- long markdown body (> old 20000-rune cap) --------------------------
	lateToken := "silphiumchunktoken" + suffix
	lateHeading := "尾声" + marker
	var b strings.Builder
	b.WriteString("# 总览\n\n")
	b.WriteString("这是一份用于验证分块检索的长文档。\n\n")
	for i := 0; i < 240; i++ {
		fmt.Fprintf(&b, "## 第 %d 节\n\n", i)
		b.WriteString(strings.Repeat("这是章节正文，混合 English words 与中文标点。", 3))
		b.WriteString("\n\n")
	}
	fmt.Fprintf(&b, "## %s\n\n", lateHeading)
	fmt.Fprintf(&b, "只有这一段包含特殊令牌 %s 以及中文 星辰海兔令牌。\n", lateToken)
	longBody := b.String()
	if n := len([]rune(longBody)); n <= 20000 {
		t.Fatalf("test body only %d runes, want > 20000", n)
	}

	docTitle := "分块检索文档 " + marker
	createdRes, err := svc.Call(ctx, "kb_doc_save", actor, map[string]any{
		"title": docTitle, "body": longBody, "scope": "person", "reason": "分块长文测试",
	})
	if err != nil {
		t.Fatalf("doc_save long body: %v", err)
	}
	doc := resultDoc(t, createdRes)
	created = append(created, doc.ID)

	chunks, err := st.ListKBDocChunks(ctx, doc.ID)
	if err != nil {
		t.Fatalf("ListKBDocChunks: %v", err)
	}
	if len(chunks) < 10 {
		t.Fatalf("long doc has %d chunks, want many", len(chunks))
	}
	maxRunes := 0
	for i, c := range chunks {
		if c.Index != i {
			t.Fatalf("chunk %d index = %d", i, c.Index)
		}
		if c.DocID != doc.ID {
			t.Fatalf("chunk %d parent = %q, want %q", i, c.DocID, doc.ID)
		}
		if n := len([]rune(c.Text)); n > maxRunes {
			maxRunes = n
		}
		if n := len([]rune(c.Text)); n > kbchunk.DefaultMaxRunes {
			t.Fatalf("chunk %d has %d runes > cap %d", i, n, kbchunk.DefaultMaxRunes)
		}
	}
	if maxRunes == 0 {
		t.Fatal("all chunks empty")
	}

	// --- search hits the chunk and carries its parent ------------------------
	searchRes, err := svc.Call(ctx, "kb_doc_search", actor, map[string]any{
		"query": lateToken, "scope": "person", "limit": 5,
	})
	if err != nil {
		t.Fatalf("doc_search chunk: %v", err)
	}
	items, hits, m := searchResult(t, searchRes)
	if !containsDocID(searchRes, doc.ID) {
		t.Fatalf("doc_search missing parent doc %s: %+v", doc.ID, items)
	}
	var matched *docHitView
	for i := range hits {
		if hits[i].Match == "chunk" && hits[i].DocID == doc.ID {
			matched = &hits[i]
			break
		}
	}
	if matched == nil {
		t.Fatalf("no chunk hit with parent %s: %+v", doc.ID, hits)
	}
	if matched.ChunkID == "" || matched.Index == nil || matched.Offset == nil {
		t.Fatalf("chunk hit missing location fields: %+v", *matched)
	}
	if matched.Heading != lateHeading {
		t.Fatalf("chunk heading = %q, want %q", matched.Heading, lateHeading)
	}
	if !strings.Contains(matched.Text, lateToken) || len([]rune(matched.Text)) > kbchunk.DefaultMaxRunes {
		t.Fatalf("chunk text = %q", matched.Text)
	}
	rs := []rune(longBody)
	if *matched.Offset < 0 || *matched.Offset+len([]rune(matched.Text)) > len(rs) {
		t.Fatalf("offset %d out of body range %d", *matched.Offset, len(rs))
	}
	if got := string(rs[*matched.Offset : *matched.Offset+len([]rune(matched.Text))]); got != matched.Text {
		t.Fatalf("chunk text does not match body at rune offset %d", *matched.Offset)
	}
	if m["hit_count"].(int) == 0 {
		t.Fatalf("hidden hit_count = 0: %+v", m)
	}
	if m["hits"].([]docHitView)[0].DocID == "" {
		t.Fatalf("hit missing parent doc id: %+v", m["hits"])
	}

	// Chinese token also matches a chunk.
	cnRes, err := svc.Call(ctx, "kb_doc_search", actor, map[string]any{
		"query": "星辰海兔令牌", "scope": "person", "limit": 5,
	})
	if err != nil {
		t.Fatalf("doc_search chinese token: %v", err)
	}
	if !containsDocID(cnRes, doc.ID) {
		t.Fatalf("chinese token did not hit doc %s", doc.ID)
	}

	// Title-only search still finds the doc and reports a title hit.
	titleRes, err := svc.Call(ctx, "kb_doc_search", actor, map[string]any{
		"query": docTitle, "scope": "person", "limit": 5,
	})
	if err != nil {
		t.Fatalf("doc_search title: %v", err)
	}
	_, titleHits, _ := searchResult(t, titleRes)
	titleMatched := false
	for _, h := range titleHits {
		if h.DocID == doc.ID && h.Match == "title" {
			titleMatched = true
			break
		}
	}
	if !titleMatched {
		t.Fatalf("title hit missing for %s: %+v", doc.ID, titleHits)
	}

	// --- update replaces chunks ---------------------------------------------
	newToken := "updatedchunktoken" + suffix
	updatedBody := "## 新版本文档\n\n更新后的正文只包含 " + newToken + "。\n"
	updRes, err := svc.Call(ctx, "kb_doc_save", actor, map[string]any{
		"id": doc.ID, "rev": doc.Rev, "body": updatedBody, "reason": "替换正文",
	})
	if err != nil {
		t.Fatalf("doc_save update: %v", err)
	}
	doc = resultDoc(t, updRes)
	chunks, err = st.ListKBDocChunks(ctx, doc.ID)
	if err != nil {
		t.Fatalf("ListKBDocChunks after update: %v", err)
	}
	if len(chunks) != 1 || !strings.Contains(chunks[0].Text, newToken) {
		t.Fatalf("chunks after update = %+v", chunks)
	}
	oldSearch, err := svc.Call(ctx, "kb_doc_search", actor, map[string]any{
		"query": lateToken, "scope": "person", "limit": 5,
	})
	if err != nil {
		t.Fatalf("doc_search old token: %v", err)
	}
	if containsDocID(oldSearch, doc.ID) {
		t.Fatalf("old token still hits after update")
	}
	newSearch, err := svc.Call(ctx, "kb_doc_search", actor, map[string]any{
		"query": newToken, "scope": "person", "limit": 5,
	})
	if err != nil {
		t.Fatalf("doc_search new token: %v", err)
	}
	if !containsDocID(newSearch, doc.ID) {
		t.Fatalf("new token does not hit after update")
	}

	// --- forget deletes chunks; restore rebuilds them ------------------------
	if _, err := svc.Call(ctx, "kb_doc_forget", actor, map[string]any{
		"id": doc.ID, "reason": "遗忘测试",
	}); err != nil {
		t.Fatalf("doc_forget: %v", err)
	}
	chunks, err = st.ListKBDocChunks(ctx, doc.ID)
	if err != nil {
		t.Fatalf("ListKBDocChunks after forget: %v", err)
	}
	if len(chunks) != 0 {
		t.Fatalf("forgotten doc still has %d chunks", len(chunks))
	}
	afterForget, err := svc.Call(ctx, "kb_doc_search", actor, map[string]any{
		"query": newToken, "scope": "person", "limit": 5,
	})
	if err != nil {
		t.Fatalf("doc_search after forget: %v", err)
	}
	if containsDocID(afterForget, doc.ID) {
		t.Fatalf("forgotten doc still searchable")
	}
	if _, err := svc.Call(ctx, "kb_doc_restore", actor, map[string]any{
		"id": doc.ID, "reason": "恢复测试",
	}); err != nil {
		t.Fatalf("doc_restore: %v", err)
	}
	chunks, err = st.ListKBDocChunks(ctx, doc.ID)
	if err != nil {
		t.Fatalf("ListKBDocChunks after restore: %v", err)
	}
	if len(chunks) != 1 {
		t.Fatalf("restored doc has %d chunks, want 1", len(chunks))
	}
	afterRestore, err := svc.Call(ctx, "kb_doc_search", actor, map[string]any{
		"query": newToken, "scope": "person", "limit": 5,
	})
	if err != nil {
		t.Fatalf("doc_search after restore: %v", err)
	}
	if !containsDocID(afterRestore, doc.ID) {
		t.Fatalf("restored doc not searchable")
	}

	// --- attachment import is chunked into the same table --------------------
	dir := t.TempDir()
	attachToken := "attachchunktoken" + suffix
	attachPath := filepath.Join(dir, "notes.md")
	attachBody := "# 附件标题\n\n" + strings.Repeat("附件正文。", 120) + "\n\n## 附件末尾\n\n包含 " + attachToken + "。\n"
	if err := os.WriteFile(attachPath, []byte(attachBody), 0o600); err != nil {
		t.Fatalf("write attach: %v", err)
	}
	attRes, err := svc.Call(ctx, "kb_attach_import", actor, map[string]any{
		"path": attachPath, "reason": "附件分块测试",
	})
	if err != nil {
		t.Fatalf("attach_import: %v", err)
	}
	attMap, ok := attRes.(map[string]any)
	if !ok {
		t.Fatalf("attach result = %T", attRes)
	}
	attDoc, ok := attMap["doc"].(docView)
	if !ok {
		t.Fatalf("attach result missing doc: %+v", attMap)
	}
	created = append(created, attDoc.ID)
	attChunks, err := st.ListKBDocChunks(ctx, attDoc.ID)
	if err != nil {
		t.Fatalf("ListKBDocChunks attach: %v", err)
	}
	if len(attChunks) < 2 {
		t.Fatalf("attachment produced %d chunks, want >= 2", len(attChunks))
	}
	attSearch, err := svc.Call(ctx, "kb_doc_search", actor, map[string]any{
		"query": attachToken, "limit": 5,
	})
	if err != nil {
		t.Fatalf("doc_search attach: %v", err)
	}
	_, attHits, _ := searchResult(t, attSearch)
	attMatched := false
	for _, h := range attHits {
		if h.Match == "chunk" && h.DocID == attDoc.ID && strings.Contains(h.Text, attachToken) {
			attMatched = true
			break
		}
	}
	if !attMatched {
		t.Fatalf("attachment chunk hit missing for %s: %+v", attDoc.ID, attHits)
	}

	// --- project/scope filters apply to chunk hits ---------------------------
	if _, err := svc.Call(ctx, "kb_project_save", actor, map[string]any{
		"key": uniqueProjectKey, "name": "分块项目", "reason": "分块过滤测试",
	}); err != nil {
		t.Fatalf("project_save: %v", err)
	}
	projToken := "projectchunktoken" + suffix
	projRes, err := svc.Call(ctx, "kb_doc_save", actor, map[string]any{
		"title": "项目文档 " + marker, "body": "## 项目\n\n包含 " + projToken + "。",
		"scope": "project", "project": uniqueProjectKey, "reason": "项目分块测试",
	})
	if err != nil {
		t.Fatalf("doc_save project: %v", err)
	}
	projDoc := resultDoc(t, projRes)
	created = append(created, projDoc.ID)
	inProject, err := svc.Call(ctx, "kb_doc_search", actor, map[string]any{
		"query": projToken, "project": uniqueProjectKey, "limit": 5,
	})
	if err != nil {
		t.Fatalf("doc_search project: %v", err)
	}
	if !containsDocID(inProject, projDoc.ID) {
		t.Fatalf("project filter missed %s", projDoc.ID)
	}
	wrongScope, err := svc.Call(ctx, "kb_doc_search", actor, map[string]any{
		"query": projToken, "scope": "person", "limit": 5,
	})
	if err != nil {
		t.Fatalf("doc_search wrong scope: %v", err)
	}
	if containsDocID(wrongScope, projDoc.ID) {
		t.Fatalf("scope filter leaked project doc")
	}

	// --- legacy docs (created without chunks) are backfilled on search --------
	legacyToken := "legacybackfilltoken" + suffix
	legacyID := "doc:legacy" + marker
	legacy, err := st.CreateKBDoc(ctx, store.KBDoc{
		ID: legacyID, Title: "老库文档 " + marker,
		Body:  "老库正文没有分块记录，包含 " + legacyToken + "。",
		Scope: "person", UpdatedBy: "test",
	})
	if err != nil {
		t.Fatalf("CreateKBDoc legacy: %v", err)
	}
	created = append(created, legacy.ID)
	legacySearch, err := svc.Call(ctx, "kb_doc_search", actor, map[string]any{
		"query": legacyToken, "scope": "person", "limit": 5,
	})
	if err != nil {
		t.Fatalf("doc_search legacy: %v", err)
	}
	if !containsDocID(legacySearch, legacy.ID) {
		t.Fatalf("legacy doc %s not found via lazy chunk backfill", legacy.ID)
	}
	legacyChunks, err := st.ListKBDocChunks(ctx, legacy.ID)
	if err != nil {
		t.Fatalf("ListKBDocChunks legacy: %v", err)
	}
	if len(legacyChunks) != 1 {
		t.Fatalf("legacy doc backfilled %d chunks, want 1", len(legacyChunks))
	}
}
