package projects

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func mkGitDir(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func realTempDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestMergeDedupesByCanonicalPathAndKeepsSourceOrder(t *testing.T) {
	base := realTempDir(t)
	repo := mkGitDir(t, filepath.Join(base, "silphium"))
	link := filepath.Join(base, "silphium-link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(base, "notes")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}

	got := Merge([]Entry{
		{Name: "repo-map", Path: link, Source: SourceSession},
		{Name: "silphium-ws", Path: link, Source: SourceWorkspace},
		{Name: "silphium-kb", Path: repo + "/", Source: SourceProject},
		{Name: "silphium", Path: repo, Source: SourceScan},
		{Path: "", Source: SourceProject},
		{Path: "   ", Source: SourceWorkspace},
	})
	if len(got) != 1 {
		t.Fatalf("got %d projects, want 1: %+v", len(got), got)
	}
	p := got[0]
	if p.Path != repo {
		t.Errorf("Path = %q, want canonical %q", p.Path, repo)
	}
	if p.Name != "silphium-kb" {
		t.Errorf("Name = %q, want project name silphium-kb", p.Name)
	}
	wantSources := []string{"project", "workspace", "session", "scan"}
	if !reflect.DeepEqual(p.Sources, wantSources) {
		t.Errorf("Sources = %v, want %v", p.Sources, wantSources)
	}
	if !p.Exists || !p.IsGit {
		t.Errorf("Exists=%v IsGit=%v, want true/true", p.Exists, p.IsGit)
	}
}

func TestMergeNamesAndFlags(t *testing.T) {
	base := realTempDir(t)
	plain := filepath.Join(base, "plain-dir")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(base, "missing-dir")

	got := Merge([]Entry{
		{Name: "WS Name", Path: plain, Source: SourceWorkspace},
		{Name: "ignored-session-name", Path: plain, Source: SourceSession},
		{Path: gone, Source: SourceScan},
	})
	if len(got) != 2 {
		t.Fatalf("got %d projects, want 2: %+v", len(got), got)
	}
	byPath := map[string]Project{}
	for _, p := range got {
		byPath[p.Path] = p
	}
	pl := byPath[plain]
	if pl.Name != "WS Name" {
		t.Errorf("workspace name = %q, want WS Name", pl.Name)
	}
	if !pl.Exists || pl.IsGit {
		t.Errorf("plain Exists=%v IsGit=%v, want true/false", pl.Exists, pl.IsGit)
	}
	if !reflect.DeepEqual(pl.Sources, []string{"workspace", "session"}) {
		t.Errorf("plain Sources = %v", pl.Sources)
	}
	g := byPath[gone]
	if g.Name != "missing-dir" {
		t.Errorf("fallback name = %q, want base name", g.Name)
	}
	if g.Exists || g.IsGit {
		t.Errorf("missing Exists=%v IsGit=%v, want false/false", g.Exists, g.IsGit)
	}
}

func TestMergeSortsByNameCaseInsensitiveThenPath(t *testing.T) {
	base := realTempDir(t)
	// Same lower-cased name in two directories → tie broken by path.
	zDir := filepath.Join(base, "z", "Same")
	xDir := filepath.Join(base, "a", "same")
	for _, d := range []string{zDir, xDir, filepath.Join(base, "Beta"), filepath.Join(base, "alpha")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got := Merge([]Entry{
		{Path: zDir, Source: SourceScan},
		{Path: xDir, Source: SourceScan},
		{Name: "Beta", Path: filepath.Join(base, "Beta"), Source: SourceProject},
		{Name: "alpha", Path: filepath.Join(base, "alpha"), Source: SourceProject},
	})
	want := []string{"alpha", "Beta", "same", "Same"}
	if len(got) != len(want) {
		t.Fatalf("got %d projects, want %d", len(got), len(want))
	}
	for i, p := range got {
		if p.Name != want[i] {
			t.Errorf("got[%d].Name = %q, want %q", i, p.Name, want[i])
		}
	}
	if got[2].Path != xDir || got[3].Path != zDir {
		t.Errorf("tie order = %q, %q; want %q, %q", got[2].Path, got[3].Path, xDir, zDir)
	}
}

func TestMergeGitFileCounts(t *testing.T) {
	base := realTempDir(t)
	wt := filepath.Join(base, "worktree")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: /elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := Merge([]Entry{{Path: wt, Source: SourceScan}})
	if len(got) != 1 || !got[0].IsGit {
		t.Fatalf("git worktree file should count as git: %+v", got)
	}
}

func TestExpandHome(t *testing.T) {
	home := realTempDir(t)
	t.Setenv("HOME", home)
	if got := expandHome("~/code/x"); got != filepath.Join(home, "code", "x") {
		t.Errorf("expandHome(~/code/x) = %q", got)
	}
	if got := expandHome("~"); got != home {
		t.Errorf("expandHome(~) = %q", got)
	}
	if got := expandHome("  /tmp/a/../b  "); got != "/tmp/b" {
		t.Errorf("expandHome(/tmp/a/../b) = %q", got)
	}
	if got := expandHome(""); got != "" {
		t.Errorf("expandHome(empty) = %q", got)
	}
}
