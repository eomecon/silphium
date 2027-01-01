package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/projects"
	"github.com/eomecon/silphium/internal/repomap"
	"github.com/eomecon/silphium/internal/sdlc"
	"github.com/eomecon/silphium/internal/service"
	"github.com/eomecon/silphium/internal/store"
)

// RepoProjectsStore is the read-only store subset the project handlers need.
type RepoProjectsStore interface {
	ListKBProjects(ctx context.Context, limit, offset int) ([]store.KBProject, error)
	ListWorkspaces(ctx context.Context) ([]store.Workspace, error)
	SessionBindings(ctx context.Context) ([]store.SessionBinding, error)
	WorkItemWorkspaces(ctx context.Context) ([]string, error)
	DebugCallToolRows(ctx context.Context, since time.Time) ([]store.DebugCallToolRow, error)
	MCPServer(ctx context.Context, key string) (sdlc.MCPServer, error)
	SDLCSkill(ctx context.Context, key string) (sdlc.Skill, error)
}

// SetRepoProjects attaches the 「项目」 page handler with the current repo config.
func (s *Server) SetRepoProjects(st RepoProjectsStore, cfg service.RepoConfig) {
	s.repoProjects = &repoProjectsHandler{
		st:        st,
		cfg:       cfg.Normalized(),
		now:       time.Now,
		summaryFn: repomap.Summarize,
		buildFn:   repomap.Build,
		searchFn:  repomap.Search,
	}
}

type repoProjectsHandler struct {
	st  RepoProjectsStore
	cfg service.RepoConfig
	now func() time.Time

	summaryFn func(ctx context.Context, root string) (repomap.Summary, error)
	buildFn   func(ctx context.Context, opt repomap.Options) (repomap.Result, error)
	searchFn  func(ctx context.Context, opt repomap.SearchOptions) (repomap.SearchResult, error)
}

type repoProjectItem struct {
	projects.Project
	Calls projects.CallStats `json:"calls"`
}

type repoBuiltinStatus struct {
	MCPRegistered   bool `json:"mcp_registered"`
	SkillRegistered bool `json:"skill_registered"`
}

type repoProjectsResponse struct {
	GeneratedAt       string             `json:"generated_at"`
	ScanRoots         []string           `json:"scan_roots"`
	Projects          []repoProjectItem  `json:"projects"`
	UnattributedCalls projects.CallStats `json:"unattributed_calls"`
	Builtin           repoBuiltinStatus  `json:"builtin"`
}

var (
	errRepoProjectNotFound = errors.New("项目不在列表中")
	errRepoProjectMissing  = errors.New("项目目录不存在")
)

func handleRepoProjectsMethodNotAllowed(w http.ResponseWriter, _ *http.Request) {
	writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
}

func (s *Server) handleRepoProjects(w http.ResponseWriter, r *http.Request) {
	h := s.repoProjects
	if h == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "项目服务未启用")
		return
	}
	h.list(w, r)
}

func (s *Server) handleRepoProjectsSummary(w http.ResponseWriter, r *http.Request) {
	h := s.repoProjects
	if h == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "项目服务未启用")
		return
	}
	h.summary(w, r)
}

func (s *Server) handleRepoProjectsMap(w http.ResponseWriter, r *http.Request) {
	h := s.repoProjects
	if h == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "项目服务未启用")
		return
	}
	h.mapPreview(w, r)
}

func (s *Server) handleRepoProjectsSearch(w http.ResponseWriter, r *http.Request) {
	h := s.repoProjects
	if h == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "项目服务未启用")
		return
	}
	h.search(w, r)
}

