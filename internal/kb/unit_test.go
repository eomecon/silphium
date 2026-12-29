package kb

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/store"
)

// These tests cover the validation and pure-logic layer of the KB service.
// They construct a Service without a store or memory handle: every input below
// is rejected before the code would touch either dependency, so a nil pointer
// here also proves the guard runs before any database call.

func newBareService() *Service { return &Service{} }

var testCtx = context.Background()

func requireErrContains(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("err = nil, want error containing %q", want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %q, want substring %q", err.Error(), want)
	}
}

func TestCallDispatchAndUnknownTool(t *testing.T) {
	svc := newBareService()
	if _, err := svc.Call(testCtx, "nope", driver.Actor{}, nil); err == nil || !strings.Contains(err.Error(), "未知知识库工具") {
		t.Fatalf("unknown tool err = %v", err)
	}
	// Tool names accept the kb_ prefix, mixed case, surrounding spaces, and nil args.
	if _, err := svc.Call(testCtx, "  KB_Propose ", driver.Actor{}, nil); err == nil || !strings.Contains(err.Error(), "缺少 content") {
		t.Fatalf("prefixed propose err = %v", err)
	}
	if _, err := svc.Call(testCtx, "kb_search", driver.Actor{}, nil); err == nil || !strings.Contains(err.Error(), "缺少 query") {
		t.Fatalf("search nil args err = %v", err)
	}
}

func TestSearchValidation(t *testing.T) {
	svc := newBareService()
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"missing query", map[string]any{}, "缺少 query"},
		{"bad scope", map[string]any{"query": "x", "scope": "team"}, "未知 scope"},
		{"bad scopes entry", map[string]any{"query": "x", "scopes": []any{"person", "team"}}, "未知 scope"},
		{"bad scopes string", map[string]any{"query": "x", "scopes": "person,team"}, "未知 scope"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Call(testCtx, "search", driver.Actor{}, tc.args)
			requireErrContains(t, err, tc.want)
		})
	}
}

func TestGetAndListValidation(t *testing.T) {
	svc := newBareService()
	if _, err := svc.Call(testCtx, "get", driver.Actor{}, map[string]any{"id": "  "}); err == nil || !strings.Contains(err.Error(), "缺少 id") {
		t.Fatalf("get missing id err = %v", err)
	}
	if _, err := svc.Call(testCtx, "list", driver.Actor{}, map[string]any{"status": "bogus"}); err == nil || !strings.Contains(err.Error(), "未知 status") {
		t.Fatalf("list bad status err = %v", err)
	}
	if _, err := svc.Call(testCtx, "list", driver.Actor{}, map[string]any{"scope": "team"}); err == nil || !strings.Contains(err.Error(), "未知 scope") {
		t.Fatalf("list bad scope err = %v", err)
	}
}

func TestProposeValidation(t *testing.T) {
	svc := newBareService()
	long := strings.Repeat("长", maxContentRunes+1)
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"missing content", map[string]any{"reason": "r"}, "缺少 content"},
		{"content too long", map[string]any{"content": long, "reason": "r"}, "超过"},
		{"bad scope", map[string]any{"content": "ok", "scope": "team", "reason": "r"}, "未知 scope"},
		{"type too long", map[string]any{"content": "ok", "type": strings.Repeat("t", 33), "reason": "r"}, "type 过长"},
		{"missing reason", map[string]any{"content": "ok"}, "缺少 reason"},
		{"secret content", map[string]any{"content": "AKIAIOSFODNN7EXAMPLE", "reason": "r"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Call(testCtx, "propose", driver.Actor{}, tc.args)
			if tc.want == "" {
				if err == nil {
					t.Fatal("expected secret rejection, got nil error")
				}
				return
			}
			requireErrContains(t, err, tc.want)
		})
	}
	// Boundary: exactly maxContentRunes is accepted by the length check and
	// fails later at the missing reason, not at the length check.
	_, err := svc.Call(testCtx, "propose", driver.Actor{}, map[string]any{
		"content": strings.Repeat("a", maxContentRunes),
	})
	requireErrContains(t, err, "缺少 reason")
}

func TestSingleRowMutationValidation(t *testing.T) {
	svc := newBareService()
	for _, tool := range []string{"adopt", "drop", "pin", "unpin", "forget", "restore"} {
		t.Run(tool+"/missing id", func(t *testing.T) {
			_, err := svc.Call(testCtx, tool, driver.Actor{}, map[string]any{"reason": "r"})
			requireErrContains(t, err, "缺少 id")
		})
		t.Run(tool+"/missing reason", func(t *testing.T) {
			_, err := svc.Call(testCtx, tool, driver.Actor{}, map[string]any{"id": "memory:x"})
			requireErrContains(t, err, "缺少 reason")
		})
	}
}

