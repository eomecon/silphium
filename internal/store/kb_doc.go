package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

const maxListLimit = 500

var (
	ErrKBDocNotFound     = errors.New("知识库文档不存在")
	ErrKBAttachNotFound  = errors.New("知识库附件不存在")
	ErrKBProjectNotFound = errors.New("项目不存在")
	ErrKBRevConflict     = errors.New("知识库版本冲突")
)

// KBDoc is a searchable, governable knowledge-base document. The doc table
// predates the KB tools; its extra metadata is supplied by 0024.
type KBDoc struct {
	ID        string
	Title     string
	Body      string
	Scope     string
	Version   int
	Rev       int
	Status    string
	Source    string
	Tags      []string
	ProjectID string
	UpdatedBy string
	CreatedAt time.Time
	UpdatedAt *time.Time
	DeletedAt *time.Time
}

const kbDocFields = `id, title, body, scope, version, rev, status, source, tags,
	project, updated_by, created_at, updated_at, deleted_at`

type kbDocRow struct {
	ID        *models.RecordID `json:"id,omitempty"`
	Title     string           `json:"title"`
	Body      string           `json:"body"`
	Scope     string           `json:"scope"`
	Version   int              `json:"version"`
	Rev       int              `json:"rev"`
	Status    string           `json:"status"`
	Source    string           `json:"source"`
	Tags      []string         `json:"tags"`
	Project   *models.RecordID `json:"project"`
	UpdatedBy string           `json:"updated_by"`
	CreatedAt time.Time        `json:"created_at"`
	UpdatedAt *time.Time       `json:"updated_at"`
	DeletedAt *time.Time       `json:"deleted_at"`
	Score     float64          `json:"score,omitempty"`
}

func (r kbDocRow) doc() KBDoc {
	tags := r.Tags
	if tags == nil {
		tags = []string{}
	}
	return KBDoc{
		ID: recordID(r.ID), Title: r.Title, Body: r.Body, Scope: r.Scope,
		Version: r.Version, Rev: r.Rev, Status: r.Status, Source: r.Source,
		Tags: tags, ProjectID: ptrRecordID(r.Project), UpdatedBy: r.UpdatedBy,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, DeletedAt: r.DeletedAt,
	}
}

func docRef(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, ":") {
		return id
	}
	return "doc:" + id
}

// CreateKBDoc inserts a document under a caller-supplied record id.
func (s *Store) CreateKBDoc(ctx context.Context, d KBDoc) (KBDoc, error) {
	id := docRef(d.ID)
	if id == "" {
		return KBDoc{}, errors.New("创建文档缺少 id")
	}
	tags := d.Tags
	if tags == nil {
		tags = []string{}
	}
	source := d.Source
	if source == "" {
		source = "manual"
	}
	status := d.Status
	if status == "" {
		status = "adopted"
	}
	query := `CREATE type::record($id) SET title = $title, body = $body,
		scope = $scope, version = 1, rev = 1, status = $status, source = $source,
		tags = $tags, updated_by = $updatedBy, created_at = time::now(),
		updated_at = time::now()`
	vars := map[string]any{
		"id": id, "title": d.Title, "body": d.Body, "scope": d.Scope,
		"status": status, "source": source, "tags": tags, "updatedBy": d.UpdatedBy,
	}
	if d.ProjectID != "" {
		query += `, project = type::record($project)`
		vars["project"] = d.ProjectID
	}
	query += `;`
	rows, err := list[kbDocRow](ctx, s.db, query, vars)
	if err != nil {
		return KBDoc{}, fmt.Errorf("创建文档失败: %w", err)
	}
	if len(rows) == 0 {
		return KBDoc{}, fmt.Errorf("创建文档没有返回记录")
	}
	return rows[0].doc(), nil
}

// GetKBDoc loads one document by record id, including soft-deleted rows.
func (s *Store) GetKBDoc(ctx context.Context, id string) (KBDoc, error) {
	rows, err := list[kbDocRow](ctx, s.db,
		`SELECT `+kbDocFields+` FROM type::record($id);`,
		map[string]any{"id": docRef(id)})
	if err != nil {
		return KBDoc{}, fmt.Errorf("读取文档失败: %w", err)
	}
	if len(rows) == 0 {
		return KBDoc{}, ErrKBDocNotFound
	}
	return rows[0].doc(), nil
}

