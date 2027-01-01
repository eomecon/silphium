package projects

import (
	"os"
	"path/filepath"
	"testing"
)

func scanPaths(entries []Entry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Path)
	}
	return out
}

func TestScanFindsGitWorktreesWithinDepth(t *testing.T) {
	base := realTempDir(t)
	root := filepath.Join(base, "root")
	a := mkGitDir(t, filepath.Join(root, "a"))
	bc := mkGitDir(t, filepath.Join(root, "b", "c"))
	mkGitDir(t, filepath.Join(root, ".hidden", "x"))
	mkGitDir(t, filepath.Join(root, "node_modules", "y"))
	mkGitDir(t, filepath.Join(root, "vendor", "v"))
	// A symlinked directory must not be followed (nor reported as itself).
	if err := os.Symlink(a, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	got := Scan([]string{root}, 2)
	paths := scanPaths(got)
	if len(paths) != 2 || paths[0] != a || paths[1] != bc {
		t.Fatalf("depth=2 paths = %v, want [%s %s]", paths, a, bc)
	}
	for _, e := range got {
		if e.Source != SourceScan {
			t.Errorf("source = %q, want scan", e.Source)
		}
		if e.Name == "" {
			t.Errorf("entry %s has no name", e.Path)
		}
	}
	if got[0].Name != "a" || got[1].Name != "c" {
		t.Errorf("names = %q, %q; want a, c", got[0].Name, got[1].Name)
	}

	got = Scan([]string{root}, 1)
	paths = scanPaths(got)
	if len(paths) != 1 || paths[0] != a {
		t.Fatalf("depth=1 paths = %v, want [%s]", paths, a)
	}

	// depth 0 means the default 2.
	got = Scan([]string{root}, 0)
	if paths = scanPaths(got); len(paths) != 2 {
		t.Fatalf("depth=0 paths = %v, want 2 entries", paths)
	}

	// depth is capped at 4: a repo five levels down is not reached.
	deepRoot := filepath.Join(base, "deep")
	deep := mkGitDir(t, filepath.Join(deepRoot, "1", "2", "3", "4", "5"))
	if got = Scan([]string{deepRoot}, 99); len(got) != 0 {
		t.Fatalf("depth cap: got %v, want nothing (deep=%s)", scanPaths(got), deep)
	}
	four := mkGitDir(t, filepath.Join(deepRoot, "1", "2", "3", "4"))
	if got = Scan([]string{deepRoot}, 99); len(got) != 1 || got[0].Path != four {
		t.Fatalf("depth cap: got %v, want [%s]", scanPaths(got), four)
	}
}

func TestScanStopsAtGitRoot(t *testing.T) {
	base := realTempDir(t)
	outer := mkGitDir(t, filepath.Join(base, "outer"))
	mkGitDir(t, filepath.Join(outer, "nested"))
	got := Scan([]string{outer}, 2)
	if paths := scanPaths(got); len(paths) != 1 || paths[0] != outer {
		t.Fatalf("paths = %v, want only outer root", paths)
	}
}

func TestScanSkipsInvalidRootsAndDedupes(t *testing.T) {
	base := realTempDir(t)
	root := filepath.Join(base, "root")
	a := mkGitDir(t, filepath.Join(root, "a"))
	file := filepath.Join(base, "plain.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := Scan([]string{filepath.Join(base, "nope"), file, root, root}, 2)
	if paths := scanPaths(got); len(paths) != 1 || paths[0] != a {
		t.Fatalf("paths = %v, want [%s]", paths, a)
	}
	if got := Scan(nil, 2); len(got) != 0 {
		t.Fatalf("no roots: got %v, want none", scanPaths(got))
	}
}

func TestScanCapAndBudget(t *testing.T) {
	base := realTempDir(t)
	root := filepath.Join(base, "root")
	for _, name := range []string{"a", "b", "c"} {
		mkGitDir(t, filepath.Join(root, name))
	}

	oldCap := maxScanEntries
	maxScanEntries = 2
	got := Scan([]string{root}, 2)
	maxScanEntries = oldCap
	if len(got) != 2 {
		t.Fatalf("capped scan returned %d entries, want 2", len(got))
	}

	oldBudget := scanBudget
	scanBudget = 0
	got = Scan([]string{root}, 2)
	scanBudget = oldBudget
	if len(got) != 0 {
		t.Fatalf("zero-budget scan returned %d entries, want 0", len(got))
	}
}

func TestScanExpandsHome(t *testing.T) {
	base := realTempDir(t)
	t.Setenv("HOME", base)
	proj := mkGitDir(t, filepath.Join(base, "code", "p"))
	got := Scan([]string{"~/code"}, 2)
	if paths := scanPaths(got); len(paths) != 1 || paths[0] != proj {
		t.Fatalf("paths = %v, want [%s]", paths, proj)
	}
}