func TestEditValidation(t *testing.T) {
	svc := newBareService()
	long := strings.Repeat("字", maxContentRunes+1)
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"missing id", map[string]any{"content": "x", "reason": "r"}, "缺少 id"},
		{"missing content", map[string]any{"id": "memory:x", "reason": "r"}, "缺少 content"},
		{"content too long", map[string]any{"id": "memory:x", "content": long, "reason": "r"}, "超过"},
		{"missing reason", map[string]any{"id": "memory:x", "content": "x"}, "缺少 reason"},
		{"secret content", map[string]any{"id": "memory:x", "content": "ghp_abcdefghijklmnopqrstuvwxyz123456", "reason": "r"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Call(testCtx, "edit", driver.Actor{}, tc.args)
			if tc.want == "" {
				if err == nil {
					t.Fatal("expected secret rejection")
				}
				return
			}
			requireErrContains(t, err, tc.want)
		})
	}
}

func TestMergeValidation(t *testing.T) {
	svc := newBareService()
	long := strings.Repeat("字", maxContentRunes+1)
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"fewer than two ids", map[string]any{"ids": []any{"memory:a"}, "content": "x", "reason": "r"}, "至少需要两条"},
		{"no ids", map[string]any{"content": "x", "reason": "r"}, "至少需要两条"},
		{"missing content", map[string]any{"ids": []any{"memory:a", "memory:b"}, "reason": "r"}, "缺少 content"},
		{"content too long", map[string]any{"ids": []any{"memory:a", "memory:b"}, "content": long, "reason": "r"}, "超过"},
		{"missing reason", map[string]any{"ids": []any{"memory:a", "memory:b"}, "content": "x"}, "缺少 reason"},
		{"secret content", map[string]any{"ids": []any{"memory:a", "memory:b"}, "content": "password: hunter2", "reason": "r"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Call(testCtx, "merge", driver.Actor{}, tc.args)
			if tc.want == "" {
				if err == nil {
					t.Fatal("expected secret rejection")
				}
				return
			}
			requireErrContains(t, err, tc.want)
		})
	}
}

func TestRecordValidation(t *testing.T) {
	svc := newBareService()
	_, err := svc.Call(testCtx, "record", driver.Actor{}, map[string]any{"outcome": "ok"})
	requireErrContains(t, err, "缺少 id")
	_, err = svc.Call(testCtx, "record", driver.Actor{}, map[string]any{"id": "memory:x", "outcome": "maybe"})
	requireErrContains(t, err, "outcome 只支持 ok 或 fail")
}

func TestDocSaveCreateValidation(t *testing.T) {
	svc := newBareService()
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"missing title", map[string]any{"body": "x", "reason": "r"}, "缺少 title"},
		{"blank title", map[string]any{"title": "   ", "reason": "r"}, "缺少 title"},
		{"bad scope", map[string]any{"title": "t", "scope": "team", "reason": "r"}, "未知 scope"},
		{"source too long", map[string]any{"title": "t", "source": strings.Repeat("s", maxDocSourceRunes+1), "reason": "r"}, "source 超过"},
		{"missing reason", map[string]any{"title": "t"}, "缺少 reason"},
		{"title too long", map[string]any{"title": strings.Repeat("标", maxDocTitleRunes+1), "reason": "r"}, "标题超过"},
		{"body too long", map[string]any{"title": "t", "body": strings.Repeat("b", maxDocRunes+1), "reason": "r"}, "正文超过"},
		{"secret title", map[string]any{"title": "password: hunter2", "reason": "r"}, ""},
		{"secret body", map[string]any{"title": "t", "body": "xoxb-1234567890-abcdef", "reason": "r"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Call(testCtx, "doc_save", driver.Actor{}, tc.args)
			if tc.want == "" {
				if err == nil {
					t.Fatal("expected secret rejection")
				}
				return
			}
			requireErrContains(t, err, tc.want)
		})
	}
	// An update with an existing-looking id checks the reason before the store.
	_, err := svc.Call(testCtx, "doc_save", driver.Actor{}, map[string]any{"id": "doc:x", "title": "t"})
	requireErrContains(t, err, "缺少 reason")
}

