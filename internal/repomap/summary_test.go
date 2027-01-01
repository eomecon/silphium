package repomap

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestSummaryCountsLanguagesAndSkips(t *testing.T) {
	isolateCache(t, true)
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(parent, "repo")
	writeFile(t, root, "a.go", "package a\n\nfunc Alpha() {}\n\ntype T struct{}\n\nfunc (T) Method() {}\n")
	writeFile(t, root, "b.go", "package b\n\nfunc Beta() {}\n\nfunc gamma() {}\n")
	writeFile(t, root, "web/c.ts", "export function charlie(x: number): number { return x; }\nexport interface Shape { area(): number }\n")
	writeFile(t, root, "py/d.py", "def delta():\n    return 1\n\nclass E:\n    pass\n")
	writeFile(t, root, "bad.go", "package bad\n\nfunc Broken( {\n")
	writeFile(t, root, ".env", "SECRET=1\n")
	writeFile(t, root, "node_modules/x/index.js", "export function ignored() {}\n")

	sum, err := Summarize(context.Background(), root)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if sum.Root != root {
		t.Errorf("Root = %q, want %q", sum.Root, root)
	}
	// 5 collected source files; bad.go fails to parse and is counted as skipped.
	if sum.Files != 5 {
		t.Errorf("Files = %d, want 5", sum.Files)
	}
	if sum.Skipped != 1 {
		t.Errorf("Skipped = %d, want 1", sum.Skipped)
	}
	if sum.Truncated {
		t.Errorf("Truncated = true, want false")
	}
	if sum.Symbols < 8 {
		t.Errorf("Symbols = %d, want >= 8", sum.Symbols)
	}
	if len(sum.Languages) != 3 {
		t.Fatalf("Languages = %+v, want 3", sum.Languages)
	}
	if sum.Languages[0].Lang != "go" || sum.Languages[0].Files != 2 {
		t.Errorf("Languages[0] = %+v, want go/2", sum.Languages[0])
	}
	if sum.Languages[1].Lang != "python" || sum.Languages[2].Lang != "typescript" {
		t.Errorf("Languages tail = %+v, want python then typescript", sum.Languages[1:])
	}
	total := 0
	for _, lc := range sum.Languages {
		total += lc.Symbols
		if lc.Symbols == 0 {
			t.Errorf("language %s has 0 symbols", lc.Lang)
		}
	}
	if total != sum.Symbols {
		t.Errorf("language symbols sum = %d, Summary.Symbols = %d", total, sum.Symbols)
	}
	if _, err := json.Marshal(sum); err != nil {
		t.Errorf("marshal: %v", err)
	}
}

func TestSummaryTruncatedByMaxFiles(t *testing.T) {
	isolateCache(t, true)
	root := t.TempDir()
	writeFile(t, root, "a.go", "package a\n\nfunc Alpha() {}\n")
	writeFile(t, root, "b.go", "package a\n\nfunc Beta() {}\n")
	writeFile(t, root, "c.go", "package a\n\nfunc Gamma() {}\n")
	old := maxFiles
	maxFiles = 2
	defer func() { maxFiles = old }()

	sum, err := Summarize(context.Background(), root)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if !sum.Truncated {
		t.Errorf("Truncated = false, want true")
	}
	if sum.Files != 2 {
		t.Errorf("Files = %d, want 2", sum.Files)
	}
}

func TestSummaryErrors(t *testing.T) {
	root := t.TempDir()
	file := writeFile(t, root, "a.go", "package a\n\nfunc Alpha() {}\n")

	if _, err := Summarize(context.Background(), "  "); !errors.Is(err, ErrNoPath) {
		t.Errorf("empty path err = %v, want ErrNoPath", err)
	}
	if _, err := Summarize(context.Background(), filepath.Join(root, "missing")); !errors.Is(err, ErrNoPath) {
		t.Errorf("missing path err = %v, want ErrNoPath", err)
	}
	if _, err := Summarize(context.Background(), file); !errors.Is(err, ErrNotDir) {
		t.Errorf("file path err = %v, want ErrNotDir", err)
	}
}

func TestSummarySensitiveFileNotRead(t *testing.T) {
	isolateCache(t, false)
	root := t.TempDir()
	writeFile(t, root, "a.go", "package a\n\nfunc Alpha() {}\n")
	writeFile(t, root, ".env", "SENTINEL_SECRET=1\n")
	writeFile(t, root, "config/credentials.json", "{\"token\":\"SENTINEL_SECRET\"}\n")

	sum, err := Summarize(context.Background(), root)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if sum.Files != 1 {
		t.Errorf("Files = %d, want 1", sum.Files)
	}
	// Nothing derived from the secret files may reach the summary output or
	// the summary cache directory.
	out, _ := json.Marshal(sum)
	if strings.Contains(string(out), "SENTINEL") {
		t.Errorf("summary output leaked a secret sentinel")
	}
}
