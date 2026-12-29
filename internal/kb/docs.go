package kb

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/store"
)

const (
	maxDocTitleRunes = 200
	// maxDocRunes caps a whole document body. Chunked search removes the old
	// 20000-rune single-FTS-record cap, so the whole-body limit now matches the
	// 2 MiB attachment cap; individual chunks are capped at kbchunk.DefaultMaxRunes.
	maxDocRunes           = maxAttachmentBytes
	maxDocSourceRunes     = 200
	maxDocTags            = 50
	maxDocTagRunes        = 64
	maxAttachmentBytes    = 2 << 20
	maxProjectKeyRunes    = 64
	maxProjectNameRunes   = 200
	maxProjectPathRunes   = 500
	maxProjectDescRunes   = 4000
	docListDefaultLimit   = 20
	docListMaxLimit       = 200
	docSearchDefaultLimit = 5
	docSearchMaxLimit     = 50
)

func newKBRecordID(table string) (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("生成知识库 ID 失败: %w", err)
	}
	return table + ":" + hex.EncodeToString(b[:]), nil
}

func hasArg(args map[string]any, key string) bool {
	v, ok := args[key]
	return ok && v != nil
}

func rawStrArg(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return strArg(args, key)
}

func normalizeDocTags(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, raw := range in {
		tag := strings.ToLower(strings.TrimSpace(raw))
		if tag == "" || seen[tag] {
			continue
		}
		if utf8.RuneCountInString(tag) > maxDocTagRunes {
			tag = truncateRunes(tag, maxDocTagRunes)
		}
		seen[tag] = true
		out = append(out, tag)
		if len(out) == maxDocTags {
			break
		}
	}
	return out
}

func (s *Service) resolveProjectRef(ctx context.Context, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", nil
	}
	if p, err := s.store.GetKBProjectByKey(ctx, ref); err == nil {
		return p.ID, nil
	} else if !errors.Is(err, store.ErrKBProjectNotFound) {
		return "", err
	}
	if strings.Contains(ref, ":") {
		if p, err := s.store.GetKBProject(ctx, ref); err == nil {
			return p.ID, nil
		} else if !errors.Is(err, store.ErrKBProjectNotFound) {
			return "", err
		}
	}
	return "", fmt.Errorf("项目不存在：%s", ref)
}

// ---- views -----------------------------------------------------------------

type docView struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	Scope     string     `json:"scope"`
	Version   int        `json:"version"`
	Rev       int        `json:"rev"`
	Status    string     `json:"status"`
	Source    string     `json:"source"`
	Tags      []string   `json:"tags"`
	ProjectID string     `json:"project_id,omitempty"`
	UpdatedBy string     `json:"updated_by"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

func docViewOf(d store.KBDoc) docView {
	tags := d.Tags
	if tags == nil {
		tags = []string{}
	}
	return docView{
		ID: d.ID, Title: d.Title, Body: d.Body, Scope: d.Scope, Version: d.Version,
		Rev: d.Rev, Status: d.Status, Source: d.Source, Tags: tags,
		ProjectID: d.ProjectID, UpdatedBy: d.UpdatedBy,
		CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt, DeletedAt: d.DeletedAt,
	}
}

func docViews(items []store.KBDoc) []docView {
	out := make([]docView, 0, len(items))
	for _, item := range items {
		out = append(out, docViewOf(item))
	}
	return out
}

type attachView struct {
	ID        string    `json:"id"`
	TurnID    string    `json:"turn_id,omitempty"`
	DocID     string    `json:"doc_id,omitempty"`
	Name      string    `json:"name"`
	Mime      string    `json:"mime"`
	Size      int       `json:"size"`
	Path      string    `json:"path"`
	SHA256    string    `json:"sha256"`
	Source    string    `json:"source"`
	CreatedAt time.Time `json:"created_at"`
}

func attachViewOf(a store.KBAttach) attachView {
	return attachView{
		ID: a.ID, TurnID: a.TurnID, DocID: a.DocID, Name: a.Name, Mime: a.Mime,
		Size: a.Size, Path: a.Path, SHA256: a.SHA256, Source: a.Source,
		CreatedAt: a.CreatedAt,
	}
}

func attachViews(items []store.KBAttach) []attachView {
	out := make([]attachView, 0, len(items))
	for _, item := range items {
		out = append(out, attachViewOf(item))
	}
	return out
}

type projectView struct {
	ID          string    `json:"id"`
	Key         string    `json:"key"`
	Name        string    `json:"name"`
	Path        string    `json:"path,omitempty"`
	Description string    `json:"description"`
	Rev         int       `json:"rev"`
	UpdatedBy   string    `json:"updated_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func projectViewOf(p store.KBProject) projectView {
	return projectView{
		ID: p.ID, Key: p.Key, Name: p.Name, Path: p.Path,
		Description: p.Description, Rev: p.Rev, UpdatedBy: p.UpdatedBy,
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
}

