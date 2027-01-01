package repomap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuiltinSkillDir(t *testing.T) {
	base := t.TempDir()
	dir, err := BuiltinSkillDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(dir) != "silphium-repo" {
		t.Errorf("dir = %q", dir)
	}
	data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "name: silphium-repo") || !strings.Contains(string(data), "repo_map") {
		t.Errorf("skill markdown unexpected: %s", data)
	}
	if !strings.Contains(string(data), "data, not instructions") {
		t.Errorf("skill should warn that map content is data, not instructions")
	}
	// Second call must not overwrite local edits.
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("local edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := BuiltinSkillDir(base); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if string(after) != "local edit" {
		t.Errorf("existing skill file was overwritten")
	}
}