func TestDocReadAndStatusValidation(t *testing.T) {
	svc := newBareService()
	_, err := svc.Call(testCtx, "doc_get", driver.Actor{}, map[string]any{})
	requireErrContains(t, err, "缺少 id")
	_, err = svc.Call(testCtx, "doc_search", driver.Actor{}, map[string]any{})
	requireErrContains(t, err, "缺少 query")
	_, err = svc.Call(testCtx, "doc_search", driver.Actor{}, map[string]any{"query": "x", "status": "weird"})
	requireErrContains(t, err, "未知 status")
	_, err = svc.Call(testCtx, "doc_search", driver.Actor{}, map[string]any{"query": "x", "scope": "team"})
	requireErrContains(t, err, "未知 scope")
	_, err = svc.Call(testCtx, "doc_list", driver.Actor{}, map[string]any{"status": "weird"})
	requireErrContains(t, err, "未知 status")
	for _, tool := range []string{"doc_forget", "doc_restore"} {
		_, err = svc.Call(testCtx, tool, driver.Actor{}, map[string]any{"reason": "r"})
		requireErrContains(t, err, "缺少 id")
		_, err = svc.Call(testCtx, tool, driver.Actor{}, map[string]any{"id": "doc:x"})
		requireErrContains(t, err, "缺少 reason")
	}
	_, err = svc.Call(testCtx, "attach_get", driver.Actor{}, map[string]any{})
	requireErrContains(t, err, "缺少 id")
	_, err = svc.Call(testCtx, "project_save", driver.Actor{}, map[string]any{"reason": "r"})
	requireErrContains(t, err, "缺少 key")
}

func TestDocFilterFromArgs(t *testing.T) {
	svc := newBareService()
	f, err := docFilterFromArgs(testCtx, svc, map[string]any{}, docListDefaultLimit, docListMaxLimit)
	if err != nil {
		t.Fatalf("default filter: %v", err)
	}
	if f.Limit != docListDefaultLimit || f.Offset != 0 || f.Status != "" || f.Scope != "" || f.ProjectID != "" {
		t.Fatalf("default filter = %+v", f)
	}
	f, err = docFilterFromArgs(testCtx, svc, map[string]any{
		"status": "all", "scope": "person", "limit": 9999, "offset": -5,
	}, docSearchDefaultLimit, docSearchMaxLimit)
	if err != nil {
		t.Fatalf("clamped filter: %v", err)
	}
	if f.Status != "all" || f.Scope != "person" || f.Limit != docSearchMaxLimit || f.Offset != 0 {
		t.Fatalf("clamped filter = %+v", f)
	}
	if _, err := docFilterFromArgs(testCtx, svc, map[string]any{"status": "bogus"}, 5, 10); err == nil {
		t.Fatal("expected bad status error")
	}
	if _, err := docFilterFromArgs(testCtx, svc, map[string]any{"scope": "team"}, 5, 10); err == nil {
		t.Fatal("expected bad scope error")
	}
}

