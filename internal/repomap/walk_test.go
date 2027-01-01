package repomap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWalkSkipsBinaryLargeAndMin(t *testing.T) {
	isolateCache(t, true)
	root := t.TempDir()
	writeFile(t, root, "good.go", "package good\nfunc Good() {}\n")
	writeFile(t, root, "binary.go", "package b\x00\x01\x02\xff\xfe")
	big := "package big\n// " + strings.Repeat("x", MaxFileBytes+10) + "\n"
	writeFile(t, root, "big.go", big)
	writeFile(t, root, "bundle.min.js", "function minified(){}")
	if err := os.Symlink(filepath.Join(root, "good.go"), filepath.Join(root, "sym.go")); err != nil {
		t.Logf("symlink skipped: %v", err)
	}
	res, err := collectFiles(root, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.sources) != 1 || res.sources[0].rel != "good.go" {
		t.Fatalf("sources=%+v", res.sources)
	}
	if res.skipped != 2 {
		t.Fatalf("skipped=%d, want 2 (binary + oversized)", res.skipped)
	}
}

func TestWalkMaxFilesLimit(t *testing.T) {
	isolateCache(t, true)
	root := t.TempDir()
	for _, n := range []string{"a.go", "b.go", "c.go", "d.go"} {
		writeFile(t, root, n, "package p\nfunc F() {}\n")
	}
	old := maxFiles
	maxFiles = 2
	defer func() { maxFiles = old }()
	res, err := collectFiles(root, root)
	if err != nil {
		t.Fatal(err)
	}
	if !res.fileLimitHit {
		t.Fatal("want fileLimitHit")
	}
	if len(res.sources) != 2 || res.sources[0].rel != "a.go" || res.sources[1].rel != "b.go" {
		t.Fatalf("sources=%+v", res.sources)
	}
}

func TestBuildFileLimitNote(t *testing.T) {
	isolateCache(t, true)
	root := t.TempDir()
	for _, n := range []string{"a.go", "b.go", "c.go"} {
		writeFile(t, root, n, "package p\nfunc Shared() {}\n")
	}
	old := maxFiles
	maxFiles = 1
	defer func() { maxFiles = old }()
	res, err := Build(t.Context(), Options{Root: root, Path: root})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || !strings.Contains(strings.SplitN(res.Map, "\n", 2)[0], "note=file_limit") {
		t.Fatalf("want note=file_limit and truncated, got: %s", res.Map)
	}
}
