package repomap

import (
	"strconv"
	"strings"
	"testing"
)

func TestEstimateTokens(t *testing.T) {
	cases := map[string]int{
		"":         0,
		"a":        1,
		"abcd":     1,
		"abcde":    2,
		"中文":       2,
		"ab中文cd":   3, // 4 ascii → 1, 2 other → 2
		"line one": 2,
	}
	for in, want := range cases {
		if got := EstimateTokens(in); got != want {
			t.Errorf("EstimateTokens(%q) = %d, want %d", in, got, want)
		}
	}
}

func syntheticGraph() graphResult {
	defs := []defTag{
		{Name: "A", Kind: "function", Signature: "func A()", Line: 1, EndLine: 3},
		{Name: "B", Kind: "function", Signature: "func B()", Line: 10, EndLine: 12},
		{Name: "C", Kind: "function", Signature: "func C()", Line: 20, EndLine: 22},
		{Name: "D", Kind: "function", Signature: "func D()", Line: 30, EndLine: 32},
		{Name: "E", Kind: "function", Signature: "func E()", Line: 40, EndLine: 42},
	}
	return graphResult{
		files: []sourceFile{{rel: "a.go", lang: "go"}},
		tags:  []fileTags{{Rel: "a.go", Defs: defs}},
		ranked: []rankedDef{
			{fileIdx: 0, defIdx: 0, score: 1.0},
			{fileIdx: 0, defIdx: 4, score: 0.9},
		},
		others: []string{"z.rs"},
	}
}

func TestRenderOmissionMarkersAndHeader(t *testing.T) {
	g := syntheticGraph()
	g.others = nil
	items := mapItems(g)
	info := headerInfo{root: "/abs/root", scope: ".", filesIndexed: 1, symbolsTotal: 5, budget: 1024}
	text, out, fs, ss, _ := renderMap(g, items, info)
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if !strings.HasPrefix(lines[0], "repo_map: root=/abs/root scope=. files=1/1 symbols=2/5 tokens≈") {
		t.Fatalf("header = %q", lines[0])
	}
	if !strings.Contains(lines[0], "truncated=false") {
		t.Errorf("expected truncated=false: %q", lines[0])
	}
	if fs != 1 || ss != 2 || out.filesShown != 1 || out.symbolsShown != 2 {
		t.Errorf("counts fs=%d ss=%d out=%+v", fs, ss, out)
	}
	want := []string{
		"a.go",
		"  func A()",
		"  ⋮",
		"  func E()",
		"next: repo_outline a.go · repo_search_symbol A",
	}
	if strings.Join(lines[1:], "|") != strings.Join(want, "|") {
		t.Errorf("body = %q, want %q", strings.Join(lines[1:], "\n"), strings.Join(want, "\n"))
	}
}

func TestRenderOmissionBeforeFirstKept(t *testing.T) {
	g := syntheticGraph()
	g.others = nil
	g.ranked = []rankedDef{{fileIdx: 0, defIdx: 2, score: 1.0}}
	items := mapItems(g)
	text, _, _, _, _ := renderMap(g, items, headerInfo{root: "/r", scope: ".", filesIndexed: 1, symbolsTotal: 5, budget: 1024})
	body := text[strings.Index(text, "\n")+1:]
	if !strings.Contains(body, "  ⋮\n  func C()\n") {
		t.Errorf("want leading ⋮ before first kept def, body=%q", body)
	}
}

func TestRenderBudgetTrimsAndMinimum(t *testing.T) {
	// Build a real synthetic repo of many files so trimming must kick in.
	isolateCache(t, true)
	root := t.TempDir()
	for i := 0; i < 20; i++ {
		n := "file" + strconv.Itoa(i) + ".go"
		writeFile(t, root, n, "package p\nfunc Alpha"+strconv.Itoa(i)+"(x int) int { return x }\nfunc Beta"+strconv.Itoa(i)+"(y int) int { return y }\ntype Type"+strconv.Itoa(i)+" struct{ Z int }\n")
	}
	res, err := Build(t.Context(), Options{Root: root, Path: root, Tokens: 300})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Errorf("expected truncated=true at 300 tokens")
	}
	if res.Tokens > 300 {
		t.Errorf("tokens %d > budget 300", res.Tokens)
	}
	if EstimateTokens(res.Map) != res.Tokens {
		t.Errorf("Result.Tokens mismatch")
	}
	if !strings.HasPrefix(res.Map, "repo_map: ") {
		t.Errorf("header missing: %q", res.Map[:40])
	}

	// A budget that cannot even hold the header yields the minimal message.
	g := syntheticGraph()
	items := mapItems(g)
	text, out, fs, ss, _ := renderMap(g, items, headerInfo{root: "/r", scope: ".", filesIndexed: 1, symbolsTotal: 5, budget: 1})
	if fs != 0 || ss != 0 || !out.truncated {
		t.Errorf("tiny budget: fs=%d ss=%d out=%+v", fs, ss, out)
	}
	if !strings.Contains(text, "预算过小，未放下任何符号") {
		t.Errorf("tiny budget text = %q", text)
	}
	if EstimateTokens(text) > 1 {
		t.Logf("note: minimal text exceeds budget 1 (tokens=%d) as designed for the lo==0 floor", EstimateTokens(text))
	}
}

func TestRenderOthersBlockAndTruncation(t *testing.T) {
	var paths []string
	for i := 0; i < 40; i++ {
		paths = append(paths, "some/long/directory/path/file"+strings.Repeat("x", 6)+".rs")
	}
	line := otherLine(paths)
	if !strings.HasPrefix(line, "其它代码文件（无符号）: ") {
		t.Errorf("prefix missing: %q", line)
	}
	if !strings.HasSuffix(line, " …") {
		t.Errorf("long others list should end with ellipsis: %q", line)
	}
	if n := len([]rune(strings.TrimPrefix(line, "其它代码文件（无符号）: "))); n > 302 {
		t.Errorf("others list too long: %d runes", n)
	}
	short := otherLine([]string{"a.rs", "b.rs"})
	if short != "其它代码文件（无符号）: a.rs b.rs" {
		t.Errorf("short others line = %q", short)
	}
}

func TestRenderEmptyItems(t *testing.T) {
	g := graphResult{}
	text, out, fs, ss, _ := renderMap(g, nil, headerInfo{root: "/r", scope: ".", budget: 1024})
	if fs != 0 || ss != 0 || out.truncated {
		t.Errorf("empty repo counts: fs=%d ss=%d truncated=%v", fs, ss, out.truncated)
	}
	if !strings.Contains(text, "没有可展示的符号") {
		t.Errorf("empty text = %q", text)
	}
}
