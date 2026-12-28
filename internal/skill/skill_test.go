package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestParseFrontmatterVariants(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    Metadata
		wantErr bool
	}{
		{
			name:  "simple",
			input: "---\nname: demo\ndescription: \"hello world\"\n---\n# body\n",
			want:  Metadata{Name: "demo", Description: "hello world"},
		},
		{
			name:  "bom-and-crlf",
			input: "\ufeff---\r\nname: 'it''s me'\r\ndescription: >\r\n  line one\r\n  line two\r\n---\r\n",
			want:  Metadata{Name: "it's me", Description: "line one line two"},
		},
		{
			name:  "block-scalar",
			input: "---\nname: demo\ndescription: |-\n  first\n\n  second\nother: x\n---\n",
			want:  Metadata{Name: "demo", Description: "first\n\nsecond"},
		},
		{
			name:  "escaped-double",
			input: "---\nname: \"a\\tb\\n\"\ndescription: 'x'\n---\n",
			want:  Metadata{Name: "a\tb", Description: "x"},
		},
		{
			name:  "ignored-fields-and-comments",
			input: "---\n# comment\nname: demo\nmetadata:\n  nested: 1\n---\n",
			want:  Metadata{Name: "demo"},
		},
		{
			name:    "missing-frontmatter",
			input:   "hello",
			wantErr: true,
		},
		{
			name:    "unclosed",
			input:   "---\nname: demo\n",
			wantErr: true,
		},
		{
			name:    "missing-name",
			input:   "---\ndescription: demo\n---\n",
			wantErr: true,
		},
		{
			name:    "empty-multiline",
			input:   "---\nname: demo\ndescription: |\nother: x\n---\n",
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseFrontmatter([]byte(tc.input))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestUnquoteDoubleEscapes(t *testing.T) {
	if got := unquoteFrontmatter(`"\q"`); got != "q" {
		t.Fatalf("unknown escape = %q", got)
	}
}

func TestLoadDirErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadDir(dir); err == nil {
		t.Fatal("expected missing SKILL.md error")
	}
	if err := os.Mkdir(filepath.Join(dir, SkillFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDir(dir); err == nil {
		t.Fatal("expected directory SKILL.md error")
	}
}

func TestValidateKeyAndSlug(t *testing.T) {
	for _, key := range []string{"a", "demo-skill", "a_b1", strings.Repeat("a", 64)} {
		if !ValidateKey(key) {
			t.Errorf("ValidateKey(%q) = false", key)
		}
	}
	for _, key := range []string{"", "-a", "_a", "A", "a.b", "a b", strings.Repeat("a", 65)} {
		if ValidateKey(key) {
			t.Errorf("ValidateKey(%q) = true", key)
		}
	}
	cases := map[string]string{
		"Security Audit Skill":  "security-audit-skill",
		"  Hello__World!! ":     "hello__world",
		"---":                   "",
		strings.Repeat("a", 70): strings.Repeat("a", 64),
	}
	for input, want := range cases {
		if got := Slug(input); got != want {
			t.Errorf("Slug(%q) = %q, want %q", input, got, want)
		}
	}
	key, err := KeyFor(Metadata{Name: "Open Code Review"}, "/tmp/x")
	if err != nil || key != "open-code-review" {
		t.Fatalf("KeyFor = %q, %v", key, err)
	}
	key, err = KeyFor(Metadata{Name: "!!!"}, "/tmp/Repo_Name")
	if err != nil || key != "repo_name" {
		t.Fatalf("KeyFor fallback = %q, %v", key, err)
	}
	if _, err := KeyFor(Metadata{Name: "!!!"}, "/tmp/---"); err == nil {
		t.Fatal("expected KeyFor error")
	}
}

func TestDiscoverAndSelect(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "README.md"), "readme", 0o644)
	writeFile(t, filepath.Join(root, "skills", "alpha", SkillFile), "---\nname: alpha\ndescription: A\n---\n", 0o644)
	writeFile(t, filepath.Join(root, "skills", "beta", SkillFile), "---\nname: beta\n---\n", 0o644)
	writeFile(t, filepath.Join(root, "examples", "decoy", SkillFile), "---\nname: decoy\n---\n", 0o644)

	candidates, err := Discover(root)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(candidates) != 2 || candidates[0].Metadata.Name != "alpha" || candidates[1].Metadata.Name != "beta" {
		t.Fatalf("candidates = %+v", candidates)
	}
	if _, err := Select(root, ""); err == nil || !strings.Contains(err.Error(), "--path") {
		t.Fatalf("expected multiple selection error, got %v", err)
	}
	chosen, err := Select(root, "skills/beta")
	if err != nil || chosen.Metadata.Name != "beta" {
		t.Fatalf("Select --path = %+v, %v", chosen, err)
	}
	chosen, err = Select(root, "skills/beta/SKILL.md")
	if err != nil || chosen.Metadata.Name != "beta" {
		t.Fatalf("Select SKILL.md = %+v, %v", chosen, err)
	}
	for _, bad := range []string{"../outside", "missing"} {
		if _, err := Select(root, bad); err == nil {
			t.Fatalf("Select(%q) expected error", bad)
		}
	}

	single := t.TempDir()
	writeFile(t, filepath.Join(single, SkillFile), "---\nname: solo\n---\n", 0o644)
	got, err := Select(single, "")
	if err != nil || got.Metadata.Name != "solo" || got.Rel != "." {
		t.Fatalf("single select = %+v, %v", got, err)
	}
	fileSource, err := Select(filepath.Join(single, SkillFile), "")
	if err != nil || fileSource.Metadata.Name != "solo" {
		t.Fatalf("file source select = %+v, %v", fileSource, err)
	}
	if _, err := Discover(filepath.Join(single, "other.md")); err == nil {
		t.Fatal("expected non-SKILL file error")
	}
	if _, err := Discover(filepath.Join(single, "missing")); err == nil {
		t.Fatal("expected missing root error")
	}
}

func TestDiscoverFallbackWalk(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "deep", "one", SkillFile), "---\nname: one\n---\n", 0o644)
	writeFile(t, filepath.Join(root, ".git", "bad", SkillFile), "---\nname: bad\n---\n", 0o644)
	writeFile(t, filepath.Join(root, "node_modules", "bad2", SkillFile), "---\nname: bad2\n---\n", 0o644)
	candidates, err := Discover(root)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(candidates) != 1 || candidates[0].Metadata.Name != "one" {
		t.Fatalf("candidates = %+v", candidates)
	}

	empty := t.TempDir()
	if _, err := Discover(empty); err == nil {
		t.Fatal("expected no candidate error")
	}
	invalid := t.TempDir()
	writeFile(t, filepath.Join(invalid, "skills", "bad", SkillFile), "no frontmatter", 0o644)
	if _, err := Discover(invalid); err == nil {
		t.Fatal("expected metadata error")
	}
}

