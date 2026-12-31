package cmdb

import (
	"errors"
	"math"
	"strings"
	"testing"
)

func TestValidateKeyBoundaries(t *testing.T) {
	valid := []string{
		"ab", strings.Repeat("a", 64),
		"service:payment-api", "host:web-01", "k8s:prod.cluster_1", "db:a.b",
	}
	for _, k := range valid {
		if err := validateKey(k); err != nil {
			t.Errorf("validateKey(%q) = %v, want nil", k, err)
		}
	}
	invalid := []string{
		"", "a", strings.Repeat("a", 65), "UPPER", ":leading", "-dash", "has space", "has/slash", "中文",
	}
	for _, k := range invalid {
		err := validateKey(k)
		if !errors.Is(err, ErrValidation) {
			t.Errorf("validateKey(%q) = %v, want ErrValidation", k, err)
		}
	}
}

func TestValidateCIWhitelistAndDefaults(t *testing.T) {
	for _, typ := range CITypes {
		ci := CI{Key: "service:x", Type: typ, Rev: 9, Status: StatusRetired, Source: SourceDiscovered}
		if err := validateCI(&ci); err != nil {
			t.Errorf("type %q rejected: %v", typ, err)
		}
		if ci.Rev != 1 || ci.Status != StatusActive || ci.Source != SourceManual {
			t.Errorf("type %q defaults not forced: rev=%d status=%s source=%s", typ, ci.Rev, ci.Status, ci.Source)
		}
		if ci.Name != "service:x" {
			t.Errorf("empty name should default to key, got %q", ci.Name)
		}
	}
	ci := CI{Key: "service:x", Type: "rack"}
	if err := validateCI(&ci); !errors.Is(err, ErrValidation) {
		t.Errorf("type rack: got %v, want ErrValidation", err)
	}
}

func TestValidateCIFields(t *testing.T) {
	base := func() CI { return CI{Key: "service:x", Type: TypeService} }

	ci := base()
	ci.Name = "  " + strings.Repeat("名", 120) + "  "
	if err := validateCI(&ci); err != nil {
		t.Errorf("120-rune name should pass: %v", err)
	}
	ci = base()
	ci.Name = strings.Repeat("名", 121)
	if err := validateCI(&ci); !errors.Is(err, ErrValidation) {
		t.Errorf("121-rune name: got %v, want ErrValidation", err)
	}
	ci = base()
	ci.Name = "bad\nname"
	if err := validateCI(&ci); !errors.Is(err, ErrValidation) {
		t.Errorf("control char in name: got %v, want ErrValidation", err)
	}
	ci = base()
	ci.Owner = strings.Repeat("o", 65)
	if err := validateCI(&ci); !errors.Is(err, ErrValidation) {
		t.Errorf("65-char owner: got %v, want ErrValidation", err)
	}
	ci = base()
	ci.Project = "  prod  "
	ci.Env = " prod "
	ci.Owner = " team-a "
	if err := validateCI(&ci); err != nil {
		t.Fatalf("free fields should pass: %v", err)
	}
	if ci.Project != "prod" || ci.Env != "prod" || ci.Owner != "team-a" {
		t.Errorf("free fields not trimmed: %+v", ci)
	}
}

func TestValidateLabels(t *testing.T) {
	ok := map[string]string{"app.kubernetes.io/name": "payment", "tier_1": "core"}
	if out, err := validateLabels(ok); err != nil || len(out) != 2 {
		t.Errorf("valid labels rejected: %v", err)
	}
	cases := []map[string]string{
		{"BadKey": "v"},
		{"-dash": "v"},
		{strings.Repeat("k", 33): "v"},
		{"k": strings.Repeat("v", 65)},
		{"k": "line\nbreak"},
	}
	for _, c := range cases {
		if _, err := validateLabels(c); !errors.Is(err, ErrValidation) {
			t.Errorf("labels %v: got %v, want ErrValidation", c, err)
		}
	}
	many := map[string]string{}
	for i := 0; i < 33; i++ {
		many["k"+strings.Repeat("x", i)] = "v"
	}
	if _, err := validateLabels(many); !errors.Is(err, ErrValidation) {
		t.Errorf("33 labels: got %v, want ErrValidation", err)
	}
}

