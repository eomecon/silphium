package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/tool"
)

func TestRunToolListAndHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	registry, err := tool.NewRegistry(
		tool.Spec{Name: "ocr", Summary: "review", Run: func(context.Context, []string, tool.Streams) error { return nil }},
		tool.Spec{Name: "lint", Summary: "static check", Run: func(context.Context, []string, tool.Streams) error { return nil }},
	)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	runner := toolRunner{
		registry: registry,
		out:      &out,
		errOut:   &errOut,
	}
	if err := runner.run(context.Background(), []string{"list"}); err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(out.String(), "ocr") || !strings.Contains(out.String(), "lint") || !strings.Contains(out.String(), "内置可用") {
		t.Fatalf("list output = %q", out.String())
	}

	out.Reset()
	if err := runner.run(context.Background(), []string{"list", "--json"}); err != nil {
		t.Fatalf("list --json: %v", err)
	}
	var entries []toolListEntry
	if err := json.Unmarshal(out.Bytes(), &entries); err != nil {
		t.Fatalf("decode json: %v (%q)", err, out.String())
	}
	want := []toolListEntry{
		{Name: "ocr", Summary: "review", Builtin: true},
		{Name: "lint", Summary: "static check", Builtin: true},
	}
	if !reflect.DeepEqual(entries, want) {
		t.Fatalf("entries = %+v", entries)
	}

	out.Reset()
	if err := runner.run(context.Background(), []string{"help"}); err != nil {
		t.Fatalf("help: %v", err)
	}
	if !strings.Contains(out.String(), "ocr [参数...]") || !strings.Contains(out.String(), "无需安装外部命令") {
		t.Fatalf("help output = %q", out.String())
	}
}

func TestRunToolInvokeAndErrors(t *testing.T) {
	var out, errOut bytes.Buffer
	var gotArgs []string
	registry, err := tool.NewRegistry(
		tool.Spec{Name: "ocr", Run: func(ctx context.Context, args []string, streams tool.Streams) error {
			gotArgs = append([]string(nil), args...)
			_, _ = streams.Err.Write([]byte("to stderr"))
			return errors.New("boom")
		}},
	)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	runner := toolRunner{registry: registry, out: &out, errOut: &errOut}
	err = runner.run(context.Background(), []string{"ocr", "delegate", "preview", "--format", "json"})
	if err == nil || err.Error() != "boom" {
		t.Fatalf("run err = %v", err)
	}
	wantArgs := []string{"delegate", "preview", "--format", "json"}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Fatalf("args = %v", gotArgs)
	}
	if errOut.String() != "to stderr" {
		t.Fatalf("stderr = %q", errOut.String())
	}

	errOut.Reset()
	err = runner.run(context.Background(), []string{"missing"})
	if err == nil || !strings.Contains(err.Error(), "未知 tool") || !strings.Contains(errOut.String(), "tool 参数") {
		t.Fatalf("unknown tool err = %v, stderr = %q", err, errOut.String())
	}

	errOut.Reset()
	err = runner.run(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "缺少 tool 子命令") || !strings.Contains(errOut.String(), "tool 参数") {
		t.Fatalf("empty err = %v, stderr = %q", err, errOut.String())
	}
}

func TestRunToolOCRHelpWithoutConfig(t *testing.T) {
	var out, errOut bytes.Buffer
	runner := toolRunner{registry: tool.DefaultRegistry(), out: &out, errOut: &errOut}
	if err := runner.run(context.Background(), []string{"ocr", "--help"}); err != nil {
		t.Fatalf("ocr --help: %v", err)
	}
	if !strings.Contains(out.String(), "delegate preview") || errOut.Len() != 0 {
		t.Fatalf("out = %q, err = %q", out.String(), errOut.String())
	}
}
