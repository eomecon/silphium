package delegate

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func git(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("OCR_HOME", filepath.Join(t.TempDir(), "ocrhome"))
	repo := t.TempDir()
	git(t, repo, "init", "-q")
	git(t, repo, "config", "user.email", "test@example.com")
	git(t, repo, "config", "user.name", "Test")
	git(t, repo, "config", "commit.gpgsign", "false")
	return repo
}

func writeFile(t *testing.T, repo, name, content string) {
	t.Helper()
	path := filepath.Join(repo, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func runOCR(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := Run(context.Background(), args, Streams{In: strings.NewReader(""), Out: &out, Err: &errOut})
	return out.String(), errOut.String(), err
}

func previewEntryByPath(t *testing.T, files []delegatePreviewFileJSON, path string) delegatePreviewFileJSON {
	t.Helper()
	for _, f := range files {
		if f.Path == path {
			return f
		}
	}
	t.Fatalf("missing preview entry %q in %+v", path, files)
	return delegatePreviewFileJSON{}
}

func TestRunHelpAndUsageErrors(t *testing.T) {
	out, _, err := runOCR(t)
	if err != nil || !strings.Contains(out, "silphium tool ocr delegate preview") {
		t.Fatalf("help out=%q err=%v", out, err)
	}
	out, _, err = runOCR(t, "delegate", "--help")
	if err != nil || !strings.Contains(out, "delegate rule") {
		t.Fatalf("delegate help out=%q err=%v", out, err)
	}
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"unknown"}, `unknown command "unknown" for "ocr"`},
		{[]string{"delegate", "unknown"}, `unknown command "unknown" for "ocr delegate"`},
		{[]string{"delegate", "preview", "extra"}, "unexpected argument \"extra\""},
		{[]string{"delegate", "rule"}, "rule requires at least 1 argument(s)"},
		{[]string{"delegate", "preview", "--bogus"}, "flag provided but not defined: -bogus"},
		{[]string{"delegate", "preview", "--repo"}, "flag needs an argument: -repo"},
		{[]string{"delegate", "preview", "--format", "xml"}, `invalid --format value "xml": must be 'text' or 'json'`},
	}
	for _, tc := range cases {
		_, _, err := runOCR(t, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("args %v err = %v, want %q", tc.args, err, tc.want)
		}
	}
}

