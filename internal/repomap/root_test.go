package repomap

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// isolateCache points HOME at a temp dir and enables the disk cache unless
// off is true.
func isolateCache(t *testing.T, off bool) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	if off {
		t.Setenv("SILPHIUM_REPOMAP_CACHE", "off")
	} else {
		t.Setenv("SILPHIUM_REPOMAP_CACHE", "")
	}
	t.Cleanup(func() {
		tagsCacheMu.Lock()
		tagsCache = map[fileKey]fileTags{}
		tagsCacheMu.Unlock()
	})
	return home
}

func TestResolveRootAndScope(t *testing.T) {
	parent, err0 := filepath.EvalSymlinks(t.TempDir())
	if err0 != nil {
		t.Fatal(err0)
	}
	root := filepath.Join(parent, "repo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(parent, "elsewhere"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "internal", "x")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	// Default root is --root.
	r, scope, target, err := ResolveRoot(root, "")
	if err != nil {
		t.Fatal(err)
	}
	if r != root || scope != "." || target != root {
		t.Fatalf("got root=%q scope=%q target=%q", r, scope, target)
	}
	// Relative subdir resolves relative to root, scope is slash path.
	_, scope, target, err = ResolveRoot(root, "internal/x")
	if err != nil {
		t.Fatal(err)
	}
	if scope != "internal/x" || target != sub {
		t.Fatalf("scope=%q target=%q", scope, target)
	}
	// Absolute path inside root works too.
	_, scope, _, err = ResolveRoot(root, sub)
	if err != nil || scope != "internal/x" {
		t.Fatalf("abs inside: scope=%q err=%v", scope, err)
	}
	// Escapes are rejected.
	if _, _, _, err := ResolveRoot(root, ".."); !errors.Is(err, ErrOutsideRoot) {
		t.Fatalf("want ErrOutsideRoot for .., got %v", err)
	}
	if _, _, _, err := ResolveRoot(root, "../elsewhere"); !errors.Is(err, ErrOutsideRoot) {
		t.Fatalf("want ErrOutsideRoot, got %v", err)
	}
	// Missing path.
	if _, _, _, err := ResolveRoot(root, "nope"); !errors.Is(err, ErrNoPath) {
		t.Fatalf("want ErrNoPath, got %v", err)
	}
}

func TestResolveRootSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeFile(t, outside, "secret.go", "package s\nfunc Leak() {}\n")
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, _, _, err := ResolveRoot(root, "link"); !errors.Is(err, ErrOutsideRoot) {
		t.Fatalf("symlink outside root should be rejected, got %v", err)
	}
}

func TestResolveInRoot(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a/b.go", "package a\nfunc B() {}\n")
	real, rel, err := resolveInRoot(root, "a/b.go")
	if err != nil {
		t.Fatal(err)
	}
	if rel != "a/b.go" || filepath.Base(real) != "b.go" {
		t.Fatalf("real=%q rel=%q", real, rel)
	}
	if _, _, err := resolveInRoot(root, "../x"); !errors.Is(err, ErrOutsideRoot) && !errors.Is(err, ErrNoPath) {
		t.Fatalf("want escape error, got %v", err)
	}
	// Root that is a file is not a directory.
	if _, _, err := resolveInRoot(filepath.Join(root, "a/b.go"), "."); !errors.Is(err, ErrNotDir) {
		t.Fatalf("want ErrNotDir, got %v", err)
	}
}

func TestBuildRejectsNonDirAndBadTokens(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "main.go", "package main\nfunc main() {}\n")
	if _, err := Build(context.Background(), Options{Root: root, Path: filepath.Join(root, "main.go")}); !errors.Is(err, ErrNotDir) {
		t.Fatalf("file path for map: %v", err)
	}
	if _, err := Build(context.Background(), Options{Root: root, Path: root, Tokens: 100}); !errors.Is(err, ErrBadTokens) {
		t.Fatalf("tokens=100: %v", err)
	}
	if _, err := Build(context.Background(), Options{Root: root, Path: root, Tokens: 9000}); !errors.Is(err, ErrBadTokens) {
		t.Fatalf("tokens=9000: %v", err)
	}
}