// collectEntries gathers raw project observations from the five sources.
// Only DB errors are returned; the local scan never fails.
func (h *repoProjectsHandler) collectEntries(ctx context.Context) ([]projects.Entry, []store.SessionBinding, error) {
	kbProjects, err := h.st.ListKBProjects(ctx, 500, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("读取 KB 项目失败：%w", err)
	}
	workspaces, err := h.st.ListWorkspaces(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("读取工作区失败：%w", err)
	}
	bindings, err := h.st.SessionBindings(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("读取会话绑定失败：%w", err)
	}
	workItemDirs, err := h.st.WorkItemWorkspaces(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("读取工作项工作区失败：%w", err)
	}

	entries := make([]projects.Entry, 0, len(kbProjects)+len(workspaces)+len(bindings)+len(workItemDirs))
	for _, p := range kbProjects {
		entries = append(entries, projects.Entry{Name: p.Name, Path: p.Path, Source: projects.SourceProject})
	}
	for _, ws := range workspaces {
		entries = append(entries, projects.Entry{Name: ws.Name, Path: ws.Path, Source: projects.SourceWorkspace})
	}
	for _, b := range bindings {
		entries = append(entries, projects.Entry{Path: b.Path, Source: projects.SourceSession})
	}
	for _, d := range workItemDirs {
		entries = append(entries, projects.Entry{Path: d, Source: projects.SourceWorkItem})
	}
	entries = append(entries, projects.Scan(h.cfg.ScanRoots, h.cfg.ScanDepth)...)
	return entries, bindings, nil
}

func (h *repoProjectsHandler) currentProjects(ctx context.Context) ([]projects.Project, []store.SessionBinding, error) {
	entries, bindings, err := h.collectEntries(ctx)
	if err != nil {
		return nil, nil, err
	}
	return projects.Merge(entries), bindings, nil
}

func (h *repoProjectsHandler) builtinStatus(ctx context.Context) repoBuiltinStatus {
	var st repoBuiltinStatus
	if _, err := h.st.MCPServer(ctx, driver.SilphiumRepoServerKey); err == nil {
		st.MCPRegistered = true
	}
	if _, err := h.st.SDLCSkill(ctx, driver.SilphiumRepoSkillKey); err == nil {
		st.SkillRegistered = true
	}
	return st
}

func (h *repoProjectsHandler) list(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	now := h.now()
	merged, bindings, err := h.currentProjects(ctx)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	rows, err := h.st.DebugCallToolRows(ctx, now.Add(-store.DebugCallTTL))
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("读取调用记录失败：%v", err))
		return
	}
	callRows := make([]projects.CallRow, 0, len(rows))
	for _, row := range rows {
		callRows = append(callRows, projects.CallRow{SessionID: row.SessionID, CreatedAt: row.CreatedAt, ToolCalls: row.ToolCalls})
	}
	bindingsPkg := make([]projects.SessionBinding, 0, len(bindings))
	for _, b := range bindings {
		bindingsPkg = append(bindingsPkg, projects.SessionBinding{ID: b.ID, Path: b.Path})
	}
	perProject, unattributed := projects.AttributeCalls(callRows, bindingsPkg, merged)

	items := make([]repoProjectItem, 0, len(merged))
	for _, p := range merged {
		stats, ok := perProject[p.Path]
		if !ok {
			stats = projects.CallStats{ByTool: zeroToolMap()}
		}
		items = append(items, repoProjectItem{Project: p, Calls: stats})
	}
	roots := h.cfg.ScanRoots
	if roots == nil {
		roots = []string{}
	}
	resp := repoProjectsResponse{
		GeneratedAt:       now.Format(time.RFC3339),
		ScanRoots:         roots,
		Projects:          items,
		UnattributedCalls: unattributed,
		Builtin:           h.builtinStatus(ctx),
	}
	writeAPIJSON(w, http.StatusOK, resp)
}

func zeroToolMap() map[string]int {
	m := make(map[string]int, len(projects.RepoTools))
	for _, name := range projects.RepoTools {
		m[name] = 0
	}
	return m
}

// resolve rebuilds the current project list and matches rawPath against its
// canonical paths. It never stats, scans or indexes the requested path itself.
func (h *repoProjectsHandler) resolve(r *http.Request, rawPath string) (projects.Project, error) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	merged, _, err := h.currentProjects(ctx)
	if err != nil {
		return projects.Project{}, err
	}
	canon := projects.CanonicalPath(rawPath)
	if canon == "" {
		return projects.Project{}, fmt.Errorf("%w：%s", errRepoProjectNotFound, rawPath)
	}
	for _, p := range merged {
		if p.Path != canon {
			continue
		}
		if !p.Exists {
			return projects.Project{}, fmt.Errorf("%w：%s", errRepoProjectMissing, p.Path)
		}
		return p, nil
	}
	return projects.Project{}, fmt.Errorf("%w：%s", errRepoProjectNotFound, rawPath)
}