// UpdateKBDoc replaces the editable fields and bumps rev/version. A positive
// expectedRev is enforced in the UPDATE itself so a stale writer cannot win.
func (s *Store) UpdateKBDoc(ctx context.Context, d KBDoc, expectedRev int) (KBDoc, error) {
	locs := []string{
		`title = $title`, `body = $body`, `scope = $scope`, `source = $source`,
		`tags = $tags`, `updated_by = $updatedBy`, `updated_at = time::now()`,
		`rev = rev + 1`, `version = version + 1`,
	}
	vars := map[string]any{
		"id": docRef(d.ID), "title": d.Title, "body": d.Body, "scope": d.Scope,
		"source": d.Source, "tags": d.Tags, "updatedBy": d.UpdatedBy,
	}
	if d.ProjectID == "" {
		locs = append(locs, `project = NONE`)
	} else {
		locs = append(locs, `project = type::record($project)`)
		vars["project"] = d.ProjectID
	}
	query := `UPDATE type::record($id) SET ` + strings.Join(locs, ", ")
	if expectedRev > 0 {
		query += ` WHERE rev = $rev`
		vars["rev"] = expectedRev
	}
	query += ` RETURN AFTER;`
	rows, err := list[kbDocRow](ctx, s.db, query, vars)
	if err != nil {
		return KBDoc{}, fmt.Errorf("更新文档失败: %w", err)
	}
	if len(rows) == 0 {
		return KBDoc{}, ErrKBRevConflict
	}
	return rows[0].doc(), nil
}

// SetKBDocStatus soft-deletes or restores a document.
func (s *Store) SetKBDocStatus(ctx context.Context, id, status string, expectedRev int, updatedBy string) (KBDoc, error) {
	if status != "adopted" && status != "deleted" {
		return KBDoc{}, fmt.Errorf("未知文档状态：%s", status)
	}
	sets := []string{
		`status = $status`, `updated_by = $updatedBy`, `updated_at = time::now()`,
		`rev = rev + 1`,
	}
	if status == "deleted" {
		sets = append(sets, `deleted_at = time::now()`)
	} else {
		sets = append(sets, `deleted_at = NONE`)
	}
	vars := map[string]any{
		"id": docRef(id), "status": status, "updatedBy": updatedBy,
	}
	query := `UPDATE type::record($id) SET ` + strings.Join(sets, ", ")
	if expectedRev > 0 {
		query += ` WHERE rev = $rev`
		vars["rev"] = expectedRev
	}
	query += ` RETURN AFTER;`
	rows, err := list[kbDocRow](ctx, s.db, query, vars)
	if err != nil {
		return KBDoc{}, fmt.Errorf("更新文档状态失败: %w", err)
	}
	if len(rows) == 0 {
		return KBDoc{}, ErrKBRevConflict
	}
	return rows[0].doc(), nil
}

// KBDocFilter narrows document list/search reads. Status "" hides deleted
// rows; Status "all" includes them; other values match exactly.
type KBDocFilter struct {
	Status    string
	Scope     string
	ProjectID string
	Limit     int
	Offset    int
}

func (f KBDocFilter) conditions() ([]string, map[string]any) {
	var conds []string
	vars := map[string]any{}
	switch f.Status {
	case "all":
	case "":
		conds = append(conds, `status != 'deleted'`)
	default:
		conds = append(conds, `status = $status`)
		vars["status"] = f.Status
	}
	if f.Scope != "" {
		conds = append(conds, `scope = $scope`)
		vars["scope"] = f.Scope
	}
	if f.ProjectID != "" {
		conds = append(conds, `project = type::record($project)`)
		vars["project"] = f.ProjectID
	}
	return conds, vars
}

func (f KBDocFilter) bounds() (int, int) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > maxListLimit {
		limit = maxListLimit
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

// ListKBDocs lists documents newest first.
func (s *Store) ListKBDocs(ctx context.Context, f KBDocFilter) ([]KBDoc, error) {
	conds, vars := f.conditions()
	limit, offset := f.bounds()
	vars["limit"] = limit
	vars["offset"] = offset
	query := `SELECT ` + kbDocFields + ` FROM doc`
	if len(conds) > 0 {
		query += ` WHERE ` + strings.Join(conds, " AND ")
	}
	query += ` ORDER BY created_at DESC LIMIT $limit START $offset;`
	rows, err := list[kbDocRow](ctx, s.db, query, vars)
	if err != nil {
		return nil, fmt.Errorf("列出文档失败: %w", err)
	}
	out := make([]KBDoc, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.doc())
	}
	return out, nil
}