func TestValidateAttrs(t *testing.T) {
	ok := map[string]any{
		"address": "10.0.0.1", "port": float64(22), "int": 5, "tls": true, "long": strings.Repeat("s", 256),
	}
	if _, err := validateAttrs(ok); err != nil {
		t.Errorf("valid attrs rejected: %v", err)
	}
	cases := []map[string]any{
		{"nested": map[string]any{"a": "b"}},
		{"list": []any{"a"}},
		{"nil": nil},
		{"long": strings.Repeat("s", 257)},
		{"nan": math.NaN()},
		{"inf": math.Inf(1)},
		{"ctrl": "a\tb"},
		{"": "v"},
	}
	for _, c := range cases {
		if _, err := validateAttrs(c); !errors.Is(err, ErrValidation) {
			t.Errorf("attrs %v: got %v, want ErrValidation", c, err)
		}
	}
	many := map[string]any{}
	for i := 0; i < 33; i++ {
		many[strings.Repeat("k", i+1)] = "v"
	}
	if _, err := validateAttrs(many); !errors.Is(err, ErrValidation) {
		t.Errorf("33 attrs: got %v, want ErrValidation", err)
	}
}

func TestValidatePatch(t *testing.T) {
	str := func(s string) *string { return &s }

	if _, err := validatePatch("service:x", CIPatch{}, 0); !errors.Is(err, ErrValidation) {
		t.Errorf("rev 0: got %v, want ErrValidation", err)
	}
	for name, p := range map[string]CIPatch{
		"key":    {Key: str("service:y")},
		"type":   {Type: str(TypeHost)},
		"source": {Source: str(SourceImported)},
	} {
		if _, err := validatePatch("service:x", p, 1); !errors.Is(err, ErrValidation) {
			t.Errorf("patch with %s: got %v, want ErrValidation", name, err)
		}
	}
	empty := ""
	out, err := validatePatch("service:x", CIPatch{Name: &empty}, 1)
	if err != nil {
		t.Fatalf("empty name patch: %v", err)
	}
	if out.Name == nil || *out.Name != "service:x" {
		t.Errorf("empty patch name should normalise to key, got %v", out.Name)
	}
	p := CIPatch{Owner: str("  team-b "), Labels: &map[string]string{"env": "prod"}}
	out, err = validatePatch("service:x", p, 3)
	if err != nil {
		t.Fatalf("valid patch: %v", err)
	}
	if *out.Owner != "team-b" || (*out.Labels)["env"] != "prod" {
		t.Errorf("patch not normalised: %+v", out)
	}
}

func TestValidateRelAndLink(t *testing.T) {
	for _, r := range Rels {
		if err := validateRel("service:a", r, "host:b"); err != nil {
			t.Errorf("rel %q rejected: %v", r, err)
		}
	}
	if err := validateRel("service:a", "owns", "host:b"); !errors.Is(err, ErrValidation) {
		t.Errorf("unknown rel: got %v", err)
	}
	if err := validateRel("service:a", RelRunsOn, "service:a"); !errors.Is(err, ErrValidation) {
		t.Errorf("self loop: got %v", err)
	}
	if err := validateRel("BAD", RelRunsOn, "host:b"); !errors.Is(err, ErrValidation) {
		t.Errorf("bad from: got %v", err)
	}
	if err := validateConfidence(1.0001); !errors.Is(err, ErrValidation) {
		t.Errorf("confidence > 1: got %v", err)
	}
	if err := validateConfidence(-0.1); !errors.Is(err, ErrValidation) {
		t.Errorf("confidence < 0: got %v", err)
	}
	if err := validateConfidence(0); err != nil || validateConfidence(1) != nil {
		t.Errorf("confidence bounds 0 and 1 must be accepted")
	}

	if _, _, _, _, err := validateLink("service:x", RefAccessTarget, " web-01 ", " access "); err != nil {
		t.Errorf("valid link rejected: %v", err)
	}
	if _, _, _, _, err := validateLink("service:x", RefOpsProfile, "p1", ""); !errors.Is(err, ErrValidation) {
		t.Errorf("ops_profile must be rejected in M1: got %v", err)
	}
	if _, _, _, _, err := validateLink("service:x", RefDoc, "  ", ""); !errors.Is(err, ErrValidation) {
		t.Errorf("empty ref_key: got %v", err)
	}
	if _, _, _, _, err := validateLink("service:x", RefDoc, "doc:a", strings.Repeat("r", 33)); !errors.Is(err, ErrValidation) {
		t.Errorf("long role: got %v", err)
	}
}