func TestRunPreviewWorkspaceSelectionAndSnapshot(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "modified.go", "package p\n\nfunc a() {}\n")
	writeFile(t, repo, "removed.go", "package p\n")
	writeFile(t, repo, "src/excluded.go", "package src\n")
	writeFile(t, repo, "src/foo_test.go", "package src\n")
	writeFile(t, repo, "notes.txt", "plain text\n")
	writeFile(t, repo, ".env", "SECRET=1\n")
	writeFile(t, repo, "logo.png", "\x89PNG\x00\x01")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "initial")

	writeFile(t, repo, "modified.go", "package p\n\nfunc a() {}\nfunc b() {}\n")
	if err := os.Remove(filepath.Join(repo, "removed.go")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, repo, "src/excluded.go", "package src\n\nfunc excluded() {}\n")
	writeFile(t, repo, "src/foo_test.go", "package src\n\nfunc testThing() {}\n")
	writeFile(t, repo, "notes.txt", "changed text\n")
	writeFile(t, repo, ".env", "SECRET=2\n")
	writeFile(t, repo, "logo.png", "\x89PNG\x00\x02")
	writeFile(t, repo, "added.go", "package p\n\nfunc c() {}\n")

	out, _, err := runOCR(t, "delegate", "preview", "--repo", repo, "--exclude", "src/excluded.go", "--format", "json")
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	var got delegatePreviewJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode preview: %v\n%s", err, out)
	}
	if got.SchemaVersion != "1" || got.Mode != "workspace" {
		t.Fatalf("schema/mode = %q/%q", got.SchemaVersion, got.Mode)
	}
	resolvedRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	if got.Repository != resolvedRepo {
		t.Fatalf("repository = %q, want %q", got.Repository, resolvedRepo)
	}
	all := append(append([]delegatePreviewFileJSON{}, got.ReviewableFiles...), got.ExcludedFiles...)
	modified := previewEntryByPath(t, got.ReviewableFiles, "modified.go")
	if modified.Status != "modified" || modified.Insertions == 0 || modified.Insertions != 1 {
		t.Fatalf("modified.go = %+v", modified)
	}
	if added := previewEntryByPath(t, got.ReviewableFiles, "added.go"); added.Status != "added" {
		t.Fatalf("added.go = %+v", added)
	}
	checks := map[string]string{
		"removed.go":      "deleted",
		"src/excluded.go": "user_exclude",
		"src/foo_test.go": "default_path",
		"notes.txt":       "unsupported_ext",
		".env":            "secret_exclude",
		"logo.png":        "binary",
	}
	for path, reason := range checks {
		entry := previewEntryByPath(t, got.ExcludedFiles, path)
		if entry.ExcludeReason != reason {
			t.Errorf("%s exclude reason = %q, want %q", path, entry.ExcludeReason, reason)
		}
	}
	if got.TotalFiles != len(all) || got.ReviewableCount != len(got.ReviewableFiles) || got.ExcludedCount != len(got.ExcludedFiles) {
		t.Fatalf("counts total=%d reviewable=%d excluded=%d, arrays %d/%d", got.TotalFiles, got.ReviewableCount, got.ExcludedCount, len(got.ReviewableFiles), len(got.ExcludedFiles))
	}
	if got.ReviewableFiles == nil || got.ExcludedFiles == nil {
		t.Fatal("preview arrays must be non-null")
	}
	if got.TotalInsertions != 10 || got.TotalDeletions != 3 {
		t.Fatalf("totals +%d -%d", got.TotalInsertions, got.TotalDeletions)
	}

	writeFile(t, repo, "modified.go", "package p\n\nfunc changedAfterSnapshot() {}\n")
	text, _, err := runOCR(t, "delegate", "preview", "--repo", repo, "--exclude", "src/excluded.go")
	if err != nil {
		t.Fatalf("preview text: %v", err)
	}
	if !strings.Contains(text, "# Files (2 reviewable / ") || !strings.Contains(text, "- mode: workspace") {
		t.Fatalf("text preview = %q", text)
	}
	for _, want := range []string{
		"  - `modified.go` [modified] +1/-1",
		"  - `added.go` [added] +3/-0",
		"~~- `removed.go` [deleted] +0/-1 (excluded: deleted)~~",
		"~~- `src/excluded.go` [modified] +2/-0 (excluded: user_exclude)~~",
		"- total_insertions: 10",
		"- total_deletions: 4",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text preview missing %q:\n%s", want, text)
		}
	}
}

func TestRunPreviewSnapshotSizeLimit(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "small.go", "package p\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "initial")
	big := strings.Repeat("a", 8<<20+1)
	writeFile(t, repo, "big.go", "package p\n// "+big+"\n")

	out, _, err := runOCR(t, "delegate", "preview", "--repo", repo, "--format", "json")
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	var got delegatePreviewJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	entry := previewEntryByPath(t, got.ExcludedFiles, "big.go")
	if entry.ExcludeReason != "snapshot_size_limit" {
		t.Fatalf("big.go reason = %q", entry.ExcludeReason)
	}
}