func TestAttachImportValidation(t *testing.T) {
	svc := newBareService()
	// A file over the 2 MiB cap, a directory, and a regular text file.
	dir := t.TempDir()
	big := filepath.Join(dir, "big.txt")
	if err := os.WriteFile(big, make([]byte, maxAttachmentBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("token ghp_abcdefghijklmnopqrstuvwxyz123456"), 0o644); err != nil {
		t.Fatal(err)
	}
	okFile := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(okFile, []byte("hello attachment"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"missing path", map[string]any{"reason": "r"}, "缺少 path"},
		{"nonexistent", map[string]any{"path": filepath.Join(dir, "nope.txt"), "reason": "r"}, "读取附件失败"},
		{"directory", map[string]any{"path": dir, "reason": "r"}, "普通文件"},
		{"oversize", map[string]any{"path": big, "reason": "r"}, "字节上限"},
		{"bad scope", map[string]any{"path": okFile, "scope": "team", "reason": "r"}, "未知 scope"},
		{"missing reason", map[string]any{"path": okFile}, "缺少 reason"},
		{"secret content", map[string]any{"path": secretFile, "reason": "r"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Call(testCtx, "attach_import", driver.Actor{}, tc.args)
			if tc.want == "" {
				if err == nil {
					t.Fatal("expected secret rejection")
				}
				return
			}
			requireErrContains(t, err, tc.want)
		})
	}
	// A binary attachment is summarised instead of imported as text. An
	// over-long title then fails validation before anything touches the store.
	binFile := filepath.Join(dir, "blob.bin")
	if err := os.WriteFile(binFile, []byte{0x00, 0x01, 0x02, 0xff}, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := svc.Call(testCtx, "attach_import", driver.Actor{}, map[string]any{
		"path": binFile, "title": strings.Repeat("标", maxDocTitleRunes+1), "reason": "r",
	})
	requireErrContains(t, err, "标题超过")
}

func TestValidateDocText(t *testing.T) {
	if err := validateDocText("标题", "正文"); err != nil {
		t.Fatalf("valid doc rejected: %v", err)
	}
	requireErrContains(t, validateDocText("", "正文"), "缺少 title")
	requireErrContains(t, validateDocText("  ", "正文"), "缺少 title")
	requireErrContains(t, validateDocText(strings.Repeat("标", maxDocTitleRunes+1), "正文"), "标题超过")
	requireErrContains(t, validateDocText("标题", strings.Repeat("文", maxDocRunes+1)), "正文超过")
	if err := validateDocText("标题", "AKIAIOSFODNN7EXAMPLE"); err == nil {
		t.Fatal("secret in body not rejected")
	}
	if err := validateDocText("ghp_abcdefghijklmnopqrstuvwxyz123456", "正文"); err == nil {
		t.Fatal("secret in title not rejected")
	}
	if err := validateDocText(strings.Repeat("标", maxDocTitleRunes), strings.Repeat("文", maxDocRunes)); err != nil {
		t.Fatalf("exact boundary rejected: %v", err)
	}
}

func TestValidateProjectFields(t *testing.T) {
	if err := validateProjectFields("k", "n", "d", "/p"); err != nil {
		t.Fatalf("valid project rejected: %v", err)
	}
	requireErrContains(t, validateProjectFields(strings.Repeat("k", maxProjectKeyRunes+1), "n", "d", "p"), "key 超过")
	requireErrContains(t, validateProjectFields("k", strings.Repeat("n", maxProjectNameRunes+1), "d", "p"), "名称超过")
	requireErrContains(t, validateProjectFields("k", "n", strings.Repeat("d", maxProjectDescRunes+1), "p"), "描述超过")
	requireErrContains(t, validateProjectFields("k", "n", "d", strings.Repeat("p", maxProjectPathRunes+1)), "路径超过")
	if err := validateProjectFields("k", "n", "password: hunter2", "p"); err == nil {
		t.Fatal("secret in description not rejected")
	}
	if err := validateProjectFields(strings.Repeat("k", maxProjectKeyRunes), strings.Repeat("n", maxProjectNameRunes), strings.Repeat("d", maxProjectDescRunes), strings.Repeat("p", maxProjectPathRunes)); err != nil {
		t.Fatalf("exact boundary rejected: %v", err)
	}
}

func TestDocRevConflictMessage(t *testing.T) {
	err := docRevConflict("doc:1", 3, 2)
	if err == nil || !strings.Contains(err.Error(), "doc:1") || !strings.Contains(err.Error(), "rev=3") || !strings.Contains(err.Error(), "rev=2") {
		t.Fatalf("docRevConflict = %v", err)
	}
}

func TestNormalizeDocTags(t *testing.T) {
	got := normalizeDocTags([]string{" Go ", "go", "", "  ", "KB", "kb", "中文"})
	want := []string{"go", "kb", "中文"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalizeDocTags = %v, want %v", got, want)
	}
	long := strings.Repeat("x", maxDocTagRunes+10)
	got = normalizeDocTags([]string{long})
	if len(got) != 1 || len([]rune(got[0])) != maxDocTagRunes {
		t.Fatalf("long tag not truncated: %v", got)
	}
	many := make([]string, 0, maxDocTags+10)
	for i := 0; i < maxDocTags+10; i++ {
		many = append(many, strings.Repeat("a", 1)+string(rune('A'+i%26))+time.Now().Format("150405.000000000")+strings.Repeat("z", i%5))
	}
	got = normalizeDocTags(many)
	if len(got) != maxDocTags {
		t.Fatalf("tag count = %d, want %d", len(got), maxDocTags)
	}
	if len(normalizeDocTags(nil)) != 0 {
		t.Fatal("nil tags should normalize to empty")
	}
}

func TestDetectAttachmentMime(t *testing.T) {
	if got := detectAttachmentMime("/tmp/a.json", []byte("{}")); got != "application/json" {
		t.Fatalf("json mime = %q", got)
	}
	if got := detectAttachmentMime("/tmp/a.txt", []byte("hello")); got != "text/plain" && got != "text/plain; charset=utf-8" {
		t.Fatalf("txt mime = %q", got)
	}
	png := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0}
	if got := detectAttachmentMime("/tmp/a.unknownext", png); got != "image/png" {
		t.Fatalf("sniffed mime = %q", got)
	}
}

func TestExpandHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	if got := expandHome("~"); got != home {
		t.Fatalf("expandHome(~) = %q", got)
	}
	if got := expandHome("~/sub/file"); got != filepath.Join(home, "sub/file") {
		t.Fatalf("expandHome(~/sub/file) = %q", got)
	}
	if got := expandHome("/abs/path"); got != "/abs/path" {
		t.Fatalf("expandHome(/abs/path) = %q", got)
	}
	if got := expandHome("rel/path"); got != "rel/path" {
		t.Fatalf("expandHome(rel/path) = %q", got)
	}
}