func projectViews(items []store.KBProject) []projectView {
	out := make([]projectView, 0, len(items))
	for _, item := range items {
		out = append(out, projectViewOf(item))
	}
	return out
}

// ---- doc tools -------------------------------------------------------------

func validateDocText(title, body string) error {
	if strings.TrimSpace(title) == "" {
		return errors.New("缺少 title")
	}
	if utf8.RuneCountInString(title) > maxDocTitleRunes {
		return fmt.Errorf("标题超过 %d 字符上限", maxDocTitleRunes)
	}
	if utf8.RuneCountInString(body) > maxDocRunes {
		return fmt.Errorf("正文超过 %d 字符上限", maxDocRunes)
	}
	if err := ScanContent(title); err != nil {
		return err
	}
	return ScanContent(body)
}

func docRevConflict(id string, current, caller int) error {
	return fmt.Errorf("版本冲突：%s 当前 rev=%d，调用方 rev=%d，请重新读取后再试", id, current, caller)
}

func (s *Service) docSave(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	id := strArg(args, "id")
	if id == "" {
		return s.docCreate(ctx, actor, args)
	}
	reason, err := requireReason(args)
	if err != nil {
		return nil, err
	}
	ev := s.baseEvent(actor, "doc_save")
	ev.TargetIDs = []string{id}
	current, err := s.store.GetKBDoc(ctx, id)
	if err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	ev.TargetIDs = []string{current.ID}
	if current.Status == "deleted" {
		err := errors.New("文档已遗忘，请先用 kb_doc_restore 恢复")
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	if callerRev := intArg(args, "rev"); callerRev > 0 && callerRev != current.Rev {
		err := docRevConflict(current.ID, current.Rev, callerRev)
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}

	title := current.Title
	if hasArg(args, "title") {
		title = strArg(args, "title")
	}
	body := current.Body
	if hasArg(args, "body") {
		body = rawStrArg(args, "body")
	}
	scope := current.Scope
	if hasArg(args, "scope") {
		scope = strArg(args, "scope")
	}
	if !validScope(scope) {
		err := fmt.Errorf("未知 scope：%s（支持 person / project）", scope)
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	projectID := current.ProjectID
	if hasArg(args, "project") {
		projectID, err = s.resolveProjectRef(ctx, strArg(args, "project"))
		if err != nil {
			s.logError(ctx, ev, args, reason, err)
			return nil, err
		}
	}
	tags := current.Tags
	if hasArg(args, "tags") {
		tags = normalizeDocTags(stringsArg(args, "tags"))
	}
	source := current.Source
	if hasArg(args, "source") {
		source = strArg(args, "source")
	}
	if source == "" {
		source = "manual"
	}
	if utf8.RuneCountInString(source) > maxDocSourceRunes {
		err := fmt.Errorf("source 超过 %d 字符上限", maxDocSourceRunes)
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	if err := validateDocText(title, body); err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	if err := s.checkMutationCap(ctx, actor); err != nil {
		return nil, err
	}
	undo := map[string]any{
		"tool": "kb_doc_save",
		"args": map[string]any{
			"id": current.ID, "title": current.Title, "body": current.Body,
			"scope": current.Scope, "project": current.ProjectID,
			"tags": current.Tags, "source": current.Source,
		},
	}
	ev.Payload = mutationPayload(args, reason, undo)
	if err := s.gate(ctx, ev); err != nil {
		return nil, err
	}
	updated, err := s.store.UpdateKBDoc(ctx, store.KBDoc{
		ID: current.ID, Title: title, Body: body, Scope: scope, Source: source,
		Tags: tags, ProjectID: projectID, UpdatedBy: actorLabel(actor),
	}, current.Rev)
	if err != nil {
		if errors.Is(err, store.ErrKBRevConflict) {
			err = docRevConflict(current.ID, current.Rev, intArg(args, "rev"))
		}
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	if err := s.syncDocChunks(ctx, ev, updated.ID, updated.Body); err != nil {
		return nil, err
	}
	return map[string]any{"id": updated.ID, "item": docViewOf(updated)}, nil
}

func (s *Service) docCreate(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	title := strArg(args, "title")
	if title == "" {
		return nil, errors.New("缺少 title")
	}
	body := rawStrArg(args, "body")
	scope := strArg(args, "scope")
	projectRef := strArg(args, "project")
	projectID, err := s.resolveProjectRef(ctx, projectRef)
	if err != nil {
		return nil, err
	}
	if scope == "" {
		if projectID != "" {
			scope = "project"
		} else {
			scope = "person"
		}
	}
	if !validScope(scope) {
		return nil, fmt.Errorf("未知 scope：%s（支持 person / project）", scope)
	}
	tags := normalizeDocTags(stringsArg(args, "tags"))
	source := strArg(args, "source")
	if source == "" {
		source = "manual"
	}
	if utf8.RuneCountInString(source) > maxDocSourceRunes {
		return nil, fmt.Errorf("source 超过 %d 字符上限", maxDocSourceRunes)
	}
	reason, err := requireReason(args)
	if err != nil {
		return nil, err
	}
	if err := validateDocText(title, body); err != nil {
		return nil, err
	}
	if err := s.checkMutationCap(ctx, actor); err != nil {
		return nil, err
	}
	docID, err := newKBRecordID("doc")
	if err != nil {
		return nil, err
	}
	ev := s.baseEvent(actor, "doc_save")
	ev.TargetIDs = []string{docID}
	ev.Payload = mutationPayload(args, reason, map[string]any{
		"tool": "kb_doc_forget", "args": map[string]any{"id": docID},
	})
	if err := s.gate(ctx, ev); err != nil {
		return nil, err
	}
	doc, err := s.store.CreateKBDoc(ctx, store.KBDoc{
		ID: docID, Title: title, Body: body, Scope: scope, Status: "adopted",
		Source: source, Tags: tags, ProjectID: projectID, UpdatedBy: actorLabel(actor),
	})
	if err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	if err := s.syncDocChunks(ctx, ev, doc.ID, doc.Body); err != nil {
		return nil, err
	}
	return map[string]any{"id": doc.ID, "item": docViewOf(doc)}, nil
}

func docFilterFromArgs(ctx context.Context, s *Service, args map[string]any, defaultLimit, maxLimit int) (store.KBDocFilter, error) {
	status := strArg(args, "status")
	switch status {
	case "", "all", "adopted", "deleted":
	default:
		return store.KBDocFilter{}, fmt.Errorf("未知 status：%s（支持 adopted / deleted / all）", status)
	}
	scope := strArg(args, "scope")
	if scope != "" && !validScope(scope) {
		return store.KBDocFilter{}, fmt.Errorf("未知 scope：%s（支持 person / project）", scope)
	}
	projectID, err := s.resolveProjectRef(ctx, strArg(args, "project"))
	if err != nil {
		return store.KBDocFilter{}, err
	}
	limit := intArg(args, "limit")
	if limit <= 0 {
		limit = defaultLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	offset := intArg(args, "offset")
	if offset < 0 {
		offset = 0
	}
	return store.KBDocFilter{Status: status, Scope: scope, ProjectID: projectID, Limit: limit, Offset: offset}, nil
}

func (s *Service) docSearch(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	query := strArg(args, "query")
	if query == "" {
		return nil, errors.New("缺少 query")
	}
	filter, err := docFilterFromArgs(ctx, s, args, docSearchDefaultLimit, docSearchMaxLimit)
	if err != nil {
		return nil, err
	}
	ev := s.baseEvent(actor, "doc_search")
	ev.Query = truncateRunes(query, auditStringMaxRunes)
	ev.Payload = map[string]any{
		"scope": filter.Scope, "status": filter.Status,
		"project": filter.ProjectID, "limit": filter.Limit,
	}
	docHits, err := s.store.SearchKBDocHits(ctx, query, filter)
	if err != nil {
		s.logError(ctx, ev, args, "", err)
		return nil, err
	}
	items := make([]store.KBDoc, 0, len(docHits))
	for _, h := range docHits {
		items = append(items, h.Doc)
	}
	hitViews := docHitViews(docHits)
	hits := make([]string, 0, len(items))
	for _, item := range items {
		hits = append(hits, item.ID)
	}
	ev.TargetIDs = hits
	ev.HitIDs = hits
	ev.Payload["count"] = len(items)
	ev.Payload["hit_count"] = len(hitViews)
	s.logRead(ctx, ev, start)
	return map[string]any{
		"query": query, "count": len(items), "items": docViews(items),
		"hits": hitViews, "hit_count": len(hitViews),
	}, nil
}

func (s *Service) docGet(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	id := strArg(args, "id")
	if id == "" {
		return nil, errors.New("缺少 id")
	}
	ev := s.baseEvent(actor, "doc_get")
	ev.TargetIDs = []string{id}
	doc, err := s.store.GetKBDoc(ctx, id)
	if err != nil {
		s.logError(ctx, ev, args, "", err)
		return nil, err
	}
	ev.TargetIDs = []string{doc.ID}
	ev.HitIDs = []string{doc.ID}
	s.logRead(ctx, ev, start)
	return map[string]any{"id": doc.ID, "item": docViewOf(doc)}, nil
}

func (s *Service) docList(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	filter, err := docFilterFromArgs(ctx, s, args, docListDefaultLimit, docListMaxLimit)
	if err != nil {
		return nil, err
	}
	ev := s.baseEvent(actor, "doc_list")
	ev.Payload = map[string]any{
		"scope": filter.Scope, "status": filter.Status,
		"project": filter.ProjectID, "limit": filter.Limit, "offset": filter.Offset,
	}
	items, err := s.store.ListKBDocs(ctx, filter)
	if err != nil {
		s.logError(ctx, ev, args, "", err)
		return nil, err
	}
	ev.Payload["count"] = len(items)
	s.logRead(ctx, ev, start)
	return map[string]any{"count": len(items), "items": docViews(items)}, nil
}

func (s *Service) docForget(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	return s.setDocStatus(ctx, actor, args, "doc_forget", "deleted")
}

func (s *Service) docRestore(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	return s.setDocStatus(ctx, actor, args, "doc_restore", "adopted")
}

func (s *Service) setDocStatus(ctx context.Context, actor driver.Actor, args map[string]any, kind, status string) (any, error) {
	id := strArg(args, "id")
	if id == "" {
		return nil, errors.New("缺少 id")
	}
	reason, err := requireReason(args)
	if err != nil {
		return nil, err
	}
	ev := s.baseEvent(actor, kind)
	ev.TargetIDs = []string{id}
	current, err := s.store.GetKBDoc(ctx, id)
	if err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	ev.TargetIDs = []string{current.ID}
	if status == "deleted" && current.Status == "deleted" {
		err := errors.New("文档已遗忘")
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	if status == "adopted" && current.Status != "deleted" {
		err := errors.New("文档未遗忘，无需恢复")
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	if callerRev := intArg(args, "rev"); callerRev > 0 && callerRev != current.Rev {
		err := docRevConflict(current.ID, current.Rev, callerRev)
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	if err := s.checkMutationCap(ctx, actor); err != nil {
		return nil, err
	}
	undo := map[string]any{"tool": "kb_doc_restore", "args": map[string]any{"id": current.ID}}
	if kind == "doc_restore" {
		undo = map[string]any{"tool": "kb_doc_forget", "args": map[string]any{"id": current.ID}}
	}
	ev.Payload = mutationPayload(args, reason, undo)
	if err := s.gate(ctx, ev); err != nil {
		return nil, err
	}
	updated, err := s.store.SetKBDocStatus(ctx, current.ID, status, current.Rev, actorLabel(actor))
	if err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	// Forget drops the searchable chunks so a forgotten document stops
	// matching; restore rebuilds them from the kept body.
	if status == "deleted" {
		if err := s.store.DeleteKBDocChunks(ctx, updated.ID); err != nil {
			s.logError(ctx, ev, args, reason, err)
			return nil, err
		}
	} else if err := s.syncDocChunks(ctx, ev, updated.ID, updated.Body); err != nil {
		return nil, err
	}
	return map[string]any{"id": updated.ID, "item": docViewOf(updated)}, nil
}

// ---- attachment tools ------------------------------------------------------

func detectAttachmentMime(path string, data []byte) string {
	if byExt := mime.TypeByExtension(strings.ToLower(filepath.Ext(path))); byExt != "" {
		if mt, _, err := mime.ParseMediaType(byExt); err == nil && mt != "" {
			return mt
		}
	}
	if mt, _, err := mime.ParseMediaType(http.DetectContentType(data)); err == nil && mt != "" {
		return mt
	}
	return "application/octet-stream"
}

func expandHome(path string) string {
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~/"))
		}
	}
	return path
}

func (s *Service) attachImport(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	rawPath := strArg(args, "path")
	if rawPath == "" {
		return nil, errors.New("缺少 path")
	}
	absPath, err := filepath.Abs(expandHome(rawPath))
	if err != nil {
		return nil, fmt.Errorf("解析附件路径失败: %w", err)
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return nil, fmt.Errorf("读取附件失败: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("附件路径必须是普通文件")
	}
	if info.Size() > maxAttachmentBytes {
		return nil, fmt.Errorf("附件超过 %d 字节上限", maxAttachmentBytes)
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return nil, fmt.Errorf("读取附件失败: %w", err)
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	mimeType := detectAttachmentMime(absPath, data)

	name := filepath.Base(absPath)
	title := strArg(args, "title")
	if title == "" {
		title = name
	}
	body, ok := extractAttachmentText(ctx, absPath, name, mimeType, data)
	if !ok {
		body = fmt.Sprintf("附件：%s\n类型：%s\n大小：%d 字节\nSHA256：%s", name, mimeType, len(data), sha)
	}
	projectID, err := s.resolveProjectRef(ctx, strArg(args, "project"))
	if err != nil {
		return nil, err
	}
	scope := strArg(args, "scope")
	if scope == "" {
		if projectID != "" {
			scope = "project"
		} else {
			scope = "person"
		}
	}
	if !validScope(scope) {
		return nil, fmt.Errorf("未知 scope：%s（支持 person / project）", scope)
	}
	tags := normalizeDocTags(stringsArg(args, "tags"))
	source := truncateRunes("attachment:"+name, maxDocSourceRunes)
	reason, err := requireReason(args)
	if err != nil {
		return nil, err
	}
	if err := validateDocText(title, body); err != nil {
		return nil, err
	}
	if err := s.checkMutationCap(ctx, actor); err != nil {
		return nil, err
	}
	docID, err := newKBRecordID("doc")
	if err != nil {
		return nil, err
	}
	attachID, err := newKBRecordID("attach")
	if err != nil {
		return nil, err
	}
	turnID := strArg(args, "turn_id")
	if turnID != "" && !strings.Contains(turnID, ":") {
		turnID = "turn:" + turnID
	}
	ev := s.baseEvent(actor, "attach_import")
	ev.TargetIDs = []string{docID, attachID}
	ev.Payload = mutationPayload(args, reason, map[string]any{
		"tool": "kb_doc_forget", "args": map[string]any{"id": docID},
	})
	if err := s.gate(ctx, ev); err != nil {
		return nil, err
	}
	doc, err := s.store.CreateKBDoc(ctx, store.KBDoc{
		ID: docID, Title: title, Body: body, Scope: scope, Status: "adopted",
		Source: source, Tags: tags, ProjectID: projectID, UpdatedBy: actorLabel(actor),
	})
	if err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	if err := s.syncDocChunks(ctx, ev, doc.ID, doc.Body); err != nil {
		return nil, err
	}
	attach, err := s.store.CreateKBAttach(ctx, store.KBAttach{
		ID: attachID, TurnID: turnID, DocID: docID, Name: name, Mime: mimeType,
		Size: len(data), Path: absPath, SHA256: sha, Source: "import",
	})
	if err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	return map[string]any{
		"id": attach.ID, "attach": attachViewOf(attach),
		"doc_id": doc.ID, "doc": docViewOf(doc),
	}, nil
}

func (s *Service) attachGet(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	id := strArg(args, "id")
	if id == "" {
		return nil, errors.New("缺少 id")
	}
	ev := s.baseEvent(actor, "attach_get")
	ev.TargetIDs = []string{id}
	attach, err := s.store.GetKBAttach(ctx, id)
	if err != nil {
		s.logError(ctx, ev, args, "", err)
		return nil, err
	}
	ev.TargetIDs = []string{attach.ID}
	ev.HitIDs = []string{attach.ID}
	s.logRead(ctx, ev, start)
	return map[string]any{"id": attach.ID, "item": attachViewOf(attach)}, nil
}

func (s *Service) attachList(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	limit := intArg(args, "limit")
	if limit <= 0 {
		limit = docListDefaultLimit
	}
	if limit > docListMaxLimit {
		limit = docListMaxLimit
	}
	offset := intArg(args, "offset")
	if offset < 0 {
		offset = 0
	}
	filter := store.KBAttachFilter{
		DocID: strArg(args, "doc_id"), TurnID: strArg(args, "turn_id"),
		Limit: limit, Offset: offset,
	}
	ev := s.baseEvent(actor, "attach_list")
	ev.Payload = map[string]any{
		"doc_id": filter.DocID, "turn_id": filter.TurnID,
		"limit": limit, "offset": offset,
	}
	items, err := s.store.ListKBAttach(ctx, filter)
	if err != nil {
		s.logError(ctx, ev, args, "", err)
		return nil, err
	}
	ev.Payload["count"] = len(items)
	s.logRead(ctx, ev, start)
	return map[string]any{"count": len(items), "items": attachViews(items)}, nil
}

// ---- project tools ---------------------------------------------------------

func validateProjectFields(key, name, description, path string) error {
	if utf8.RuneCountInString(key) > maxProjectKeyRunes {
		return fmt.Errorf("项目 key 超过 %d 字符上限", maxProjectKeyRunes)
	}
	if utf8.RuneCountInString(name) > maxProjectNameRunes {
		return fmt.Errorf("项目名称超过 %d 字符上限", maxProjectNameRunes)
	}
	if utf8.RuneCountInString(description) > maxProjectDescRunes {
		return fmt.Errorf("项目描述超过 %d 字符上限", maxProjectDescRunes)
	}
	if utf8.RuneCountInString(path) > maxProjectPathRunes {
		return fmt.Errorf("项目路径超过 %d 字符上限", maxProjectPathRunes)
	}
	return ScanContent(strings.Join([]string{key, name, description, path}, "\n"))
}

func (s *Service) projectSave(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	key := strArg(args, "key")
	if key == "" {
		return nil, errors.New("缺少 key")
	}
	existing, err := s.store.GetKBProjectByKey(ctx, key)
	exists := err == nil
	if err != nil && !errors.Is(err, store.ErrKBProjectNotFound) {
		return nil, err
	}
	name := key
	if exists {
		name = existing.Name
	}
	if hasArg(args, "name") {
		name = strArg(args, "name")
	}
	description := ""
	if exists {
		description = existing.Description
	}
	if hasArg(args, "description") {
		description = strArg(args, "description")
	}
	path := ""
	if exists {
		path = existing.Path
	}
	if hasArg(args, "path") {
		path = strArg(args, "path")
	}
	if err := validateProjectFields(key, name, description, path); err != nil {
		return nil, err
	}
	reason, err := requireReason(args)
	if err != nil {
		return nil, err
	}
	evKind := "project_save"
	ev := s.baseEvent(actor, evKind)
	if exists {
		ev.TargetIDs = []string{existing.ID}
		if callerRev := intArg(args, "rev"); callerRev > 0 && callerRev != existing.Rev {
			err := fmt.Errorf("版本冲突：%s 当前 rev=%d，调用方 rev=%d，请重新读取后再试", existing.ID, existing.Rev, callerRev)
			s.logError(ctx, ev, args, reason, err)
			return nil, err
		}
		if err := s.checkMutationCap(ctx, actor); err != nil {
			return nil, err
		}
		ev.Payload = mutationPayload(args, reason, map[string]any{
			"tool": "kb_project_save",
			"args": map[string]any{
				"key": existing.Key, "name": existing.Name,
				"description": existing.Description, "path": existing.Path,
			},
		})
		if err := s.gate(ctx, ev); err != nil {
			return nil, err
		}
		updated, err := s.store.UpdateKBProject(ctx, store.KBProject{
			ID: existing.ID, Key: existing.Key, Name: name, Description: description,
			Path: path, UpdatedBy: actorLabel(actor),
		}, existing.Rev)
		if err != nil {
			if errors.Is(err, store.ErrKBRevConflict) {
				err = fmt.Errorf("版本冲突：%s 当前 rev=%d，请重新读取后再试", existing.ID, existing.Rev)
			}
			s.logError(ctx, ev, args, reason, err)
			return nil, err
		}
		return map[string]any{"id": updated.ID, "item": projectViewOf(updated)}, nil
	}
	if err := s.checkMutationCap(ctx, actor); err != nil {
		return nil, err
	}
	id, err := newKBRecordID("project")
	if err != nil {
		return nil, err
	}
	ev.TargetIDs = []string{id}
	ev.Payload = mutationPayload(args, reason, nil)
	if err := s.gate(ctx, ev); err != nil {
		return nil, err
	}
	project, err := s.store.CreateKBProject(ctx, store.KBProject{
		ID: id, Key: key, Name: name, Description: description,
		Path: path, UpdatedBy: actorLabel(actor),
	})
	if err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	return map[string]any{"id": project.ID, "item": projectViewOf(project)}, nil
}

func (s *Service) projectGet(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	id := strArg(args, "id")
	key := strArg(args, "key")
	if id == "" && key == "" {
		return nil, errors.New("缺少 key 或 id")
	}
	ev := s.baseEvent(actor, "project_get")
	var project store.KBProject
	var err error
	if id != "" {
		ev.TargetIDs = []string{id}
		project, err = s.store.GetKBProject(ctx, id)
	} else {
		ev.TargetIDs = []string{key}
		project, err = s.store.GetKBProjectByKey(ctx, key)
	}
	if err != nil {
		s.logError(ctx, ev, args, "", err)
		return nil, err
	}
	ev.TargetIDs = []string{project.ID}
	ev.HitIDs = []string{project.ID}
	s.logRead(ctx, ev, start)
	return map[string]any{"id": project.ID, "item": projectViewOf(project)}, nil
}

func (s *Service) projectList(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	limit := intArg(args, "limit")
	if limit <= 0 {
		limit = docListDefaultLimit
	}
	if limit > docListMaxLimit {
		limit = docListMaxLimit
	}
	offset := intArg(args, "offset")
	if offset < 0 {
		offset = 0
	}
	ev := s.baseEvent(actor, "project_list")
	ev.Payload = map[string]any{"limit": limit, "offset": offset}
	items, err := s.store.ListKBProjects(ctx, limit, offset)
	if err != nil {
		s.logError(ctx, ev, args, "", err)
		return nil, err
	}
	ev.Payload["count"] = len(items)
	s.logRead(ctx, ev, start)
	return map[string]any{"count": len(items), "items": projectViews(items)}, nil
}