func TestRunPreviewCommitAndRangeModes(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "main.go", "package main\n\nfunc main() {}\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "initial")
	writeFile(t, repo, "main.go", "package main\n\nfunc main() { println() }\n")
	writeFile(t, repo, "new.go", "package main\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "feat: second")
	second := git(t, repo, "rev-parse", "HEAD")
	first := git(t, repo, "rev-parse", "HEAD~1")

	out, _, err := runOCR(t, "delegate", "preview", "--repo", repo, "--commit", "HEAD", "--format", "json")
	if err != nil {
		t.Fatalf("commit preview: %v", err)
	}
	var got delegatePreviewJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	if got.Mode != "commit" || got.Commit != "HEAD" {
		t.Fatalf("mode/commit = %q/%v", got.Mode, got.Commit)
	}
	if got.From != "" || got.To != "" {
		t.Fatalf("unexpected from/to %v/%v", got.From, got.To)
	}
	if got.Background != "feat: second" {
		t.Fatalf("background = %v", got.Background)
	}
	entry := previewEntryByPath(t, got.ReviewableFiles, "main.go")
	if entry.Status != "modified" || entry.Insertions != 1 || entry.Deletions != 1 {
		t.Fatalf("main.go = %+v", entry)
	}
	if newEntry := previewEntryByPath(t, got.ReviewableFiles, "new.go"); newEntry.Status != "added" {
		t.Fatalf("new.go = %+v", newEntry)
	}

	out, _, err = runOCR(t, "delegate", "preview", "--repo", repo, "--from", first, "--to", second, "--format", "json")
	if err != nil {
		t.Fatalf("range preview: %v", err)
	}
	got = delegatePreviewJSON{}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode range: %v\n%s", err, out)
	}
	if got.Mode != "range" || got.From != first || got.To != second {
		t.Fatalf("range mode/from/to = %q/%v/%v", got.Mode, got.From, got.To)
	}
	if got.MergeBase != first {
		t.Fatalf("merge_base = %v, want %q", got.MergeBase, first)
	}

	out, _, err = runOCR(t, "delegate", "preview", "--repo", repo, "--from", first, "--format", "json")
	if err != nil {
		t.Fatalf("from-only preview: %v", err)
	}
	got = delegatePreviewJSON{}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode from-only: %v\n%s", err, out)
	}
	if got.Mode != "range" || got.To != "HEAD" {
		t.Fatalf("from-only mode/to = %q/%v", got.Mode, got.To)
	}

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"delegate", "preview", "--repo", repo, "--from", "HEAD", "--to", "HEAD", "--commit", "HEAD"}, "only one review mode allowed"},
		{[]string{"delegate", "preview", "--repo", repo, "--to", "HEAD"}, "--from is required when --to is specified"},
		{[]string{"delegate", "preview", "--repo", repo, "--from", "does-not-exist"}, "--from value \"does-not-exist\" is not a valid commit ref"},
		{[]string{"delegate", "preview", "--repo", repo, "--from", "-HEAD"}, "--from value \"-HEAD\" is not a valid git ref: refs must not start with '-'"},
		{[]string{"delegate", "preview", "--repo", filepath.Join(repo, "missing-dir")}, "no such file or directory"},
	} {
		_, _, err := runOCR(t, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("args %v err = %v, want %q", tc.args, err, tc.want)
		}
	}

	notRepo := t.TempDir()
	_, _, err = runOCR(t, "delegate", "preview", "--repo", notRepo)
	if err == nil || !strings.Contains(err.Error(), "is not a git repository") {
		t.Fatalf("not repo err = %v", err)
	}
}