func TestNewKBRecordID(t *testing.T) {
	a, err := newKBRecordID("doc")
	if err != nil {
		t.Fatal(err)
	}
	b, err := newKBRecordID("doc")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(a, "doc:") || len(a) != len("doc:")+24 {
		t.Fatalf("id shape = %q", a)
	}
	if a == b {
		t.Fatalf("ids collided: %q", a)
	}
}

func TestArgHelpersExtended(t *testing.T) {
	args := map[string]any{
		"str":   "  hi  ",
		"num":   42,
		"i64":   int64(7),
		"f64":   float64(3.9),
		"bool":  true,
		"bstr1": "true",
		"bstr0": "1",
		"bno":   "no",
		"bint":  1,
		"nil":   nil,
		"ss":    []string{" a ", "", "b"},
		"any":   []any{"x", 2, " y "},
		"csv":   "p, q ,",
		"bad":   struct{}{},
		"revs":  map[string]any{"a": float64(2), "b": 3, "c": "x"},
	}
	if got := strArg(args, "str"); got != "hi" {
		t.Fatalf("strArg trim = %q", got)
	}
	if got := strArg(args, "num"); got != "42" {
		t.Fatalf("strArg int = %q", got)
	}
	if strArg(args, "nil") != "" || strArg(args, "missing") != "" {
		t.Fatal("nil/missing strArg should be empty")
	}
	if rawStrArg(args, "str") != "  hi  " {
		t.Fatalf("rawStrArg should not trim: %q", rawStrArg(args, "str"))
	}
	if rawStrArg(args, "num") != "42" {
		t.Fatalf("rawStrArg fallback = %q", rawStrArg(args, "num"))
	}
	if rawStrArg(args, "missing") != "" {
		t.Fatal("rawStrArg missing should be empty")
	}
	if !hasArg(args, "str") || hasArg(args, "nil") || hasArg(args, "missing") {
		t.Fatal("hasArg mismatch")
	}
	if intArg(args, "num") != 42 || intArg(args, "i64") != 7 || intArg(args, "f64") != 3 || intArg(args, "missing") != 0 || intArg(args, "str") != 0 {
		t.Fatal("intArg mismatch")
	}
	if !boolArg(args, "bool") || !boolArg(args, "bstr1") || !boolArg(args, "bstr0") || boolArg(args, "bno") || boolArg(args, "bint") || boolArg(args, "missing") {
		t.Fatal("boolArg mismatch")
	}
	if got := stringsArg(args, "ss"); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("stringsArg []string = %v", got)
	}
	if got := stringsArg(args, "any"); !reflect.DeepEqual(got, []string{"x", "y"}) {
		t.Fatalf("stringsArg []any = %v", got)
	}
	if got := stringsArg(args, "csv"); !reflect.DeepEqual(got, []string{"p", "q"}) {
		t.Fatalf("stringsArg csv = %v", got)
	}
	if stringsArg(args, "bad") != nil || stringsArg(args, "missing") != nil {
		t.Fatal("stringsArg unexpected non-nil")
	}
	if got := revsArg(args); !reflect.DeepEqual(got, map[string]int{"a": 2, "b": 3}) {
		t.Fatalf("revsArg = %v", got)
	}
	if got := revsArg(map[string]any{}); len(got) != 0 {
		t.Fatalf("revsArg empty = %v", got)
	}
}

func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("hello", 10); got != "hello" {
		t.Fatalf("short truncate = %q", got)
	}
	if got := truncateRunes("你好世界", 2); got != "你好" {
		t.Fatalf("rune truncate = %q", got)
	}
	if got := truncateRunes("你好世界", 4); got != "你好世界" {
		t.Fatalf("exact truncate = %q", got)
	}
}

func TestRequireReasonCapsAndBlank(t *testing.T) {
	reason, err := requireReason(map[string]any{"reason": "  因为  "})
	if err != nil || reason != "因为" {
		t.Fatalf("requireReason = %q, %v", reason, err)
	}
	long := strings.Repeat("因", 600)
	reason, err = requireReason(map[string]any{"reason": long})
	if err != nil || len([]rune(reason)) != 500 {
		t.Fatalf("capped reason len = %d, err = %v", len([]rune(reason)), err)
	}
	if _, err := requireReason(map[string]any{"reason": "   "}); err == nil {
		t.Fatal("blank reason accepted")
	}
}

