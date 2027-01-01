package repomap

import (
	"os"
	"strings"
	"testing"
)

func loadFixture(t *testing.T, lang, path string) (fileTags, []OutlineSym) {
	t.Helper()
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tg := taggerFor(lang)
	if tg == nil {
		t.Fatalf("no tagger for %s", lang)
	}
	ft, err := tg.tags(path, src)
	if err != nil {
		t.Fatalf("%s tags: %v", lang, err)
	}
	syms, err := tg.outline(path, src)
	if err != nil {
		t.Fatalf("%s outline: %v", lang, err)
	}
	return ft, syms
}

func defByName(t *testing.T, ft fileTags, name string) defTag {
	t.Helper()
	for _, d := range ft.Defs {
		if d.Name == name {
			return d
		}
	}
	t.Fatalf("def %q not found in %+v", name, ft.Defs)
	return defTag{}
}

func TestTreeTaggerTypeScript(t *testing.T) {
	ft, syms := loadFixture(t, "typescript", "testdata/ts/sample.txt")
	g := defByName(t, ft, "Greeter")
	if g.Kind != "interface" || g.Signature != "export interface Greeter" || g.Line != 3 || g.EndLine != 5 {
		t.Errorf("Greeter = %+v", g)
	}
	p := defByName(t, ft, "Person")
	if p.Kind != "class" || p.Line != 9 || p.EndLine != 17 {
		t.Errorf("Person = %+v", p)
	}
	if !strings.Contains(p.Signature, "class Person") || strings.Contains(p.Signature, "{") {
		t.Errorf("Person signature = %q", p.Signature)
	}
	greet := defByName(t, ft, "greet")
	if greet.Kind != "method" || greet.Scope != "Person" {
		t.Errorf("greet = %+v", greet)
	}
	// Signature stops before the body "{".
	if strings.Contains(greet.Signature, "{") || strings.Contains(greet.Signature, "helper") {
		t.Errorf("greet signature leaked body: %q", greet.Signature)
	}
	top := defByName(t, ft, "topLevel")
	if top.Kind != "function" || !strings.HasPrefix(top.Signature, "export function topLevel(a: number") || strings.Contains(top.Signature, "SENTINEL") {
		t.Errorf("topLevel = %+v", top)
	}
	for _, d := range ft.Defs {
		if strings.Contains(d.Signature, "SENTINEL") {
			t.Errorf("signature leaked body sentinel: %+v", d)
		}
	}
	if ft.Refs["helper"] == 0 {
		t.Errorf("refs missing helper: %+v", ft.Refs)
	}
	// Outline nesting: methods are children of the class at depth 1.
	depths := map[string]int{}
	for _, s := range syms {
		depths[s.Name] = s.Depth
	}
	if depths["Person"] != 0 || depths["greet"] != 1 || depths["topLevel"] != 0 {
		t.Errorf("outline depths = %+v", depths)
	}
	for _, s := range syms {
		if s.Name == "greet" && s.Scope != "Person" {
			t.Errorf("outline greet scope = %q", s.Scope)
		}
	}
}

func TestTreeTaggerTSXAndJS(t *testing.T) {
	ft, _ := loadFixture(t, "tsx", "testdata/tsx/sample.txt")
	for _, n := range []string{"Props", "Card", "App"} {
		d := defByName(t, ft, n)
		if strings.Contains(d.Signature, "<div") || strings.Contains(d.Signature, "{") {
			t.Errorf("%s tsx signature leaked JSX/body: %q", n, d.Signature)
		}
	}
	if app := defByName(t, ft, "App"); app.Kind != "function" {
		t.Errorf("App kind = %q", app.Kind)
	}
	if card := defByName(t, ft, "Card"); !strings.HasPrefix(card.Signature, "export function Card") {
		t.Errorf("Card signature = %q", card.Signature)
	}

	jft, jsyms := loadFixture(t, "javascript", "testdata/js/sample.txt")
	inc := defByName(t, jft, "inc")
	if inc.Kind != "method" || inc.Scope != "Counter" || strings.Contains(inc.Signature, "{") {
		t.Errorf("inc = %+v", inc)
	}
	if d := defByName(t, jft, "makeCounter"); d.Kind != "function" || d.Line != 11 {
		t.Errorf("makeCounter = %+v", d)
	}
	if len(jsyms) == 0 || jsyms[0].Name != "Counter" {
		t.Errorf("js outline = %+v", jsyms)
	}
}

func TestTreeTaggerPython(t *testing.T) {
	ft, syms := loadFixture(t, "python", "testdata/py/sample.txt")
	animal := defByName(t, ft, "Animal")
	if animal.Kind != "class" || animal.Line != 4 || animal.EndLine != 11 {
		t.Errorf("Animal = %+v", animal)
	}
	if !strings.HasSuffix(animal.Signature, ":") || strings.Contains(animal.Signature, "SENTINEL") {
		t.Errorf("Animal signature = %q", animal.Signature)
	}
	speak := defByName(t, ft, "speak")
	if speak.Kind != "function" || speak.Line != 10 || strings.Contains(speak.Signature, "{") || !strings.HasSuffix(speak.Signature, ":") {
		t.Errorf("speak = %+v", speak)
	}
	// Decorated function: line is the def line, not the decorator.
	top := defByName(t, ft, "top_level")
	if top.Line != 15 || top.EndLine != 17 {
		t.Errorf("top_level lines = %d-%d, want 15-17", top.Line, top.EndLine)
	}
	if !strings.HasPrefix(top.Signature, "def top_level(a: int") || strings.Contains(top.Signature, "return") {
		t.Errorf("top_level signature = %q", top.Signature)
	}
	if ft.Refs["helper"] == 0 {
		t.Errorf("python refs missing helper: %+v", ft.Refs)
	}
	// Outline: methods nested under the class with Scope.
	var initSym *OutlineSym
	for i := range syms {
		if syms[i].Name == "__init__" {
			initSym = &syms[i]
		}
	}
	if initSym == nil || initSym.Depth != 1 || initSym.Scope != "Animal" {
		t.Errorf("outline __init__ = %+v", initSym)
	}
}

func TestSignatureTruncationAndSingleLine(t *testing.T) {
	long := "export function veryLongName(" + strings.Repeat("argument: string, ", 20) + "): void {"
	got := signatureAtLine([]byte(long+"\n  return;\n}\n"), 0, false)
	if len([]rune(got)) > MaxSignatureRunes {
		t.Errorf("signature too long: %d runes", len([]rune(got)))
	}
	if !strings.HasSuffix(got, "…") {
		t.Errorf("long signature should end with ellipsis: %q", got)
	}
	multi := "def f(\n    a: int,\n) -> int:\n    return a"
	got2 := signatureAtLine([]byte(multi), 0, true)
	if strings.Contains(got2, "{") || strings.Contains(got2, "return") {
		t.Errorf("python multiline signature leaked body: %q", got2)
	}
	if got2 != "def f( a: int, ) -> int:" {
		t.Errorf("python multiline signature = %q", got2)
	}
	// Signatures longer than 3 lines are cut at the line limit (宁短勿长).
	tooLong := "def g(\n    a: int,\n    b: int,\n    c: int,\n):\n    return a"
	if got3 := signatureAtLine([]byte(tooLong), 0, true); strings.Contains(got3, "c: int") {
		t.Errorf("3-line cap not applied: %q", got3)
	}
}
