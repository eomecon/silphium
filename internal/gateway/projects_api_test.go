package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/projects"
	"github.com/eomecon/silphium/internal/repomap"
	"github.com/eomecon/silphium/internal/sdlc"
	"github.com/eomecon/silphium/internal/service"
	"github.com/eomecon/silphium/internal/store"
)

type stubRepoStore struct {
	kb         []store.KBProject
	workspaces []store.Workspace
	bindings   []store.SessionBinding
	workItems  []string
	rows       []store.DebugCallToolRow

	mcpRegistered   bool
	skillRegistered bool
	err             error
}

func (s *stubRepoStore) ListKBProjects(context.Context, int, int) ([]store.KBProject, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.kb, nil
}

func (s *stubRepoStore) ListWorkspaces(context.Context) ([]store.Workspace, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.workspaces, nil
}

func (s *stubRepoStore) SessionBindings(context.Context) ([]store.SessionBinding, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.bindings, nil
}

func (s *stubRepoStore) WorkItemWorkspaces(context.Context) ([]string, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.workItems, nil
}

func (s *stubRepoStore) DebugCallToolRows(context.Context, time.Time) ([]store.DebugCallToolRow, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.rows, nil
}

func (s *stubRepoStore) MCPServer(_ context.Context, key string) (sdlc.MCPServer, error) {
	if s.err != nil {
		return sdlc.MCPServer{}, s.err
	}
	if !s.mcpRegistered {
		return sdlc.MCPServer{}, store.ErrSDLCNotFound
	}
	return sdlc.MCPServer{Key: key}, nil
}

func (s *stubRepoStore) SDLCSkill(_ context.Context, key string) (sdlc.Skill, error) {
	if s.err != nil {
		return sdlc.Skill{}, s.err
	}
	if !s.skillRegistered {
		return sdlc.Skill{}, store.ErrSDLCNotFound
	}
	return sdlc.Skill{Key: key}, nil
}

func newProjectsTestServer(st *stubRepoStore, cfg service.RepoConfig) *Server {
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.SetRepoProjects(st, cfg)
	srv.repoProjects.now = func() time.Time { return time.Date(2027, 1, 1, 8, 40, 0, 0, time.UTC) }
	return srv
}

