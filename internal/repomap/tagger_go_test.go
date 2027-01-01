package repomap

import (
	"strings"
	"testing"
)

const goFixture = `package demo

import "fmt"

const Limit = 10
const (
	A = 1
	B = 2
)

var Global = "sentinel"
var X, Y int

type Service struct {
	Name string
}

type Reader interface {
	Read(p []byte) (int, error)
}

type Alias = string

func New(name string) *Service {
	bodyOnly := "SENTINEL_BODY_STRING"
	_ = bodyOnly
	return &Service{Name: name}
}

func (s *Service) Create(ctx int, in string) (int, error) {
	fmt.Println(Limit, Global, X, Y, ctx, in, len(in))
	return ctx, nil
}

func (s *Service) noResult() {}
`

func TestGoTaggerDefsAndSignatures(t *testing.T) {
	ft, err := goTagger{}.tags("demo.go", []byte(goFixture))
	if err != nil {
		t.Fatal(err)
	}
	type want struct{ name, kind, sig, scope string }
	wants := []want{
		{"Limit", "const", "const Limit", ""},
		{"A", "const", "const A", ""},
		{"B", "const", "const B", ""},
		{"Global", "var", "var Global", ""},
		{"X", "var", "var X", ""},
		{"Y", "var", "var Y", ""},
		{"Service", "struct", "type Service struct", ""},
		{"Reader", "interface", "type Reader interface", ""},
		{"Alias", "type", "type Alias", ""},
		{"New", "function", "func New(name string) *Service", ""},
		{"Create", "method", "func (s *Service) Create(ctx int, in string) (int, error)", "Service"},
		{"noResult", "method", "func (s *Service) noResult()", "Service"},
	}
	if len(ft.Defs) != len(wants) {
		for _, d := range ft.Defs {
			t.Logf("def: %+v", d)
		}
		t.Fatalf("got %d defs, want %d", len(ft.Defs), len(wants))
	}
	byName := map[string]defTag{}
	for _, d := range ft.Defs {
		byName[d.Name] = d
		if strings.Contains(d.Signature, "SENTINEL") {
			t.Errorf("signature of %s leaked body: %q", d.Name, d.Signature)
		}
	}
	for _, w := range wants {
		d, ok := byName[w.name]
		if !ok {
			t.Errorf("missing def %s", w.name)
			continue
		}
		if d.Kind != w.kind || d.Signature != w.sig || d.Scope != w.scope {
			t.Errorf("%s: got kind=%q sig=%q scope=%q, want kind=%q sig=%q scope=%q", w.name, d.Kind, d.Signature, d.Scope, w.kind, w.sig, w.scope)
		}
	}
	if s := byName["Service"]; s.Line != 14 || s.EndLine != 16 {
		t.Errorf("Service lines = %d-%d, want 14-16", s.Line, s.EndLine)
	}
	// Refs: predeclared (len, nil) and keywords excluded; fmt and Limit counted.
	if ft.Refs["len"] != 0 || ft.Refs["nil"] != 0 || ft.Refs["_"] != 0 {
		t.Errorf("predeclared/underscore leaked into refs: %+v", ft.Refs)
	}
	if ft.Refs["Limit"] != 1 || ft.Refs["Println"] != 1 {
		t.Errorf("refs mismatch: Limit=%d Println=%d", ft.Refs["Limit"], ft.Refs["Println"])
	}
	// Package qualifiers ("fmt" in fmt.Println) are not repo-level references;
	// local object uses (bodyOnly) are excluded as well.
	if ft.Refs["fmt"] != 0 || ft.Refs["bodyOnly"] != 0 {
		t.Errorf("package qualifier / local leaked into refs: %+v", ft.Refs)
	}
	if ft.Refs["Create"] != 0 {
		t.Errorf("declaration site counted as ref: %d", ft.Refs["Create"])
	}
	if len(ft.RefLines["Limit"]) != 1 || ft.RefLines["Limit"][0] != 31 {
		t.Errorf("RefLines[Limit]=%v, want [31]", ft.RefLines["Limit"])
	}
}

func TestNormalizeKind(t *testing.T) {
	cases := map[string]string{
		"definition.function":                         "function",
		"definition.method":                           "method",
		"definition.constructor":                      "method",
		"definition.class":                            "class",
		"definition.interface":                        "interface",
		"definition.struct":                           "struct",
		"definition.type":                             "type",
		"definition.alias":                            "type",
		"definition.enum":                             "enum",
		"definition.record":                           "type",
		"definition.trait":                            "type",
		"definition.module":                           "module",
		"definition.namespace":                        "module",
		"definition.constant":                         "const",
		"definition.variable":                         "var",
		"definition.veryLongOtherKindNameThatExceeds": "veryLongOtherKindNa…",
		"function":                                    "function",
	}
	for in, want := range cases {
		if got := normalizeKind(in); got != want {
			t.Errorf("normalizeKind(%q) = %q, want %q", in, got, want)
		}
	}
}