// writeResolveError maps resolve errors (and store failures) to HTTP status.
func writeResolveError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errRepoProjectNotFound):
		writeAPIError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errRepoProjectMissing):
		writeAPIError(w, http.StatusConflict, err.Error())
	default:
		writeAPIError(w, http.StatusInternalServerError, err.Error())
	}
}

// repomapErrorStatus maps repomap failures to HTTP status and a client message.
func repomapErrorStatus(err error) (int, string) {
	switch {
	case errors.Is(err, repomap.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout, "repo-map 索引超时，请稍后重试"
	case errors.Is(err, repomap.ErrBadTokens), errors.Is(err, repomap.ErrBadQuery):
		return http.StatusBadRequest, err.Error()
	case errors.Is(err, repomap.ErrNotDir), errors.Is(err, repomap.ErrNoPath):
		return http.StatusNotFound, err.Error()
	default:
		return http.StatusInternalServerError, err.Error()
	}
}

func (h *repoProjectsHandler) summary(w http.ResponseWriter, r *http.Request) {
	project, err := h.resolve(r, r.URL.Query().Get("path"))
	if err != nil {
		writeResolveError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	sum, err := h.summaryFn(ctx, project.Path)
	if err != nil {
		status, msg := repomapErrorStatus(err)
		writeAPIError(w, status, msg)
		return
	}
	writeAPIJSON(w, http.StatusOK, sum)
}

func (h *repoProjectsHandler) mapPreview(w http.ResponseWriter, r *http.Request) {
	project, err := h.resolve(r, r.URL.Query().Get("path"))
	if err != nil {
		writeResolveError(w, err)
		return
	}
	q := r.URL.Query()
	tokens := 0
	if raw := q.Get("tokens"); raw != "" {
		n, perr := strconv.Atoi(raw)
		if perr != nil {
			writeAPIError(w, http.StatusBadRequest, fmt.Sprintf("tokens 必须是整数：%s", raw))
			return
		}
		tokens = n
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, err := h.buildFn(ctx, repomap.Options{
		Root:   project.Path,
		Tokens: tokens,
		Focus:  q.Get("focus"),
	})
	if err != nil {
		status, msg := repomapErrorStatus(err)
		writeAPIError(w, status, msg)
		return
	}
	writeAPIJSON(w, http.StatusOK, res)
}

func (h *repoProjectsHandler) search(w http.ResponseWriter, r *http.Request) {
	project, err := h.resolve(r, r.URL.Query().Get("path"))
	if err != nil {
		writeResolveError(w, err)
		return
	}
	q := r.URL.Query()
	query := q.Get("q")
	if query == "" {
		writeAPIError(w, http.StatusBadRequest, "query 不能为空")
		return
	}
	limit := 0
	if raw := q.Get("limit"); raw != "" {
		n, perr := strconv.Atoi(raw)
		if perr != nil {
			writeAPIError(w, http.StatusBadRequest, fmt.Sprintf("limit 必须是整数：%s", raw))
			return
		}
		limit = n
	}
	refs := false
	if raw := q.Get("refs"); raw != "" {
		b, perr := strconv.ParseBool(raw)
		if perr != nil {
			writeAPIError(w, http.StatusBadRequest, fmt.Sprintf("refs 必须是 true / false：%s", raw))
			return
		}
		refs = b
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, err := h.searchFn(ctx, repomap.SearchOptions{
		Root:        project.Path,
		Query:       query,
		Kind:        q.Get("kind"),
		IncludeRefs: refs,
		Limit:       limit,
	})
	if err != nil {
		status, msg := repomapErrorStatus(err)
		writeAPIError(w, status, msg)
		return
	}
	writeAPIJSON(w, http.StatusOK, res)
}
