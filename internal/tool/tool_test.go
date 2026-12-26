package tool

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRegistry(t *testing.T) {
	if _, err := NewRegistry(Spec{}); err == nil {
		t.Fatal("expected empty name error")
	}
	if _, err := NewRegistry(Spec{Name: "a"}); err == nil {
		t.Fatal("expected missing handler error")
	}
	if _, err := NewRegistry(
		Spec{Name: "a", Run: func(context.Context, []string, Streams) error { return nil }},
		Spec{Name: "a", Run: func(context.Context, []string, Streams) error { return nil }},
	); err == nil {
		t.Fatal("expected duplicate name error")
	}

	ran := ""
	reg, err := NewRegistry(
		Spec{Name: " ocr ", Summary: "review", Run: func(ctx context.Context, args []string, streams Streams) error {
			ran = strings.Join(args, " ")
			return errors.New("boom")
		}},
		Spec{Name: "lint", Run: func(context.Context, []string, Streams) error { return nil }},
	)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	got := reg.List()
	if len(got) != 2 || got[0].Name != "ocr" || got[1].Name != "lint" {
		t.Fatalf("List = %+v", got)
	}
	got[0].Name = "changed"
	if again := reg.List(); again[0].Name != "ocr" {
		t.Fatalf("List did not copy specs: %+v", again)
	}
	spec, ok := reg.Get("ocr")
	if !ok {
		t.Fatal("expected ocr tool")
	}
	if err := spec.Run(context.Background(), []string{"delegate", "preview"}, Streams{}); err == nil || err.Error() != "boom" {
		t.Fatalf("Run err = %v", err)
	}
	if ran != "delegate preview" {
		t.Fatalf("ran = %q", ran)
	}
	if _, ok := reg.Get("missing"); ok {
		t.Fatal("expected missing tool")
	}
}

func TestDefaultRegistryHasOCR(t *testing.T) {
	spec, ok := DefaultRegistry().Get("ocr")
	if !ok {
		t.Fatal("default registry missing ocr")
	}
	if spec.Summary == "" || spec.Run == nil {
		t.Fatalf("ocr spec = %+v", spec)
	}
	var out, errOut bytes.Buffer
	if err := spec.Run(context.Background(), []string{"--help"}, Streams{Out: &out, Err: &errOut}); err != nil {
		t.Fatalf("ocr --help: %v", err)
	}
	if !strings.Contains(out.String(), "silphium tool ocr delegate preview") {
		t.Fatalf("help output = %q", out.String())
	}
}