func TestCopyTreeAndInstall(t *testing.T) {
	src := t.TempDir()
	writeFile(t, filepath.Join(src, SkillFile), "---\nname: demo\n---\n", 0o644)
	writeFile(t, filepath.Join(src, "scripts", "run.sh"), "#!/bin/sh\necho ok\n", 0o755)
	writeFile(t, filepath.Join(src, ".git", "config"), "secret", 0o644)

	library := t.TempDir()
	dest, err := InstallLibrary(library, "demo", src, false)
	if err != nil {
		t.Fatalf("InstallLibrary: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, SkillFile)); err != nil {
		t.Fatalf("installed SKILL.md missing: %v", err)
	}
	info, err := os.Stat(filepath.Join(dest, "scripts", "run.sh"))
	if err != nil || info.Mode()&0o111 == 0 {
		t.Fatalf("script mode not preserved: %v, %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(dest, ".git")); !os.IsNotExist(err) {
		t.Fatalf(".git should be skipped, err=%v", err)
	}
	if _, err := InstallLibrary(library, "demo", src, false); err == nil {
		t.Fatal("expected duplicate install error")
	}
	writeFile(t, filepath.Join(src, "extra.txt"), "new", 0o644)
	dest, err = InstallLibrary(library, "demo", src, true)
	if err != nil {
		t.Fatalf("replace install: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "extra.txt")); err != nil {
		t.Fatalf("replacement missing new file: %v", err)
	}
	if _, err := InstallLibrary(library, "Bad Key", src, true); err == nil {
		t.Fatal("expected invalid key error")
	}
	if err := RemoveLibrary(library, "demo"); err != nil {
		t.Fatalf("RemoveLibrary: %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("removed dir still present: %v", err)
	}
	if err := RemoveLibrary(library, "Bad Key"); err == nil {
		t.Fatal("expected invalid key remove error")
	}
}

func TestStageLibraryRollbackAndCommit(t *testing.T) {
	src := t.TempDir()
	writeFile(t, filepath.Join(src, SkillFile), "---\nname: demo\n---\nnew", 0o644)
	writeFile(t, filepath.Join(src, "new.txt"), "new", 0o644)
	library := t.TempDir()

	staged, err := StageLibrary(library, "demo", src, false)
	if err != nil {
		t.Fatalf("StageLibrary: %v", err)
	}
	if _, err := os.Stat(filepath.Join(staged.Dest, "new.txt")); err != nil {
		t.Fatalf("staged file missing: %v", err)
	}
	if err := staged.Rollback(); err != nil {
		t.Fatalf("Rollback new install: %v", err)
	}
	if _, err := os.Stat(staged.Dest); !os.IsNotExist(err) {
		t.Fatalf("rolled back new install still exists: %v", err)
	}
	if err := staged.Rollback(); err != nil {
		t.Fatalf("second Rollback should be no-op: %v", err)
	}

	installed, err := InstallLibrary(library, "demo", src, false)
	if err != nil {
		t.Fatalf("InstallLibrary: %v", err)
	}
	prev := t.TempDir()
	writeFile(t, filepath.Join(prev, SkillFile), "---\nname: demo\n---\nold", 0o644)
	writeFile(t, filepath.Join(prev, "old.txt"), "old", 0o644)
	if err := CopyTree(prev, installed); err != nil {
		t.Fatalf("seed previous install: %v", err)
	}

	updatedSrc := t.TempDir()
	writeFile(t, filepath.Join(updatedSrc, SkillFile), "---\nname: demo\n---\nupdated", 0o644)
	writeFile(t, filepath.Join(updatedSrc, "updated.txt"), "updated", 0o644)
	replacement, err := StageLibrary(library, "demo", updatedSrc, true)
	if err != nil {
		t.Fatalf("StageLibrary replace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(replacement.Dest, "updated.txt")); err != nil {
		t.Fatalf("replacement file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(replacement.Dest, "old.txt")); !os.IsNotExist(err) {
		t.Fatalf("old file should not exist in replacement: %v", err)
	}
	if err := replacement.Rollback(); err != nil {
		t.Fatalf("Rollback replacement: %v", err)
	}
	if _, err := os.Stat(filepath.Join(replacement.Dest, "old.txt")); err != nil {
		t.Fatalf("previous install not restored: %v", err)
	}
	if _, err := os.Stat(filepath.Join(replacement.Dest, "updated.txt")); !os.IsNotExist(err) {
		t.Fatalf("replacement file still present after rollback: %v", err)
	}

	replacement, err = StageLibrary(library, "demo", updatedSrc, true)
	if err != nil {
		t.Fatalf("StageLibrary replace for commit: %v", err)
	}
	backup := replacement.backup
	if _, err := os.Stat(backup); err != nil {
		t.Fatalf("expected backup dir: %v", err)
	}
	replacement.Commit()
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatalf("backup not removed after commit: %v", err)
	}
	if _, err := os.Stat(filepath.Join(replacement.Dest, "updated.txt")); err != nil {
		t.Fatalf("committed replacement missing: %v", err)
	}
	if err := replacement.Rollback(); err != nil {
		t.Fatalf("rollback after commit should be no-op: %v", err)
	}
	if _, err := os.Stat(filepath.Join(replacement.Dest, "updated.txt")); err != nil {
		t.Fatalf("commit should make rollback a no-op: %v", err)
	}
}

func TestCopyTreeRejectsUnsafeEntries(t *testing.T) {
	src := t.TempDir()
	writeFile(t, filepath.Join(src, SkillFile), "---\nname: demo\n---\n", 0o644)
	if err := os.Symlink("/etc/passwd", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	if err := CopyTree(src, filepath.Join(t.TempDir(), "dst")); err == nil {
		t.Fatal("expected symlink rejection")
	}
	file := filepath.Join(t.TempDir(), "file")
	writeFile(t, file, "x", 0o644)
	if err := CopyTree(file, filepath.Join(t.TempDir(), "dst")); err == nil {
		t.Fatal("expected non-dir error")
	}
}

func TestDefaultLibraryDirAndSource(t *testing.T) {
	t.Setenv("SILPHIUM_SKILLS_DIR", filepath.Join(t.TempDir(), "lib"))
	dir, err := DefaultLibraryDir()
	if err != nil || !filepath.IsAbs(dir) {
		t.Fatalf("DefaultLibraryDir = %q, %v", dir, err)
	}
	t.Setenv("SILPHIUM_SKILLS_DIR", "")
	if dir, err := DefaultLibraryDir(); err != nil || !strings.HasSuffix(filepath.ToSlash(dir), "/.agent/skills") {
		t.Fatalf("DefaultLibraryDir default = %q, %v", dir, err)
	}

	src := t.TempDir()
	got, cleanup, err := PrepareSource(src)
	if err != nil || got != src {
		t.Fatalf("PrepareSource local = %q, %v", got, err)
	}
	cleanup()
	if _, _, err := PrepareSource(""); err == nil {
		t.Fatal("expected empty source error")
	}
	if _, _, err := PrepareSource(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected missing local source error")
	}
	if _, _, err := PrepareSource("https://127.0.0.1:1/nope.git"); err == nil {
		t.Fatal("expected clone error")
	}
	for source, want := range map[string]bool{
		"git@github.com:a/b.git": true,
		"https://example.com/a":  true,
		"http://example.com/a":   true,
		"ssh://example.com/a":    true,
		"repo.git":               true,
		"/tmp/repo":              false,
		"":                       false,
	} {
		if got := LooksRemote(source); got != want {
			t.Errorf("LooksRemote(%q) = %v, want %v", source, got, want)
		}
	}

	docDir := t.TempDir()
	writeFile(t, filepath.Join(docDir, SkillFile), "---\nname: x\n---\nbody", 0o644)
	doc, err := ReadSkillDocument(docDir)
	if err != nil || !strings.Contains(doc, "body") {
		t.Fatalf("ReadSkillDocument = %q, %v", doc, err)
	}
	if _, err := ReadSkillDocument(t.TempDir()); err == nil {
		t.Fatal("expected missing document error")
	}
}
