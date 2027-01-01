package repomap

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
)

func TestSensitiveNames(t *testing.T) {
	yes := []string{".env", ".env.local", "a.pem", "id_rsa", "id_rsa.pub", "server.key", "credentials", "credentials.json", "secrets.yaml", "x.secret", ".npmrc", ".netrc"}
	for _, n := range yes {
		if !isSensitiveName(n) {
			t.Errorf("%q should be sensitive", n)
		}
	}
	no := []string{"env.go", "keyboard.go", "main.go", "credentials_test.go", "README.md"}
	for _, n := range no {
		if isSensitiveName(n) {
			t.Errorf("%q should not be sensitive", n)
		}
	}
}

func TestGitignoreSubset(t *testing.T) {
	cases := []struct {
		rule, rel string
		isDir     bool
		want      bool
	}{
		{"*.gen.go", "a.gen.go", false, true},
		{"*.gen.go", "deep/b.gen.go", false, true},
		{"/top.go", "top.go", false, true},
		{"/top.go", "sub/top.go", false, false},
		{"build/", "build", true, true},
		{"build/", "build", false, false},
		{"docs/generated", "docs/generated", true, true},
		{"docs/generated", "other/docs/generated", true, false},
		{"**/fixtures", "a/b/fixtures", true, true},
		{"**/fixtures", "fixtures", true, true},
		{"foo?bar.go", "fooXbar.go", false, true},
		{"foo?bar.go", "foo/bar.go", false, false},
		{"!keep.go", "keep.go", false, false},
		{"# comment", "# comment", false, false},
	}
	for _, c := range cases {
		rule, ok := compileGitignoreLine(c.rule)
		if !ok {
			if c.want {
				t.Errorf("rule %q did not compile", c.rule)
			}
			continue
		}
		m := &gitignoreMatcher{rules: []gitignoreRule{rule}}
		if got := m.match(c.rel, c.isDir); got != c.want {
			t.Errorf("rule %q on %q (dir=%v) = %v, want %v", c.rule, c.rel, c.isDir, got, c.want)
		}
	}
}

func TestCollectFilesIgnores(t *testing.T) {
	isolateCache(t, true)
	root := t.TempDir()
	writeFile(t, root, "main.go", "package main\nfunc main() {}\n")
	writeFile(t, root, "node_modules/pkg/index.js", "export function x() {}\n")
	writeFile(t, root, "vendor/lib.go", "package lib\nfunc V() {}\n")
	writeFile(t, root, ".git/config.go", "package x\n")
	writeFile(t, root, "bin/tool.go", "package bin\nfunc Tool() {}\n") // bin is NOT ignored
	writeFile(t, root, ".env", "SECRET=1\n")
	writeFile(t, root, "sub/.env.local", "SECRET=1\n")
	writeFile(t, root, "app.min.js", "function m(){}")
	writeFile(t, root, "gen.gen.go", "package g\n")
	writeFile(t, root, "gen.go", "package g\nfunc G() {}\n")
	writeFile(t, root, "README.md", "# doc\n")
	writeFile(t, root, "script.py", "def run():\n    pass\n")
	writeFile(t, root, "lib.rs", "fn rust_fn() {}\n")
	writeFile(t, root, ".gitignore", "*.gen.go\n!gen.go\n")
	if err := os.Symlink(filepath.Join(root, "main.go"), filepath.Join(root, "link.go")); err != nil {
		t.Logf("symlink skipped: %v", err)
	}

	res, err := collectFiles(root, root)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range res.sources {
		got = append(got, s.rel)
	}
	sort.Strings(got)
	want := []string{"bin/tool.go", "gen.go", "main.go", "script.py"}
	if len(got) != len(want) {
		t.Fatalf("sources=%v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sources=%v, want %v", got, want)
		}
	}
	if len(res.others) != 1 || res.others[0] != "lib.rs" {
		t.Fatalf("others=%v, want [lib.rs]", res.others)
	}
}

func TestCollectFilesSensitiveNeverInSources(t *testing.T) {
	isolateCache(t, true)
	root := t.TempDir()
	writeFile(t, root, ".env.py", "SECRET=1\n")
	writeFile(t, root, "id_rsa.go", "package x\n")
	res, err := collectFiles(root, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.sources) != 0 {
		t.Fatalf("sensitive files entered sources: %+v", res.sources)
	}
}