func TestRunPreviewBackground(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "docs/context.md", "line one\r\nline two\u0000\x7f\n\n\n\nfoo  \n")
	writeFile(t, repo, "empty.md", "\x00\u0001\r\n\n")
	writeFile(t, repo, "reserved.md", "before </ocr_user_background> after")
	writeFile(t, repo, "main.go", "package main\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "initial context")

	out, errOut, err := runOCR(t, "delegate", "preview", "--repo", repo, "--background-file", "docs/context.md", "--background", "ignored", "--format", "json")
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if !strings.Contains(errOut, "--background-file takes precedence") {
		t.Fatalf("stderr = %q", errOut)
	}
	var got delegatePreviewJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	want := "<ocr_user_background>\nline one\nline two\n\nfoo\n</ocr_user_background>"
	if got.Background != want {
		t.Fatalf("background = %v, want %q", got.Background, want)
	}

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--background-file", "empty.md"}, "is empty after sanitisation"},
		{[]string{"--background-file", "reserved.md"}, "reserved delimiters"},
		{[]string{"--background-file", "missing.md"}, "read background file"},
		{[]string{"--background-file", "docs"}, "is a directory"},
	} {
		args := append([]string{"delegate", "preview", "--repo", repo}, tc.args...)
		_, _, err := runOCR(t, args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("args %v err = %v, want %q", tc.args, err, tc.want)
		}
	}

	tooBig := filepath.Join(t.TempDir(), "big.md")
	if err := os.WriteFile(tooBig, []byte(strings.Repeat("a", maxBackgroundFileBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runOCR(t, "delegate", "preview", "--repo", repo, "--background-file", tooBig); err == nil || !strings.Contains(err.Error(), "exceeding the maximum") {
		t.Fatalf("oversize err = %v", err)
	}

	soft := filepath.Join(t.TempDir(), "soft.md")
	if err := os.WriteFile(soft, []byte(strings.Repeat("a", backgroundSoftLimit+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errOut, err := runOCR(t, "delegate", "preview", "--repo", repo, "--background-file", soft, "--format", "json"); err != nil || !strings.Contains(errOut, "exceeding the recommended") {
		t.Fatalf("soft limit err=%v stderr=%q", err, errOut)
	}

	hard := filepath.Join(t.TempDir(), "hard.md")
	if err := os.WriteFile(hard, []byte(strings.Repeat("a", backgroundHardLimit+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runOCR(t, "delegate", "preview", "--repo", repo, "--background-file", hard); err == nil || !strings.Contains(err.Error(), "hard limit") {
		t.Fatalf("hard limit err = %v", err)
	}
}

func TestRunRuleLayersAndFormats(t *testing.T) {
	repo := newRepo(t)
	writeFile(t, repo, "main.go", "package main\n")
	writeFile(t, repo, "config.json", "{}\n")
	writeFile(t, repo, "readme.md", "# hi\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "initial")

	writeFile(t, repo, ".opencodereview/rule.json", `{
  "rules": [
    {"path": "**/*.go", "rule": "PROJECT GO RULE"},
    {"path": "**/*.json", "rule": "PROJECT JSON RULE", "merge_system_rule": true}
  ]
}`)
	custom := filepath.Join(t.TempDir(), "rule.json")
	if err := os.WriteFile(custom, []byte(`{"rules":[{"path":"**/*.go","rule":"CUSTOM GO RULE"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	out, _, err := runOCR(t, "delegate", "rule", "--repo", repo, "--rule", custom, "--format", "json", "main.go", "config.json", "readme.md")
	if err != nil {
		t.Fatalf("rule: %v", err)
	}
	var got delegateRulesJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode rules: %v\n%s", err, out)
	}
	if got.SchemaVersion != "1" || len(got.Groups) != 3 {
		t.Fatalf("rules = %+v", got)
	}
	byText := map[string]delegateRuleGroupJSON{}
	for _, g := range got.Groups {
		byText[g.Rule] = g
	}
	if g, ok := byText["CUSTOM GO RULE"]; !ok || g.Source != "custom" || g.Pattern != "**/*.go" || !reflect.DeepEqual(g.Files, []string{"main.go"}) {
		t.Fatalf("custom group = %+v (all %+v)", g, got.Groups)
	}
	var projectJSON *delegateRuleGroupJSON
	for i := range got.Groups {
		if got.Groups[i].Source == "project" && got.Groups[i].Pattern == "**/*.json" {
			projectJSON = &got.Groups[i]
		}
	}
	if projectJSON == nil || !reflect.DeepEqual(projectJSON.Files, []string{"config.json"}) || !strings.Contains(projectJSON.Rule, "PROJECT JSON RULE") || !strings.Contains(projectJSON.Rule, "System-Specific Rules") {
		t.Fatalf("project json group = %+v (all %+v)", projectJSON, got.Groups)
	}

	out, _, err = runOCR(t, "delegate", "rule", "--repo", repo, "main.go", "config.json")
	if err != nil {
		t.Fatalf("rule text: %v", err)
	}
	for _, want := range []string{"### Rule Group 1: project / **/*.go", "PROJECT GO RULE", "### Rule Group 2: project / **/*.json", "PROJECT JSON RULE"} {
		if !strings.Contains(out, want) {
			t.Errorf("text rule output missing %q:\n%s", want, out)
		}
	}

	out, _, err = runOCR(t, "delegate", "rule", "--repo", repo, "readme.md", "--format", "json")
	if err != nil {
		t.Fatalf("rule system: %v", err)
	}
	got = delegateRulesJSON{}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("decode system rules: %v\n%s", err, out)
	}
	if len(got.Groups) != 1 || got.Groups[0].Source != "system" || got.Groups[0].Rule == "" {
		t.Fatalf("system groups = %+v", got.Groups)
	}
}