// SearchKBDocs runs a fulltext search over title and body using the same zh
// analyzer as the doc_title_ft/doc_body_ft indexes.
func (s *Store) SearchKBDocs(ctx context.Context, query string, f KBDocFilter) ([]KBDoc, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("搜索关键词不能为空")
	}
	terms, err := s.analyzeText(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("分析文档检索词失败: %w", err)
	}
	conds, vars := f.conditions()
	matches := make([]string, 0, len(terms))
	for i, term := range terms {
		key := fmt.Sprintf("t%d", i)
		vars[key] = term
		matches = append(matches, fmt.Sprintf(`(title @@ $%s OR body @@ $%s)`, key, key))
	}
	conds = append([]string{`(` + strings.Join(matches, " OR ") + `)`}, conds...)
	limit, offset := f.bounds()
	vars["limit"] = limit
	vars["offset"] = offset
	rows, err := list[kbDocRow](ctx, s.db,
		`SELECT `+kbDocFields+`, search::score(1) AS score FROM doc WHERE `+
			strings.Join(conds, " AND ")+
			` ORDER BY score DESC, created_at DESC LIMIT $limit START $offset;`, vars)
	if err != nil {
		return nil, fmt.Errorf("检索文档失败: %w", err)
	}
	out := make([]KBDoc, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.doc())
	}
	return out, nil
}

// ---- attachments -----------------------------------------------------------

type KBAttach struct {
	ID        string
	TurnID    string
	DocID     string
	Name      string
	Mime      string
	Size      int
	Path      string
	SHA256    string
	Source    string
	CreatedAt time.Time
}

const kbAttachFields = `id, turn, doc, name, mime, size, path, sha256, source, created_at`

type kbAttachRow struct {
	ID        *models.RecordID `json:"id,omitempty"`
	Turn      *models.RecordID `json:"turn"`
	Doc       *models.RecordID `json:"doc"`
	Name      string           `json:"name"`
	Mime      string           `json:"mime"`
	Size      int              `json:"size"`
	Path      string           `json:"path"`
	SHA256    string           `json:"sha256"`
	Source    string           `json:"source"`
	CreatedAt time.Time        `json:"created_at"`
}

func (r kbAttachRow) attach() KBAttach {
	return KBAttach{
		ID: recordID(r.ID), TurnID: ptrRecordID(r.Turn), DocID: ptrRecordID(r.Doc),
		Name: r.Name, Mime: r.Mime, Size: r.Size, Path: r.Path, SHA256: r.SHA256,
		Source: r.Source, CreatedAt: r.CreatedAt,
	}
}

func attachRef(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, ":") {
		return id
	}
	return "attach:" + id
}

// CreateKBAttach inserts an attachment under a caller-supplied record id.
func (s *Store) CreateKBAttach(ctx context.Context, a KBAttach) (KBAttach, error) {
	id := attachRef(a.ID)
	if id == "" {
		return KBAttach{}, errors.New("创建附件缺少 id")
	}
	source := a.Source
	if source == "" {
		source = "manual"
	}
	sets := []string{
		`name = $name`, `mime = $mime`, `size = $size`, `path = $path`,
		`sha256 = $sha`, `source = $source`, `created_at = time::now()`,
	}
	vars := map[string]any{
		"id": id, "name": a.Name, "mime": a.Mime, "size": a.Size,
		"path": a.Path, "sha": a.SHA256, "source": source,
	}
	if a.TurnID != "" {
		sets = append(sets, `turn = type::record($turn)`)
		vars["turn"] = a.TurnID
	}
	if a.DocID != "" {
		sets = append(sets, `doc = type::record($doc)`)
		vars["doc"] = a.DocID
	}
	rows, err := list[kbAttachRow](ctx, s.db,
		`CREATE type::record($id) SET `+strings.Join(sets, ", ")+`;`, vars)
	if err != nil {
		return KBAttach{}, fmt.Errorf("创建附件失败: %w", err)
	}
	if len(rows) == 0 {
		return KBAttach{}, fmt.Errorf("创建附件没有返回记录")
	}
	return rows[0].attach(), nil
}

// GetKBAttach loads one attachment by record id.
func (s *Store) GetKBAttach(ctx context.Context, id string) (KBAttach, error) {
	rows, err := list[kbAttachRow](ctx, s.db,
		`SELECT `+kbAttachFields+` FROM type::record($id);`,
		map[string]any{"id": attachRef(id)})
	if err != nil {
		return KBAttach{}, fmt.Errorf("读取附件失败: %w", err)
	}
	if len(rows) == 0 {
		return KBAttach{}, ErrKBAttachNotFound
	}
	return rows[0].attach(), nil
}

