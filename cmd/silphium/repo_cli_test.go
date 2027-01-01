package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/repomap"
)

func repoFixture(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SILPHIUM_REPOMAP_CACHE", "off")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"internal/cmdb/service.go": `package cmdb

type Service struct{}

func NewService() *Service { return &Service{} }

func (s *Service) CreateCI(name string) error { return validate(name) }

func validate(name string) error { return nil }
`,
		"internal/web/web.go": `package web

func Handler() { _ = "web" }
`,
		"cmd/app/main.go": `package main

import "example/cmdb"

func main() { cmdb.NewService().CreateCI("x") }
`,
		"internal/cmdb/service_test.go": `package cmdb

import "testing"

func TestCreateCI(t *testing.T) { _ = CreateCI("x") }
`,
		"notes.md": "# notes\n",
	}
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestRepoCLIMap(t *testing.T) {
	root := repoFixture(t)
	out, err := captureStdout(t, func() error {
		return runRepo([]string{"map", "--root", root, "--tokens", "400"})
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "repo_map: root="+root+" scope=. ") {
		t.Fatalf("map header = %q", out)
	}
	if !strings.Contains(out, "CreateCI") || !strings.Contains(out, "next: repo_outline ") {
		t.Errorf("map output missing symbols/hint: %s", out)
	}

	// JSON format carries the structured Result.
	out, err = captureStdout(t, func() error {
		return runRepo([]string{"map", "--root", root, "--format", "json"})
	})
	if err != nil {
		t.Fatal(err)
	}
	var res repomap.Result
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("json map: %v\n%s", err, out)
	}
	if res.Root != root || res.Scope != "." || res.FilesIndexed != 4 || len(res.Files) == 0 {
		t.Errorf("json result = %+v", res)
	}
	if res.Tokens != repomap.EstimateTokens(res.Map) || res.Tokens > res.Budget {
		t.Errorf("tokens %d budget %d", res.Tokens, res.Budget)
	}

	// Subdirectory positional path sets scope.
	out, err = captureStdout(t, func() error {
		return runRepo([]string{"map", "internal/cmdb", "--root", root, "--format", "json"})
	})
	if err != nil {
		t.Fatal(err)
	}
	res = repomap.Result{}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if res.Scope != "internal/cmdb" || res.FilesIndexed != 2 {
		t.Errorf("scoped map = %+v", res)
	}

	// tokens=300 on a repo too large for the budget → truncated (A3).
	for i := 0; i < 30; i++ {
		rel := "internal/gen/file" + strconv.Itoa(i) + ".go"
		body := "package gen\n\nfunc GeneratedFunction" + strconv.Itoa(i) + "(value string) string { return value }\n\ntype GeneratedType" + strconv.Itoa(i) + " struct{ Name string }\n"
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err = captureStdout(t, func() error {
		return runRepo([]string{"map", "--root", root, "--tokens", "300"})
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "truncated=true") || !strings.Contains(out, "tokens≈") {
		t.Errorf("expected truncated map: %s", out)
	}
	if !strings.Contains(out, "⋮") {
		t.Errorf("expected omission marker in trimmed map: %s", out)
	}
}

func TestRepoCLIMapFocusRanking(t *testing.T) {
	root := repoFixture(t)
	rank := func(focus string) int {
		args := []string{"map", "--root", root, "--format", "json", "--tokens", "800"}
		if focus != "" {
			args = append(args, "--focus", focus)
		}
		out, err := captureStdout(t, func() error { return runRepo(args) })
		if err != nil {
			t.Fatal(err)
		}
		var res repomap.Result
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatal(err)
		}
		for i, f := range res.Files {
			if f.Path == "internal/cmdb/service.go" {
				return i
			}
		}
		return -1
	}
	plain, focused := rank(""), rank("cmdb service CreateCI")
	if plain < 0 || focused < 0 {
		t.Fatalf("service.go missing: plain=%d focused=%d", plain, focused)
	}
	if focused > plain {
		t.Errorf("focus should not push cmdb/service.go later: plain=%d focused=%d", plain, focused)
	}
}

func TestRepoCLIMapErrors(t *testing.T) {
	root := repoFixture(t)
	if err := runRepo([]string{"map", "--root", root, "--tokens", "100"}); err == nil || !strings.Contains(err.Error(), "tokens 必须是 200–8000") {
		t.Errorf("tokens=100 err = %v", err)
	}
	if err := runRepo([]string{"map", "notes.md", "--root", root}); err == nil || !strings.Contains(err.Error(), "path 必须是目录") {
		t.Errorf("file as map path err = %v", err)
	}
	if err := runRepo([]string{"map", "../", "--root", root}); err == nil || !strings.Contains(err.Error(), "路径超出仓库根") {
		t.Errorf("escape err = %v", err)
	}
	if err := runRepo([]string{"map", "--root", root, "--format", "xml"}); err == nil {
		t.Errorf("bad format should fail")
	}
	if err := runRepo([]string{"bogus"}); err == nil || !strings.Contains(err.Error(), "未知 repo 子命令") {
		t.Errorf("unknown subcommand err = %v", err)
	}
	if err := runRepo([]string{"map", "a", "b"}); err == nil {
		t.Errorf("too many positionals should fail")
	}
}

func TestRepoCLIOutline(t *testing.T) {
	root := repoFixture(t)
	out, err := captureStdout(t, func() error {
		return runRepo([]string{"outline", "internal/cmdb/service.go", "--root", root})
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "repo_outline: root="+root+" file=internal/cmdb/service.go language=go") {
		t.Errorf("outline header: %s", out)
	}
	if !strings.Contains(out, "method      func (s *Service) CreateCI(name string) error") {
		t.Errorf("outline missing method: %s", out)
	}
	// --json emits structured Outline.
	out, err = captureStdout(t, func() error {
		return runRepo([]string{"outline", "internal/cmdb/service.go", "--root", root, "--json"})
	})
	if err != nil {
		t.Fatal(err)
	}
	var ol repomap.Outline
	if err := json.Unmarshal([]byte(out), &ol); err != nil {
		t.Fatalf("outline json: %v", err)
	}
	if !ol.Supported || ol.File != "internal/cmdb/service.go" || ol.Total == 0 {
		t.Errorf("outline json = %+v", ol)
	}
	// Unsupported language still succeeds with supported=false.
	out, err = captureStdout(t, func() error {
		return runRepo([]string{"outline", "notes.md", "--root", root})
	})
	if err != nil || !strings.Contains(out, "supported=false") {
		t.Errorf("unsupported outline: out=%q err=%v", out, err)
	}
	// Directory → error.
	if err := runRepo([]string{"outline", "internal", "--root", root}); err == nil || !strings.Contains(err.Error(), "path 必须是文件") {
		t.Errorf("directory outline err = %v", err)
	}
	// Missing positional → usage error.
	if err := runRepo([]string{"outline", "--root", root}); err == nil {
		t.Errorf("missing path should fail")
	}
	// Flag before positional also works.
	out, err = captureStdout(t, func() error {
		return runRepo([]string{"outline", "--json", "internal/cmdb/service.go", "--root", root})
	})
	if err != nil || !strings.Contains(out, `"file": "internal/cmdb/service.go"`) {
		t.Errorf("flag-before-positional: out=%q err=%v", out, err)
	}
}

func TestRepoCLISymbols(t *testing.T) {
	root := repoFixture(t)
	out, err := captureStdout(t, func() error {
		return runRepo([]string{"symbols", "CreateCI", "--root", root})
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "repo_search_symbol: root="+root+" scope=. query=CreateCI") {
		t.Errorf("symbols header: %s", out)
	}
	if !strings.Contains(out, "internal/cmdb/service.go:7  method  func (s *Service) CreateCI(name string) error") {
		t.Errorf("symbols missing def: %s", out)
	}
	// --refs adds reference lines.
	out, err = captureStdout(t, func() error {
		return runRepo([]string{"symbols", "CreateCI", "--root", root, "--refs", "--json"})
	})
	if err != nil {
		t.Fatal(err)
	}
	var res repomap.SearchResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("symbols json: %v", err)
	}
	sawRef := false
	for _, h := range res.Hits {
		if h.Ref {
			sawRef = true
		}
	}
	if !sawRef {
		t.Errorf("expected ref hits: %+v", res.Hits)
	}
	// --kind filter and --path scope.
	out, err = captureStdout(t, func() error {
		return runRepo([]string{"symbols", "CreateCI", "--root", root, "--kind", "method", "--path", "internal/cmdb", "--json"})
	})
	if err != nil {
		t.Fatal(err)
	}
	res = repomap.SearchResult{}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if res.Scope != "internal/cmdb" || len(res.Hits) != 1 || res.Hits[0].Kind != "method" {
		t.Errorf("filtered symbols = %+v", res)
	}
	// Invalid kind, missing query.
	if err := runRepo([]string{"symbols", "x", "--root", root, "--kind", "bogus"}); err == nil {
		t.Errorf("bad kind should fail")
	}
	if err := runRepo([]string{"symbols", "--root", root}); err == nil {
		t.Errorf("missing query should fail")
	}
	// Help succeeds.
	if err := runRepo([]string{"help"}); err != nil {
		t.Errorf("help err = %v", err)
	}
}