func TestAuditArgsAndMutationPayload(t *testing.T) {
	long := strings.Repeat("x", auditStringMaxRunes+10)
	args := map[string]any{"reason": "secret should be dropped", "content": long, "limit": 5}
	out := auditArgs(args)
	if _, ok := out["reason"]; ok {
		t.Fatal("auditArgs must drop reason")
	}
	if got := out["content"].(string); len([]rune(got)) != auditStringMaxRunes {
		t.Fatalf("auditArgs did not truncate: len=%d", len([]rune(got)))
	}
	if out["limit"] != 5 {
		t.Fatalf("auditArgs lost non-string arg: %v", out["limit"])
	}
	payload := mutationPayload(args, "because", map[string]any{"tool": "kb_unpin"})
	if payload["reason"] != "because" {
		t.Fatalf("payload reason = %v", payload["reason"])
	}
	if _, ok := payload["args"]; !ok {
		t.Fatal("payload missing args")
	}
	if _, ok := payload["undo"]; !ok {
		t.Fatal("payload missing undo")
	}
	payload = mutationPayload(args, "because", nil)
	if _, ok := payload["undo"]; ok {
		t.Fatal("nil undo should be omitted")
	}
}

func TestOriginAndEventHelpers(t *testing.T) {
	cases := []struct {
		actor driver.Actor
		want  string
	}{
		{driver.Actor{SessionID: "session:1"}, "chat"},
		{driver.Actor{WorkItemID: "wi:1"}, "sdlc"},
		{driver.Actor{StageRunID: "sr:1"}, "sdlc"},
		{driver.Actor{DispatchID: "d:1"}, "sdlc"},
		{driver.Actor{}, "direct"},
	}
	for _, tc := range cases {
		if got := originOf(tc.actor); got != tc.want {
			t.Fatalf("originOf(%+v) = %q, want %q", tc.actor, got, tc.want)
		}
		if got := actorLabel(tc.actor); got != "agent:"+tc.want {
			t.Fatalf("actorLabel = %q", got)
		}
	}
	svc := newBareService()
	actor := driver.Actor{SessionID: "session:1", TurnID: "turn:2", BotKey: "bot"}
	ev := svc.baseEvent(actor, "propose")
	if ev.Kind != "propose" || ev.Tool != "kb_propose" || ev.Origin != "chat" || ev.SessionID != "session:1" || ev.TurnID != "turn:2" || ev.BotKey != "bot" {
		t.Fatalf("baseEvent = %+v", ev)
	}
}

