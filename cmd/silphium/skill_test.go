package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/ops"
)

func TestParseSkillArgsReordersFlags(t *testing.T) {
	fs := newFlagSet("skill install")
	path := fs.String("path", "", "")
	key := fs.String("key", "", "")
	force := fs.Bool("force", false, "")
	args := []string{"--force", "repo/demo", "--key", "demo", "--path=skills/demo"}
	if err := parseSkillArgs(fs, args); err != nil {
		t.Fatalf("parseSkillArgs: %v", err)
	}
	if fs.NArg() != 1 || fs.Arg(0) != "repo/demo" {
		t.Fatalf("args = %v", fs.Args())
	}
	if !*force || *key != "demo" || *path != "skills/demo" {
		t.Fatalf("flags = %v %q %q", *force, *key, *path)
	}
}

func TestParseSkillArgsErrorsAndHelpers(t *testing.T) {
	fs := newFlagSet("skill list")
	if err := parseSkillArgs(fs, []string{"--bad"}); err == nil {
		t.Fatal("expected parse error")
	}
	fs2 := newFlagSet("skill show")
	if err := parseSkillArgs(fs2, []string{"--", "a", "b"}); err != nil {
		t.Fatalf("parse separator: %v", err)
	}
	if got := fs2.Args(); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("args after separator = %v", got)
	}
	fs3 := newFlagSet("skill install")
	_ = fs3.String("path", "", "")
	if err := parseSkillArgs(fs3, []string{"--path"}); err == nil {
		t.Fatal("expected missing flag value error")
	}
	if containsString([]string{"a", "b"}, "b") != true || containsString(nil, "a") != false {
		t.Fatal("containsString mismatch")
	}
	if got := oneLine("  hello\n\tworld  "); got != "hello world" {
		t.Fatalf("oneLine = %q", got)
	}
}

func TestRunSkillInstallRejectsInvalidOpsManifest(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("---\nname: demo-kit\ndescription: Demo\n---\n# Demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "ops.toml"), []byte("api_version = \"ops.silphium/v1\"\npackage = \"demo-kit\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	library := filepath.Join(t.TempDir(), "skills")
	t.Setenv("SILPHIUM_SKILLS_DIR", library)
	err := runSkillInstall([]string{src, "--endpoint", "ws://127.0.0.1:1"})
	if err == nil {
		t.Fatal("expected invalid manifest error")
	}
	if !errors.Is(err, ops.ErrValidation) {
		t.Fatalf("expected validation error, got %v", err)
	}
	if !strings.Contains(err.Error(), "能力包声明无效") {
		t.Fatalf("error lacks manifest context: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(library, "demo-kit")); !os.IsNotExist(statErr) {
		t.Fatalf("invalid manifest polluted library: %v", statErr)
	}
	if entries, readErr := os.ReadDir(library); readErr == nil && len(entries) > 0 {
		t.Fatalf("library should stay empty, got %d entries", len(entries))
	}
}
