package main

import (
	"reflect"
	"testing"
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