func doGet(t *testing.T, h http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func makeDir(t *testing.T, dir string, git bool) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if git {
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

func TestRepoProjectsListShape(t *testing.T) {
	base := makeDir(t, filepath.Join(t.TempDir(), "base"), false)
	projA := makeDir(t, filepath.Join(base, "alpha"), true)
	wsB := makeDir(t, filepath.Join(base, "beta"), false)
	missing := filepath.Join(base, "gone")
	now := time.Date(2027, 1, 1, 8, 0, 0, 0, time.UTC)

	st := &stubRepoStore{
		kb:         []store.KBProject{{Name: "Alpha KB", Path: projA}, {Name: "Gone KB", Path: missing}},
		workspaces: []store.Workspace{{Name: "Beta WS", Path: wsB}},
		bindings: []store.SessionBinding{
			{ID: "s1", Path: projA + "/"},
			{ID: "s2", Path: wsB},
		},
		workItems:       []string{projA},
		mcpRegistered:   true,
		skillRegistered: true,
		rows: []store.DebugCallToolRow{
			{SessionID: "s1", CreatedAt: now, ToolCalls: `[{"id":"1","name":"mcp__silphium-repo__repo_map","arguments":"{}"},{"id":"2","name":"mcp__silphium-repo__repo_map","arguments":"{}"}]`},
			{SessionID: "s1", CreatedAt: now.Add(time.Hour), ToolCalls: `[{"id":"3","name":"mcp__silphium-repo__repo_search_symbol","arguments":"{}"}]`},
			{SessionID: "nobody", CreatedAt: now, ToolCalls: `[{"id":"4","name":"mcp__silphium-repo__repo_outline","arguments":"{}"}]`},
		},
	}
	srv := newProjectsTestServer(st, service.RepoConfig{})

	rec := doGet(t, srv.routes(), "/api/repo/projects")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		GeneratedAt string   `json:"generated_at"`
		ScanRoots   []string `json:"scan_roots"`
		Projects    []struct {
			Name    string   `json:"name"`
			Path    string   `json:"path"`
			Sources []string `json:"sources"`
			Exists  bool     `json:"exists"`
			IsGit   bool     `json:"is_git"`
			Calls   struct {
				Count  int            `json:"count"`
				LastAt *time.Time     `json:"last_at"`
				ByTool map[string]int `json:"by_tool"`
			} `json:"calls"`
		} `json:"projects"`
		Unattributed struct {
			Count  int            `json:"count"`
			LastAt *time.Time     `json:"last_at"`
			ByTool map[string]int `json:"by_tool"`
		} `json:"unattributed_calls"`
		Builtin struct {
			MCP   bool `json:"mcp_registered"`
			Skill bool `json:"skill_registered"`
		} `json:"builtin"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body.String())
	}
	if resp.GeneratedAt != "2027-01-01T08:40:00Z" {
		t.Errorf("generated_at = %q", resp.GeneratedAt)
	}
	if resp.ScanRoots == nil || len(resp.ScanRoots) != 0 {
		t.Errorf("scan_roots = %#v, want empty array", resp.ScanRoots)
	}
	if len(resp.Projects) != 3 {
		t.Fatalf("projects = %d, want 3 (alpha, beta, gone)", len(resp.Projects))
	}
	a, b, gone := resp.Projects[0], resp.Projects[1], resp.Projects[2]
	if a.Name != "Alpha KB" || a.Path != projA || !a.Exists || !a.IsGit {
		t.Errorf("alpha = %+v", a)
	}
	if strings.Join(a.Sources, ",") != "project,session,work_item" {
		t.Errorf("alpha sources = %v", a.Sources)
	}
	if a.Calls.Count != 3 || a.Calls.LastAt == nil || !a.Calls.LastAt.Equal(now.Add(time.Hour)) {
		t.Errorf("alpha calls = %+v", a.Calls)
	}
	if a.Calls.ByTool["repo_map"] != 2 || a.Calls.ByTool["repo_search_symbol"] != 1 || a.Calls.ByTool["repo_outline"] != 0 {
		t.Errorf("alpha by_tool = %v", a.Calls.ByTool)
	}
	if b.Name != "Beta WS" || strings.Join(b.Sources, ",") != "workspace,session" || b.IsGit {
		t.Errorf("beta = %+v", b)
	}
	if b.Calls.Count != 0 || b.Calls.LastAt != nil {
		t.Errorf("beta calls = %+v, want zero without last_at", b.Calls)
	}
	if b.Calls.ByTool["repo_map"] != 0 || len(b.Calls.ByTool) != 3 {
		t.Errorf("beta by_tool = %v", b.Calls.ByTool)
	}
	if gone.Name != "Gone KB" || gone.Path != missing || gone.Exists || gone.IsGit || gone.Calls.Count != 0 {
		t.Errorf("gone = %+v", gone)
	}
	if strings.Join(gone.Sources, ",") != "project" {
		t.Errorf("gone sources = %v", gone.Sources)
	}
	if resp.Unattributed.Count != 1 || resp.Unattributed.ByTool["repo_outline"] != 1 || resp.Unattributed.ByTool["repo_map"] != 0 {
		t.Errorf("unattributed = %+v, want only nobody's repo_outline", resp.Unattributed)
	}
	if resp.Unattributed.LastAt == nil || !resp.Unattributed.LastAt.Equal(now) {
		t.Errorf("unattributed last_at = %v, want %v", resp.Unattributed.LastAt, now)
	}
	if !resp.Builtin.MCP || !resp.Builtin.Skill {
		t.Errorf("builtin = %+v, want both registered", resp.Builtin)
	}
}

func TestRepoProjectsListBuiltinMissingAndStoreError(t *testing.T) {
	st := &stubRepoStore{}
	srv := newProjectsTestServer(st, service.RepoConfig{ScanRoots: []string{"~/code"}})
	rec := doGet(t, srv.routes(), "/api/repo/projects")
	if rec.Code != http.StatusOK {
		t.Fatalf("missing builtin should still be 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"mcp_registered":false`) || !strings.Contains(body, `"skill_registered":false`) {
		t.Errorf("builtin flags should be false: %s", body)
	}
	if !strings.Contains(body, `"scan_roots":["~/code"]`) {
		t.Errorf("scan_roots should echo config: %s", body)
	}

	st.err = errors.New("db down")
	rec = doGet(t, srv.routes(), "/api/repo/projects")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("store error status = %d, want 500", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "db down") {
		t.Errorf("error body = %s", rec.Body.String())
	}
}

func TestRepoProjectsDisabledWithoutAttachment(t *testing.T) {
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	rec := doGet(t, srv.routes(), "/api/repo/projects")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestRepoProjectsMethodNotAllowed(t *testing.T) {
	st := &stubRepoStore{}
	srv := newProjectsTestServer(st, service.RepoConfig{})
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/repo/projects", strings.NewReader("{}")))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
}

func TestRepoProjectsWhitelistAndErrors(t *testing.T) {
	base := makeDir(t, filepath.Join(t.TempDir(), "base"), false)
	proj := makeDir(t, filepath.Join(base, "proj"), true)
	if err := os.WriteFile(filepath.Join(proj, "main.go"), []byte("package main\n\nfunc Hello() {}\n\ntype World struct{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(base, "kb-gone")
	st := &stubRepoStore{
		kb: []store.KBProject{{Name: "proj", Path: proj}, {Name: "gone", Path: missing}},
	}
	srv := newProjectsTestServer(st, service.RepoConfig{})
	h := srv.routes()

	// Unknown path → 404 and no repo-map function is called.
	summaryCalls, buildCalls, searchCalls := 0, 0, 0
	origSummary, origBuild, origSearch := srv.repoProjects.summaryFn, srv.repoProjects.buildFn, srv.repoProjects.searchFn
	srv.repoProjects.summaryFn = func(ctx context.Context, root string) (repomap.Summary, error) {
		summaryCalls++
		return origSummary(ctx, root)
	}
	srv.repoProjects.buildFn = func(ctx context.Context, opt repomap.Options) (repomap.Result, error) {
		buildCalls++
		return origBuild(ctx, opt)
	}
	srv.repoProjects.searchFn = func(ctx context.Context, opt repomap.SearchOptions) (repomap.SearchResult, error) {
		searchCalls++
		return origSearch(ctx, opt)
	}
	unknown := url.QueryEscape(filepath.Join(base, "not-listed"))
	for _, target := range []string{
		"/api/repo/projects/summary?path=" + unknown,
		"/api/repo/projects/map?path=" + unknown,
		"/api/repo/projects/search?path=" + unknown + "&q=Hello",
	} {
		rec := doGet(t, h, target)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404 (%s)", target, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "项目不在列表中") {
			t.Errorf("%s: body = %s", target, rec.Body.String())
		}
	}
	// A path not in the list must not be stat'ed or indexed even if it exists.
	existingOutside := makeDir(t, filepath.Join(base, "outside"), true)
	rec := doGet(t, h, "/api/repo/projects/summary?path="+url.QueryEscape(existingOutside))
	if rec.Code != http.StatusNotFound {
		t.Errorf("outside project status = %d, want 404", rec.Code)
	}
	if summaryCalls+buildCalls+searchCalls != 0 {
		t.Errorf("repo-map functions called for rejected paths: summary=%d build=%d search=%d", summaryCalls, buildCalls, searchCalls)
	}

	// Listed but missing directory → 409.
	for _, target := range []string{
		"/api/repo/projects/summary?path=" + url.QueryEscape(missing),
		"/api/repo/projects/map?path=" + url.QueryEscape(missing),
		"/api/repo/projects/search?path=" + url.QueryEscape(missing) + "&q=Hello",
	} {
		rec := doGet(t, h, target)
		if rec.Code != http.StatusConflict {
			t.Errorf("%s: status = %d, want 409 (%s)", target, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "项目目录不存在") {
			t.Errorf("%s: body = %s", target, rec.Body.String())
		}
	}
	if summaryCalls+buildCalls+searchCalls != 0 {
		t.Errorf("repo-map functions called for missing directory")
	}

	// Missing path param → 404.
	rec = doGet(t, h, "/api/repo/projects/summary")
	if rec.Code != http.StatusNotFound {
		t.Errorf("missing path param status = %d, want 404", rec.Code)
	}
}

func TestRepoProjectsSummaryMapSearch(t *testing.T) {
	base := makeDir(t, filepath.Join(t.TempDir(), "base"), false)
	proj := makeDir(t, filepath.Join(base, "proj"), true)
	if err := os.WriteFile(filepath.Join(proj, "main.go"), []byte("package main\n\nfunc Hello() {}\n\ntype World struct{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := &stubRepoStore{kb: []store.KBProject{{Name: "proj", Path: proj}}}
	srv := newProjectsTestServer(st, service.RepoConfig{})
	h := srv.routes()
	p := url.QueryEscape(proj)

	// Summary: real repomap summary over the fixture.
	rec := doGet(t, h, "/api/repo/projects/summary?path="+p)
	if rec.Code != http.StatusOK {
		t.Fatalf("summary status = %d (%s)", rec.Code, rec.Body.String())
	}
	var sum repomap.Summary
	if err := json.Unmarshal(rec.Body.Bytes(), &sum); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	if sum.Files != 1 || sum.Symbols < 2 || sum.Root != proj || len(sum.Languages) != 1 || sum.Languages[0].Lang != "go" {
		t.Errorf("summary = %+v", sum)
	}

	// Map: real build; tokens default 1024, focus passed through.
	rec = doGet(t, h, "/api/repo/projects/map?path="+p+"&focus=Hello")
	if rec.Code != http.StatusOK {
		t.Fatalf("map status = %d (%s)", rec.Code, rec.Body.String())
	}
	var res repomap.Result
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode map: %v", err)
	}
	if res.Budget != repomap.DefaultTokens || !strings.Contains(res.Map, "Hello") {
		t.Errorf("map result budget=%d map=%q", res.Budget, res.Map)
	}
	// Out-of-range tokens → 400.
	rec = doGet(t, h, "/api/repo/projects/map?path="+p+"&tokens=5")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("tokens=5 status = %d, want 400 (%s)", rec.Code, rec.Body.String())
	}
	rec = doGet(t, h, "/api/repo/projects/map?path="+p+"&tokens=abc")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("tokens=abc status = %d, want 400", rec.Code)
	}
	rec = doGet(t, h, "/api/repo/projects/map?path="+p+"&tokens=2000")
	if rec.Code != http.StatusOK {
		t.Errorf("tokens=2000 status = %d, want 200", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Budget != 2000 {
		t.Errorf("budget = %d, want 2000", res.Budget)
	}

	// Search: real search, kind filter, limit, refs.
	rec = doGet(t, h, "/api/repo/projects/search?path="+p+"&q=Hello")
	if rec.Code != http.StatusOK {
		t.Fatalf("search status = %d (%s)", rec.Code, rec.Body.String())
	}
	var sr repomap.SearchResult
	if err := json.Unmarshal(rec.Body.Bytes(), &sr); err != nil {
		t.Fatalf("decode search: %v", err)
	}
	if len(sr.Hits) == 0 || sr.Hits[0].Signature == "" || sr.Hits[0].Path != "main.go" {
		t.Errorf("search hits = %+v", sr.Hits)
	}
	rec = doGet(t, h, "/api/repo/projects/search?path="+p+"&q=World&kind=type")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "World") {
		t.Errorf("kind=type search status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doGet(t, h, "/api/repo/projects/search?path="+p+"&q=Hello&kind=bogus")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bogus kind status = %d, want 400", rec.Code)
	}
	rec = doGet(t, h, "/api/repo/projects/search?path="+p)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("missing q status = %d, want 400", rec.Code)
	}
	rec = doGet(t, h, "/api/repo/projects/search?path="+p+"&q=Hello&limit=abc")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("limit=abc status = %d, want 400", rec.Code)
	}
	rec = doGet(t, h, "/api/repo/projects/search?path="+p+"&q=Hello&refs=maybe")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("refs=maybe status = %d, want 400", rec.Code)
	}
	rec = doGet(t, h, "/api/repo/projects/search?path="+p+"&q="+strings.Repeat("x", 129))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("long query status = %d, want 400", rec.Code)
	}
}