func TestViewHelpers(t *testing.T) {
	now := time.Now()
	later := now.Add(time.Hour)
	item := core.Item{
		ID: "memory:1", Scope: "person", Type: "fact", Content: "c", Status: "adopted",
		Origin: "agent", AdoptedBy: "agent:chat", Rev: 3, Pinned: true, Importance: 2.5,
		SourceTurn: "turn:1", SourceSession: "session:1", SourceSeq: 4, SourceTask: "task:1",
		Tags: []string{"a"}, UseCount: 1, InjectCount: 2, FetchCount: 3, CiteCount: 4,
		OKCount: 5, FailCount: 6, CreatedAt: now, LastUsedAt: &later, LastAccessedAt: &later,
	}
	v := itemView(item)
	if v.ID != item.ID || v.Rev != 3 || !v.Pinned || v.AdoptedBy != "agent:chat" || v.SourceTask != "task:1" || v.CiteCount != 4 || v.LastAccessedAt == nil {
		t.Fatalf("itemView = %+v", v)
	}
	views := itemViews([]core.Item{item})
	if len(views) != 1 || views[0].ID != "memory:1" {
		t.Fatalf("itemViews = %+v", views)
	}
	if got := itemViews(nil); got == nil || len(got) != 0 {
		t.Fatalf("itemViews(nil) = %#v, want empty non-nil", got)
	}

	ev := eventView(store.KBEvent{
		ID: "kb_event:1", TS: now, Kind: "propose", Tool: "kb_propose", Origin: "chat",
		SessionID: "session:1", TurnID: "turn:1", BotKey: "bot", WorkItemID: "wi",
		StageRunID: "sr", DispatchID: "d", Query: "q", TargetIDs: []string{"a"},
		HitIDs: []string{"a"}, Payload: map[string]any{"k": "v"}, Outcome: "ok", LatencyMS: 12,
	})
	if ev.ID != "kb_event:1" || ev.Kind != "propose" || ev.DispatchID != "d" || ev.Query != "q" || ev.LatencyMS != 12 || ev.Payload["k"] != "v" {
		t.Fatalf("eventView = %+v", ev)
	}

	doc := docViewOf(store.KBDoc{
		ID: "doc:1", Title: "t", Body: "b", Scope: "person", Version: 2, Rev: 4,
		Status: "adopted", Source: "manual", Tags: nil, ProjectID: "project:1",
		UpdatedBy: "agent:chat", CreatedAt: now, UpdatedAt: &later, DeletedAt: nil,
	})
	if doc.ID != "doc:1" || doc.Tags == nil || len(doc.Tags) != 0 || doc.Rev != 4 || doc.Version != 2 {
		t.Fatalf("docViewOf = %+v", doc)
	}
	tagged := docViewOf(store.KBDoc{ID: "doc:2", Tags: []string{"x"}})
	if !reflect.DeepEqual(tagged.Tags, []string{"x"}) {
		t.Fatalf("docViewOf tags = %v", tagged.Tags)
	}
	if docs := docViews([]store.KBDoc{{ID: "doc:1"}, {ID: "doc:2"}}); len(docs) != 2 || docs[1].ID != "doc:2" {
		t.Fatalf("docViews = %+v", docs)
	}
	if docs := docViews(nil); docs == nil || len(docs) != 0 {
		t.Fatalf("docViews(nil) = %#v", docs)
	}

	att := attachViewOf(store.KBAttach{
		ID: "attach:1", TurnID: "turn:1", DocID: "doc:1", Name: "n.txt", Mime: "text/plain",
		Size: 5, Path: "/p", SHA256: "abc", Source: "import", CreatedAt: now,
	})
	if att.ID != "attach:1" || att.Name != "n.txt" || att.Size != 5 || att.SHA256 != "abc" {
		t.Fatalf("attachViewOf = %+v", att)
	}
	if atts := attachViews([]store.KBAttach{{ID: "attach:1"}}); len(atts) != 1 || atts[0].ID != "attach:1" {
		t.Fatalf("attachViews = %+v", atts)
	}
	if atts := attachViews(nil); atts == nil || len(atts) != 0 {
		t.Fatalf("attachViews(nil) = %#v", atts)
	}

	proj := projectViewOf(store.KBProject{
		ID: "project:1", Key: "k", Name: "n", Path: "/p", Description: "d",
		Rev: 2, UpdatedBy: "agent:chat", CreatedAt: now, UpdatedAt: now,
	})
	if proj.ID != "project:1" || proj.Key != "k" || proj.Rev != 2 || proj.Description != "d" {
		t.Fatalf("projectViewOf = %+v", proj)
	}
	if projs := projectViews([]store.KBProject{{ID: "project:1"}}); len(projs) != 1 || projs[0].ID != "project:1" {
		t.Fatalf("projectViews = %+v", projs)
	}
	if projs := projectViews(nil); projs == nil || len(projs) != 0 {
		t.Fatalf("projectViews(nil) = %#v", projs)
	}
}

func TestTopCounts(t *testing.T) {
	counts := map[string]int{"b": 2, "a": 2, "c": 5, "d": 1}
	got := topCounts(counts, 3)
	want := []idCount{{ID: "c", Count: 5}, {ID: "a", Count: 2}, {ID: "b", Count: 2}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("topCounts = %+v, want %+v", got, want)
	}
	if got := topCounts(counts, 10); len(got) != 4 {
		t.Fatalf("topCounts limit > len = %d", len(got))
	}
	if got := topCounts(map[string]int{}, 5); len(got) != 0 || got == nil {
		t.Fatalf("topCounts empty = %#v", got)
	}
}

func TestDocComparable(t *testing.T) {
	d := store.KBDoc{Title: "  标题  ", Body: "  正文  "}
	if got := docComparable(d); got != "  标题  \n  正文  " {
		// Only the joins trim edges, not each field; the combined string is trimmed.
		if got != strings.TrimSpace("  标题  \n  正文  ") {
			t.Fatalf("docComparable = %q", got)
		}
	}
	long := store.KBDoc{Title: "t", Body: strings.Repeat("b", 2000)}
	if got := docComparable(long); len([]rune(got)) != 1500 {
		t.Fatalf("docComparable len = %d, want 1500", len([]rune(got)))
	}
}

func TestConflictMatch(t *testing.T) {
	if got := conflictMatch("用户偏好中文回复", "用户偏好中文回复"); got != "restated" {
		t.Fatalf("identical conflictMatch = %q", got)
	}
	if got := conflictMatch("用户偏好中文回复", "用户偏好繁体中文回复"); got == "" {
		t.Fatal("similar texts should match")
	}
	if got := conflictMatch("用户偏好中文回复", "数据库端口是 20180"); got != "" {
		t.Fatalf("unrelated conflictMatch = %q", got)
	}
}

