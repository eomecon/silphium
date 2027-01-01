package repomap

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestOutlineGo(t *testing.T) {
	isolateCache(t, true)
	root := t.TempDir()
	writeFile(t, root, "demo/svc.go", goFixture)
	out, err := OutlineFile(context.Background(), root, "demo/svc.go", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Supported || out.Language != "go" || out.File != "demo/svc.go" {
		t.Fatalf("outline header = %+v", out)
	}
	if out.Total != 12 || len(out.Symbols) != 12 || out.Truncated {
		t.Fatalf("total=%d shown=%d truncated=%v", out.Total, len(out.Symbols), out.Truncated)
	}
	if strings.Contains(out.Text, "SENTINEL") {
		t.Errorf("outline leaked body sentinel")
	}
	if !strings.Contains(out.Text, "18-20  struct") && !strings.Contains(out.Text, "  struct      type Service struct") {
		t.Errorf("outline missing Service struct row: %s", out.Text)
	}
	if !strings.Contains(out.Text, "method      func (s *Service) Create(ctx int, in string) (int, error)") {
		t.Errorf("outline missing method row: %s", out.Text)
	}
	if strings.Count(out.Text, "\n") < 13 {
		t.Errorf("outline rows missing: %s", out.Text)
	}
}

func TestOutlineNestedAndBudget(t *testing.T) {
	isolateCache(t, true)
	root := t.TempDir()
	data, err := os.ReadFile("testdata/ts/sample.txt")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "sample.ts", string(data))
	out, err := OutlineFile(context.Background(), root, "sample.ts", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Supported || out.Language != "typescript" {
		t.Fatalf("outline = %+v", out)
	}
	if !strings.Contains(out.Text, "\n    ") && !strings.Contains(out.Text, "  greet") {
		t.Errorf("expected nested indentation for methods: %s", out.Text)
	}
	for _, s := range out.Symbols {
		if s.Name == "greet" && s.Depth != 1 {
			t.Errorf("greet depth = %d, want 1", s.Depth)
		}
	}
	// Many symbols with the minimum budget → truncates and reports the rest.
	var big strings.Builder
	big.Write(data)
	for i := 0; i < 40; i++ {
		big.WriteString("export function generatedFunction" + strconv.Itoa(i) + "(value: string): string { return value; }\n")
	}
	writeFile(t, root, "big.ts", big.String())
	small, err := OutlineFile(context.Background(), root, "big.ts", 200)
	if err != nil {
		t.Fatal(err)
	}
	if small.Tokens > 200 {
		t.Errorf("tokens %d > 200", small.Tokens)
	}
	if !small.Truncated || !strings.Contains(small.Text, "… 还有 ") {
		t.Errorf("expected truncation marker: %s", small.Text)
	}

	// Python outline.
	py, err := os.ReadFile("testdata/py/sample.txt")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "sample.py", string(py))
	pout, err := OutlineFile(context.Background(), root, "sample.py", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !pout.Supported || pout.Language != "python" || pout.Total != 4 {
		t.Errorf("python outline = %+v", pout)
	}
}

func TestOutlineUnsupportedAndErrors(t *testing.T) {
	isolateCache(t, true)
	root := t.TempDir()
	writeFile(t, root, "notes.md", "# hello\n")
	writeFile(t, root, "lib.rs", "fn rust_fn() {}\n")
	out, err := OutlineFile(context.Background(), root, "lib.rs", 0)
	if err != nil {
		t.Fatal(err)
	}
	if out.Supported || out.Total != 0 || out.Language != "rust" {
		t.Errorf("unsupported outline = %+v", out)
	}
	if !strings.Contains(out.Text, "supported=false") || !strings.Contains(out.Text, "v1 支持的语言: go, typescript, tsx, javascript, python") {
		t.Errorf("unsupported text = %q", out.Text)
	}
	// Directory → ErrNotFile.
	if _, err := OutlineFile(context.Background(), root, ".", 0); !errors.Is(err, ErrNotFile) {
		t.Errorf("directory outline err = %v, want ErrNotFile", err)
	}
	// Missing → ErrNoPath.
	if _, err := OutlineFile(context.Background(), root, "nope.go", 0); !errors.Is(err, ErrNoPath) {
		t.Errorf("missing outline err = %v, want ErrNoPath", err)
	}
	// Sensitive → rejected, never read.
	writeFile(t, root, ".env", "SECRET=1\n")
	if _, err := OutlineFile(context.Background(), root, ".env", 0); !errors.Is(err, ErrBadQuery) {
		t.Errorf("sensitive outline err = %v, want ErrBadQuery", err)
	}
	// Escape → ErrOutsideRoot / ErrNoPath.
	if _, err := OutlineFile(context.Background(), root, "../../etc/passwd", 0); !errors.Is(err, ErrOutsideRoot) && !errors.Is(err, ErrNoPath) {
		t.Errorf("escape outline err = %v", err)
	}
	// Bad tokens.
	writeFile(t, root, "a.go", "package a\n")
	if _, err := OutlineFile(context.Background(), root, "a.go", 50); !errors.Is(err, ErrBadTokens) {
		t.Errorf("bad tokens err = %v", err)
	}
}