// KBAttachFilter narrows attachment list reads.
type KBAttachFilter struct {
	DocID  string
	TurnID string
	Limit  int
	Offset int
}

// ListKBAttach lists attachments newest first, optionally by doc or turn.
func (s *Store) ListKBAttach(ctx context.Context, f KBAttachFilter) ([]KBAttach, error) {
	var conds []string
	vars := map[string]any{}
	if f.DocID != "" {
		conds = append(conds, `doc = type::record($doc)`)
		vars["doc"] = docRef(f.DocID)
	}
	if f.TurnID != "" {
		conds = append(conds, `turn = type::record($turn)`)
		vars["turn"] = f.TurnID
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > maxListLimit {
		limit = maxListLimit
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	vars["limit"] = limit
	vars["offset"] = offset
	query := `SELECT ` + kbAttachFields + ` FROM attach`
	if len(conds) > 0 {
		query += ` WHERE ` + strings.Join(conds, " AND ")
	}
	query += ` ORDER BY created_at DESC LIMIT $limit START $offset;`
	rows, err := list[kbAttachRow](ctx, s.db, query, vars)
	if err != nil {
		return nil, fmt.Errorf("列出附件失败: %w", err)
	}
	out := make([]KBAttach, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.attach())
	}
	return out, nil
}

// ---- projects --------------------------------------------------------------

type KBProject struct {
	ID          string
	Key         string
	Name        string
	Path        string
	Description string
	Rev         int
	UpdatedBy   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

const kbProjectFields = `id, key, name, path, description, rev, updated_by, created_at, updated_at`

type kbProjectRow struct {
	ID          *models.RecordID `json:"id,omitempty"`
	Key         string           `json:"key"`
	Name        string           `json:"name"`
	Path        *string          `json:"path"`
	Description string           `json:"description"`
	Rev         int              `json:"rev"`
	UpdatedBy   string           `json:"updated_by"`
	CreatedAt   time.Time        `json:"created_at"`
	UpdatedAt   time.Time        `json:"updated_at"`
}

func (r kbProjectRow) project() KBProject {
	path := ""
	if r.Path != nil {
		path = *r.Path
	}
	return KBProject{
		ID: recordID(r.ID), Key: r.Key, Name: r.Name, Path: path,
		Description: r.Description, Rev: r.Rev, UpdatedBy: r.UpdatedBy,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func projectRef(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, ":") {
		return id
	}
	return "project:" + id
}

// GetKBProject loads a project by record id.
func (s *Store) GetKBProject(ctx context.Context, id string) (KBProject, error) {
	rows, err := list[kbProjectRow](ctx, s.db,
		`SELECT `+kbProjectFields+` FROM type::record($id);`,
		map[string]any{"id": projectRef(id)})
	if err != nil {
		return KBProject{}, fmt.Errorf("读取项目失败: %w", err)
	}
	if len(rows) == 0 {
		return KBProject{}, ErrKBProjectNotFound
	}
	return rows[0].project(), nil
}

// GetKBProjectByKey loads a project by its unique key.
func (s *Store) GetKBProjectByKey(ctx context.Context, key string) (KBProject, error) {
	rows, err := list[kbProjectRow](ctx, s.db,
		`SELECT `+kbProjectFields+` FROM project WHERE key = $key LIMIT 1;`,
		map[string]any{"key": strings.TrimSpace(key)})
	if err != nil {
		return KBProject{}, fmt.Errorf("读取项目失败: %w", err)
	}
	if len(rows) == 0 {
		return KBProject{}, ErrKBProjectNotFound
	}
	return rows[0].project(), nil
}

// CreateKBProject inserts a project under a caller-supplied record id.
func (s *Store) CreateKBProject(ctx context.Context, p KBProject) (KBProject, error) {
	id := projectRef(p.ID)
	if id == "" {
		return KBProject{}, errors.New("创建项目缺少 id")
	}
	sets := []string{
		`key = $key`, `name = $name`, `description = $description`,
		`rev = 1`, `updated_by = $updatedBy`,
		`created_at = time::now()`, `updated_at = time::now()`,
	}
	vars := map[string]any{
		"id": id, "key": p.Key, "name": p.Name, "description": p.Description,
		"updatedBy": p.UpdatedBy,
	}
	if p.Path == "" {
		sets = append(sets, `path = NONE`)
	} else {
		sets = append(sets, `path = $path`)
		vars["path"] = p.Path
	}
	rows, err := list[kbProjectRow](ctx, s.db,
		`CREATE type::record($id) SET `+strings.Join(sets, ", ")+`;`, vars)
	if err != nil {
		return KBProject{}, fmt.Errorf("创建项目失败: %w", err)
	}
	if len(rows) == 0 {
		return KBProject{}, fmt.Errorf("创建项目没有返回记录")
	}
	return rows[0].project(), nil
}

// UpdateKBProject edits a project and bumps rev. A positive expectedRev is
// enforced in the UPDATE itself.
func (s *Store) UpdateKBProject(ctx context.Context, p KBProject, expectedRev int) (KBProject, error) {
	sets := []string{
		`name = $name`, `description = $description`, `updated_by = $updatedBy`,
		`updated_at = time::now()`, `rev = rev + 1`,
	}
	vars := map[string]any{
		"id": projectRef(p.ID), "name": p.Name, "description": p.Description,
		"updatedBy": p.UpdatedBy,
	}
	if p.Path == "" {
		sets = append(sets, `path = NONE`)
	} else {
		sets = append(sets, `path = $path`)
		vars["path"] = p.Path
	}
	query := `UPDATE type::record($id) SET ` + strings.Join(sets, ", ")
	if expectedRev > 0 {
		query += ` WHERE rev = $rev`
		vars["rev"] = expectedRev
	}
	query += ` RETURN AFTER;`
	rows, err := list[kbProjectRow](ctx, s.db, query, vars)
	if err != nil {
		return KBProject{}, fmt.Errorf("更新项目失败: %w", err)
	}
	if len(rows) == 0 {
		return KBProject{}, ErrKBRevConflict
	}
	return rows[0].project(), nil
}

// ListKBProjects lists projects newest first.
func (s *Store) ListKBProjects(ctx context.Context, limit, offset int) ([]KBProject, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > maxListLimit {
		limit = maxListLimit
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := list[kbProjectRow](ctx, s.db,
		`SELECT `+kbProjectFields+` FROM project ORDER BY created_at DESC LIMIT $limit START $offset;`,
		map[string]any{"limit": limit, "offset": offset})
	if err != nil {
		return nil, fmt.Errorf("列出项目失败: %w", err)
	}
	out := make([]KBProject, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.project())
	}
	return out, nil
}

// ---- stats -----------------------------------------------------------------

type KBDocStats struct {
	Total    int            `json:"total"`
	ByStatus map[string]int `json:"by_status"`
	ByScope  map[string]int `json:"by_scope"`
}

type KBAttachStats struct {
	Total  int            `json:"total"`
	ByMime map[string]int `json:"by_mime"`
}

type KBProjectStats struct {
	Total int `json:"total"`
}

// KBGovernanceStats summarizes docs/attachments/projects in one read.
type KBGovernanceStats struct {
	Docs        KBDocStats     `json:"docs"`
	Attachments KBAttachStats  `json:"attachments"`
	Projects    KBProjectStats `json:"projects"`
}

type kbDocStatRow struct {
	Status string `json:"status"`
	Scope  string `json:"scope"`
}

type kbAttachStatRow struct {
	Mime string `json:"mime"`
}

// GovernanceStats counts the doc/attach/project surfaces of the KB.
func (s *Store) GovernanceStats(ctx context.Context) (KBGovernanceStats, error) {
	out := KBGovernanceStats{
		Docs:        KBDocStats{ByStatus: map[string]int{}, ByScope: map[string]int{}},
		Attachments: KBAttachStats{ByMime: map[string]int{}},
	}
	docs, err := list[kbDocStatRow](ctx, s.db, `SELECT status, scope FROM doc;`, nil)
	if err != nil {
		return out, fmt.Errorf("统计文档失败: %w", err)
	}
	for _, d := range docs {
		out.Docs.Total++
		out.Docs.ByStatus[d.Status]++
		out.Docs.ByScope[d.Scope]++
	}
	attaches, err := list[kbAttachStatRow](ctx, s.db, `SELECT mime FROM attach;`, nil)
	if err != nil {
		return out, fmt.Errorf("统计附件失败: %w", err)
	}
	for _, a := range attaches {
		out.Attachments.Total++
		if a.Mime != "" {
			out.Attachments.ByMime[a.Mime]++
		}
	}
	var projectRows []struct {
		ID *models.RecordID `json:"id"`
	}
	projectRows, err = list[struct {
		ID *models.RecordID `json:"id"`
	}](ctx, s.db, `SELECT id FROM project;`, nil)
	if err != nil {
		return out, fmt.Errorf("统计项目失败: %w", err)
	}
	out.Projects.Total = len(projectRows)
	return out, nil
}