func TestRepoProjectsErrorMapping(t *testing.T) {
	base := makeDir(t, filepath.Join(t.TempDir(), "base"), false)
	proj := makeDir(t, filepath.Join(base, "proj"), true)
	st := &stubRepoStore{kb: []store.KBProject{{Name: "proj", Path: proj}}}
	srv := newProjectsTestServer(st, service.RepoConfig{})
	h := srv.routes()
	p := url.QueryEscape(proj)

	cases := []struct {
		name   string
		path   string
		inject error
		status int
		want   string
	}{
		{"summary timeout", "/api/repo/projects/summary?path=" + p, repomap.ErrTimeout, http.StatusGatewayTimeout, "索引超时"},
		{"map not dir", "/api/repo/projects/map?path=" + p, repomap.ErrNotDir, http.StatusNotFound, "不是目录"},
		{"search bad query", "/api/repo/projects/search?path=" + p + "&q=Hello", repomap.ErrBadQuery, http.StatusBadRequest, "参数不合法"},
		{"summary generic", "/api/repo/projects/summary?path=" + p, errors.New("boom"), http.StatusInternalServerError, "boom"},
	}
	for _, tc := range cases {
		srv.repoProjects.summaryFn = func(context.Context, string) (repomap.Summary, error) { return repomap.Summary{}, tc.inject }
		srv.repoProjects.buildFn = func(context.Context, repomap.Options) (repomap.Result, error) { return repomap.Result{}, tc.inject }
		srv.repoProjects.searchFn = func(context.Context, repomap.SearchOptions) (repomap.SearchResult, error) {
			return repomap.SearchResult{}, tc.inject
		}
		rec := doGet(t, h, tc.path)
		if rec.Code != tc.status {
			t.Errorf("%s: status = %d, want %d (%s)", tc.name, rec.Code, tc.status, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s: body = %s, want %q", tc.name, rec.Body.String(), tc.want)
		}
	}
}

func TestRepoProjectsScanSourceAppears(t *testing.T) {
	base := makeDir(t, filepath.Join(t.TempDir(), "base"), false)
	root := makeDir(t, filepath.Join(base, "code"), false)
	scanned := makeDir(t, filepath.Join(root, "scanned"), true)
	st := &stubRepoStore{}
	srv := newProjectsTestServer(st, service.RepoConfig{ScanRoots: []string{root}, ScanDepth: 1})
	rec := doGet(t, srv.routes(), "/api/repo/projects")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body.String())
	}
	var resp struct {
		Projects []projects.Project `json:"projects"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Projects) != 1 || resp.Projects[0].Path != scanned || strings.Join(resp.Projects[0].Sources, ",") != "scan" {
		t.Errorf("projects = %+v, want scanned scan source", resp.Projects)
	}
}
