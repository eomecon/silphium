package repomap

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func searchRepo(t *testing.T) string {
	t.Helper()
	isolateCache(t, true)
	root := t.TempDir()
	writeFile(t, root, "internal/cmdb/service.go", `package cmdb

type Service struct{}

func CreateCI(name string) error {
	return helper(name)
}

func createCI(name string) error { return nil }

func CreateCIFast(name string) error { return nil }

func MakeCreateCIHelper() error { return nil }
`)
	writeFile(t, root, "internal/cmdb/service_test.go", `package cmdb

func TestCreateCI(t *testing.T) {
	CreateCI("x")
}
`)
	writeFile(t, root, "cmd/main.go", `package main

func main() { _ = cmdb.CreateCI("y") }
`)
	writeFile(t, root, "internal/web/web.go", "package web\nfunc CreateCIWeb() {}\n")
	return root
}

func TestSearchMatchRanks(t *testing.T) {
	root := searchRepo(t)
	res, err := Search(context.Background(), SearchOptions{Root: root, Query: "CreateCI"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hits) < 4 {
		t.Fatalf("hits=%+v", res.Hits)
	}
	// Exact match first.
	if res.Hits[0].Name != "CreateCI" || res.Hits[0].Path != "internal/cmdb/service.go" || res.Hits[0].Line != 5 {
		t.Errorf("first hit = %+v", res.Hits[0])
	}
	// Then case-insensitive equal (createCI), then prefix (CreateCIFast / CreateCIWeb by path), then contains.
	var names []string
	for _, h := range res.Hits {
		names = append(names, h.Name)
	}
	idx := func(n string) int {
		for i, x := range names {
			if x == n {
				return i
			}
		}
		return -1
	}
	if a, b, c, d := idx("CreateCI"), idx("createCI"), idx("CreateCIFast"), idx("MakeCreateCIHelper"); a >= b || b >= c || c >= d || a < 0 {
		t.Errorf("rank order wrong: %v", names)
	}
	// Prefix hits sorted by path: internal/cmdb before internal/web.
	if idx("CreateCIFast") > idx("CreateCIWeb") {
		t.Errorf("path order wrong among prefix hits: %v", names)
	}
	if !strings.HasPrefix(res.Text, "repo_search_symbol: root=") || !strings.Contains(res.Text, "internal/cmdb/service.go:5  function  func CreateCI(name string) error") {
		t.Errorf("text = %s", res.Text)
	}
}

func TestSearchKindLimitAndScope(t *testing.T) {
	root := searchRepo(t)
	// Kind filter.
	res, err := Search(context.Background(), SearchOptions{Root: root, Query: "CreateCI", Kind: "function"})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range res.Hits {
		if h.Ref || h.Kind != "function" {
			t.Errorf("kind filter leaked: %+v", h)
		}
	}
	// Scope restricts to a subdirectory.
	scoped, err := Search(context.Background(), SearchOptions{Root: root, Scope: "internal/web", Query: "CreateCI"})
	if err != nil {
		t.Fatal(err)
	}
	if scoped.Scope != "internal/web" || scoped.Matches != 1 || scoped.Hits[0].Path != "internal/web/web.go" {
		t.Errorf("scoped result = %+v", scoped)
	}
	// Limit truncates and sets Truncated.
	lim, err := Search(context.Background(), SearchOptions{Root: root, Query: "CreateCI", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(lim.Hits) != 2 || !lim.Truncated || lim.Matches <= 2 {
		t.Errorf("limit result: hits=%d matches=%d truncated=%v", len(lim.Hits), lim.Matches, lim.Truncated)
	}
	if lim.Matches != res.Matches {
		t.Errorf("Matches should be pre-trim total: %d vs %d", lim.Matches, res.Matches)
	}
}

func TestSearchIncludeRefs(t *testing.T) {
	root := searchRepo(t)
	res, err := Search(context.Background(), SearchOptions{Root: root, Query: "CreateCI", IncludeRefs: true})
	if err != nil {
		t.Fatal(err)
	}
	sawRef := false
	for i, h := range res.Hits {
		if h.Ref {
			sawRef = true
			if h.Signature != "(ref)" {
				t.Errorf("ref signature = %q", h.Signature)
			}
			// The ref must directly follow the def of the same name.
			if i == 0 || res.Hits[i-1].Name != h.Name {
				t.Errorf("ref hit not directly after its def: %+v", res.Hits)
			}
		}
	}
	if !sawRef {
		t.Fatalf("expected ref hits: %+v", res.Hits)
	}
	if !strings.Contains(res.Text, "(ref)") {
		t.Errorf("text missing (ref): %s", res.Text)
	}
	// Refs count toward limit.
	small, err := Search(context.Background(), SearchOptions{Root: root, Query: "CreateCI", IncludeRefs: true, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(small.Hits) != 2 || !small.Truncated {
		t.Errorf("refs limit: %+v truncated=%v", small.Hits, small.Truncated)
	}
}

func TestSearchNoHitAndErrors(t *testing.T) {
	root := searchRepo(t)
	res, err := Search(context.Background(), SearchOptions{Root: root, Query: "NoSuchSymbolZZZ"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Matches != 0 || len(res.Hits) != 0 || res.Truncated {
		t.Errorf("no-hit result = %+v", res)
	}
	if !strings.Contains(res.Text, "无命中：已索引 ") || !strings.Contains(res.Text, "个定义") {
		t.Errorf("no-hit text = %q", res.Text)
	}
	if res.FilesIndexed != 4 || res.DefsIndexed == 0 {
		t.Errorf("indexed counts: files=%d defs=%d", res.FilesIndexed, res.DefsIndexed)
	}
	if _, err := Search(context.Background(), SearchOptions{Root: root, Query: "   "}); !errors.Is(err, ErrBadQuery) {
		t.Errorf("empty query err = %v", err)
	}
	if _, err := Search(context.Background(), SearchOptions{Root: root, Query: "x", Kind: "bogus"}); !errors.Is(err, ErrBadQuery) {
		t.Errorf("bad kind err = %v", err)
	}
	if _, err := Search(context.Background(), SearchOptions{Root: root, Query: "x", Limit: 500}); !errors.Is(err, ErrBadQuery) {
		t.Errorf("bad limit err = %v", err)
	}
	if _, err := Search(context.Background(), SearchOptions{Root: root, Query: strings.Repeat("a", 200)}); !errors.Is(err, ErrBadQuery) {
		t.Errorf("long query err = %v", err)
	}
	if _, err := Search(context.Background(), SearchOptions{Root: root, Scope: "internal/cmdb/service.go", Query: "CreateCI"}); !errors.Is(err, ErrNotDir) {
		t.Errorf("file scope err = %v", err)
	}
}