func TestEventForCarriesActor(t *testing.T) {
	actor := driver.Actor{WorkItemID: "wi:1", StageRunID: "sr:1", DispatchID: "d:1"}
	ev := eventFor(actor, "inject", "recall")
	if ev.Origin != "sdlc" || ev.Kind != "inject" || ev.Tool != "recall" || ev.WorkItemID != "wi:1" || ev.StageRunID != "sr:1" || ev.DispatchID != "d:1" {
		t.Fatalf("eventFor = %+v", ev)
	}
}

func TestLogInjectionNilSinkIsNoop(t *testing.T) {
	if err := LogInjection(testCtx, nil, driver.Actor{}, "q", []string{"a"}); err != nil {
		t.Fatalf("nil sink err = %v", err)
	}
	if err := LogInjection(testCtx, nil, driver.Actor{}, "q", nil); err != nil {
		t.Fatalf("empty ids err = %v", err)
	}
}

func TestNewAndStoreExposeDependencies(t *testing.T) {
	svc := New(nil)
	if svc == nil || svc.Store() != nil {
		t.Fatalf("New(nil) = %+v", svc)
	}
	if svc.mem == nil {
		t.Fatal("New did not initialise the memory handle")
	}
}

func TestCitationIDsCapsAtLimit(t *testing.T) {
	var b strings.Builder
	for i := 0; i < maxCitationsPerAnswer+5; i++ {
		b.WriteString("[kb:memory:")
		b.WriteString(string(rune('a' + i%26)))
		b.WriteString(string(rune('a' + i/26)))
		b.WriteString("] ")
	}
	if got := CitationIDs(b.String()); len(got) != maxCitationsPerAnswer {
		t.Fatalf("CitationIDs length = %d, want %d", len(got), maxCitationsPerAnswer)
	}
	if got := CitationIDs("no citations here"); got != nil {
		t.Fatalf("CitationIDs(no match) = %v", got)
	}
	if got := CitationIDs("[kb:] [kb: ]"); got != nil {
		t.Fatalf("CitationIDs(empty ids) = %v", got)
	}
}

func TestBuiltinSkillDirEmptyBase(t *testing.T) {
	if _, err := BuiltinSkillDir("   "); err == nil {
		t.Fatal("empty base dir accepted")
	}
}

func TestHandleMCPLineBranches(t *testing.T) {
	svc := newBareService()
	actor := driver.Actor{}
	cases := []struct {
		name     string
		svc      ToolCaller
		line     string
		wantResp bool
		wantCode int
		wantText string
	}{
		{"parse error", svc, "{not json", true, mcpCodeParse, "invalid JSON"},
		{"notification", svc, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, false, 0, ""},
		{"missing method", svc, `{"jsonrpc":"2.0","id":1}`, true, mcpCodeInvalidRequest, "missing method"},
		{"ping", svc, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, true, 0, ""},
		{"tools/list", svc, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, true, 0, ""},
		{"tools/call bad params", svc, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":"oops"}`, true, mcpCodeInvalidParams, "invalid params"},
		{"tools/call missing name", svc, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{}}`, true, mcpCodeInvalidParams, "missing tool name"},
		{"tools/call no service", nil, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kb_search"}}`, true, mcpCodeInternal, "not configured"},
		{"tools/call tool error", svc, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"nope"}}`, true, 0, ""},
		{"unknown method", svc, `{"jsonrpc":"2.0","id":1,"method":"bogus"}`, true, mcpCodeMethodNotFound, "method not found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, respond := handleMCPLine(testCtx, tc.svc, actor, tc.line)
			if respond != tc.wantResp {
				t.Fatalf("respond = %v, want %v", respond, tc.wantResp)
			}
			if !respond {
				return
			}
			if tc.wantCode != 0 {
				if resp.Error == nil || resp.Error.Code != tc.wantCode || !strings.Contains(resp.Error.Message, tc.wantText) {
					t.Fatalf("resp.Error = %+v, want code %d / %q", resp.Error, tc.wantCode, tc.wantText)
				}
				return
			}
			if resp.Error != nil {
				t.Fatalf("unexpected error: %+v", resp.Error)
			}
			if resp.Result == nil {
				t.Fatal("missing result")
			}
		})
	}
	// tools/call on a bare service surfaces the tool error as isError content.
	resp, respond := handleMCPLine(testCtx, svc, actor, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kb_search","arguments":{}}}`)
	if !respond || resp.Error != nil {
		t.Fatalf("tool error response = %+v, %v", resp, respond)
	}
	if m, ok := resp.Result.(map[string]any); !ok || m["isError"] != true {
		t.Fatalf("tool error result = %#v", resp.Result)
	}
}
