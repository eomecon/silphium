package triage

import (
	"reflect"
	"strings"
	"testing"
)

func checkByCode(checks []Check, code string) Check {
	for _, c := range checks {
		if c.Code == code {
			return c
		}
	}
	return Check{}
}

func TestExtractConcreteValues(t *testing.T) {
	draft := "生产库地址是 10.0.0.8:3306，接口 https://api.example.com/v2/ping，文档 docs.example.com，" +
		"版本 v1.2.3，路径 /etc/nginx/nginx.conf，默认端口 3306，约 2 个副本。"
	got := extractConcreteValues(draft)
	want := []string{
		"10.0.0.8:3306", "https://api.example.com/v2/ping", "docs.example.com",
		"v1.2.3", "/etc/nginx/nginx.conf",
	}
	for _, w := range want {
		found := false
		for _, g := range got {
			if strings.EqualFold(g, w) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("extractConcreteValues missing %q; got %v", w, got)
		}
	}
	// Nested tokens (the IP inside host:port, the host inside the URL) are not repeated.
	count := 0
	for _, g := range got {
		if strings.EqualFold(g, "10.0.0.8") || strings.EqualFold(g, "api.example.com") {
			count++
		}
	}
	if count != 0 {
		t.Errorf("nested values should be dropped, got %v", got)
	}
}

func TestEvaluateChecksAllPass(t *testing.T) {
	g := Generation{
		Category: "数据库连接地址", CategoryDef: "问某个环境数据库的地址或端口",
		Evidence: []GenerationEvidence{{Type: EvidenceCMDB, RefID: "ci:db_prod", Note: "主库地址"}},
		Draft:    "生产库地址是 10.0.0.8:3306。",
		Verdict:  VerdictYes,
	}
	evidence := []Evidence{{Type: EvidenceCMDB, RefID: "ci:db_prod", Title: "prod mysql", Value: "address=10.0.0.8:3306", Version: "v1"}}
	metrics := Metrics{SourceCompare: CompareFirst}
	checks := EvaluateChecks(g, evidence, nil, metrics)
	if !ChecksPass(checks) {
		t.Fatalf("expected all checks to pass, got %+v", checks)
	}
	if FinalVerdict(checks, g.Verdict) != VerdictYes {
		t.Errorf("verdict = %q, want yes", FinalVerdict(checks, g.Verdict))
	}
	if c4 := checkByCode(checks, CheckC4); c4.Detail != "首次" {
		t.Errorf("C4 detail = %q", c4.Detail)
	}
}

func TestEvaluateChecksC1Fields(t *testing.T) {
	g := Generation{Category: "", CategoryDef: "定义", Draft: "", Verdict: "maybe",
		Evidence: []GenerationEvidence{{Type: "web", RefID: ""}}}
	checks := EvaluateChecks(g, nil, nil, Metrics{SourceCompare: CompareFirst})
	c1 := checkByCode(checks, CheckC1)
	if c1.Pass {
		t.Fatalf("C1 should fail: %+v", c1)
	}
	for _, want := range []string{"归类名为空", "草稿为空", "判定非法", "依据类型非法", "缺少 ref_id"} {
		if !strings.Contains(c1.Detail, want) {
			t.Errorf("C1 detail %q missing %q", c1.Detail, want)
		}
	}
	if got := FinalVerdict(checks, VerdictYes); got != VerdictUnknown {
		t.Errorf("failed check must force unknown, got %q", got)
	}
}

func TestEvaluateChecksC2MissingRef(t *testing.T) {
	g := Generation{Category: "c", CategoryDef: "d", Draft: "答", Verdict: VerdictNo}
	checks := EvaluateChecks(g, nil, []string{"cmdb:ci:ghost"}, Metrics{SourceCompare: CompareFirst})
	c2 := checkByCode(checks, CheckC2)
	if c2.Pass || !strings.Contains(c2.Detail, "cmdb:ci:ghost") {
		t.Fatalf("C2 = %+v", c2)
	}
}

func TestEvaluateChecksC3InventedValue(t *testing.T) {
	g := Generation{
		Category: "数据库连接地址", CategoryDef: "d",
		Evidence: []GenerationEvidence{{Type: EvidenceCMDB, RefID: "ci:db_prod"}},
		Draft:    "生产库地址是 10.0.0.9:3306。", Verdict: VerdictYes,
	}
	evidence := []Evidence{{Type: EvidenceCMDB, RefID: "ci:db_prod", Title: "prod mysql", Value: "address=10.0.0.8:3306"}}
	checks := EvaluateChecks(g, evidence, nil, Metrics{SourceCompare: CompareUnchanged})
	c3 := checkByCode(checks, CheckC3)
	if c3.Pass || !strings.Contains(c3.Detail, "10.0.0.9:3306") {
		t.Fatalf("C3 = %+v", c3)
	}
	if got := FinalVerdict(checks, VerdictYes); got != VerdictUnknown {
		t.Errorf("verdict = %q, want unknown", got)
	}
}

func TestEvaluateChecksC3NoEvidence(t *testing.T) {
	g := Generation{Category: "c", CategoryDef: "d", Draft: "IP 是 10.0.0.8", Verdict: VerdictNo}
	checks := EvaluateChecks(g, nil, nil, Metrics{SourceCompare: CompareFirst})
	c3 := checkByCode(checks, CheckC3)
	if c3.Pass {
		t.Fatalf("C3 should fail when no evidence backs the value: %+v", c3)
	}
	// A draft without concrete values passes C3 even with no evidence.
	g.Draft = "目前没有找到可靠依据，建议先去查 CMDB。"
	checks = EvaluateChecks(g, nil, nil, Metrics{SourceCompare: CompareFirst})
	if c3 := checkByCode(checks, CheckC3); !c3.Pass {
		t.Fatalf("C3 should pass without concrete values: %+v", c3)
	}
}

func TestEvaluateChecksC4Changed(t *testing.T) {
	g := Generation{Category: "c", CategoryDef: "d", Draft: "新值 10.0.0.9:3306", Verdict: VerdictNo,
		Evidence: []GenerationEvidence{{Type: EvidenceCMDB, RefID: "ci:db_prod"}}}
	evidence := []Evidence{{Type: EvidenceCMDB, RefID: "ci:db_prod", Value: "address=10.0.0.9:3306"}}
	metrics := Metrics{SourceCompare: CompareChanged, OldValue: "address=10.0.0.8:3306", NewValue: "address=10.0.0.9:3306"}
	checks := EvaluateChecks(g, evidence, nil, metrics)
	c4 := checkByCode(checks, CheckC4)
	if c4.Pass || !strings.Contains(c4.Detail, "依据已变") || !strings.Contains(c4.Detail, "10.0.0.8:3306") {
		t.Fatalf("C4 = %+v", c4)
	}
}

func TestEvaluateChecksC5YesNeedsEvidence(t *testing.T) {
	g := Generation{Category: "c", CategoryDef: "d", Draft: "我想是 42。", Verdict: VerdictYes}
	checks := EvaluateChecks(g, nil, nil, Metrics{SourceCompare: CompareFirst})
	c5 := checkByCode(checks, CheckC5)
	if c5.Pass {
		t.Fatalf("C5 should fail: %+v", c5)
	}
	// no / unknown without evidence is fine.
	g.Verdict = VerdictNo
	checks = EvaluateChecks(g, nil, nil, Metrics{SourceCompare: CompareFirst})
	if c5 := checkByCode(checks, CheckC5); !c5.Pass {
		t.Fatalf("C5 should pass for no: %+v", c5)
	}
}

func TestEvaluateChecksAlwaysFiveInOrder(t *testing.T) {
	checks := EvaluateChecks(Generation{Draft: "x", Verdict: VerdictUnknown}, nil, nil, Metrics{SourceCompare: CompareFirst})
	var codes []string
	for _, c := range checks {
		codes = append(codes, c.Code)
	}
	want := []string{"C1", "C2", "C3", "C4", "C5"}
	if !reflect.DeepEqual(codes, want) {
		t.Fatalf("codes = %v, want %v", codes, want)
	}
}
