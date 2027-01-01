package cmdb

import (
	"reflect"
	"strings"
	"testing"
)

func target(key, kind string) TargetInfo {
	return TargetInfo{
		Key: key, Kind: kind, Name: "Name " + key, Project: "prod", Env: "prod",
		Address: "10.0.0.1", Port: 22, Engine: "postgres", Database: "app", KubeContext: "ctx", Enabled: true,
	}
}

func TestProposeSeedMapping(t *testing.T) {
	targets := []TargetInfo{
		target("web-01", "ssh"),
		target("pg-main", "db"),
		target("prod-cluster", "k8s"),
		target("weird", "serial"),
	}
	proposals, skipped := proposeSeed(targets)
	if len(proposals) != 3 {
		t.Fatalf("want 3 proposals, got %d", len(proposals))
	}
	// proposals follow the sorted target key order: pg-main, prod-cluster, web-01.
	want := []struct {
		key, typ string
		attrs    map[string]any
	}{
		{"db:pg-main", TypeDatabase, map[string]any{"engine": "postgres", "database": "app", "address": "10.0.0.1", "port": 22}},
		{"k8s:prod-cluster", TypeKubeCluster, map[string]any{"kube_context": "ctx"}},
		{"host:web-01", TypeHost, map[string]any{"address": "10.0.0.1", "port": 22}},
	}
	for i, w := range want {
		p := proposals[i]
		if p.CIKey != w.key || p.CIType != w.typ {
			t.Errorf("proposal %d = %s/%s, want %s/%s", i, p.CIKey, p.CIType, w.key, w.typ)
		}
		if !reflect.DeepEqual(p.CI.Attrs, w.attrs) {
			t.Errorf("proposal %d attrs = %v, want %v", i, p.CI.Attrs, w.attrs)
		}
		if p.CI.Source != SourceImported || p.CI.Project != "prod" || p.CI.Env != "prod" || p.CI.Name != "Name "+p.Target.Key {
			t.Errorf("proposal %d CI fields = %+v", i, p.CI)
		}
		if p.CI.Rev != 1 || p.CI.Status != StatusActive {
			t.Errorf("proposal %d rev/status = %d/%s", i, p.CI.Rev, p.CI.Status)
		}
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0], "unknown target kind") || !strings.Contains(skipped[0], "weird") {
		t.Errorf("skipped = %v, want weird: unknown target kind", skipped)
	}
}

func TestProposeSeedOmitsZeroValues(t *testing.T) {
	ssh := TargetInfo{Key: "h1", Kind: "ssh"}
	proposals, _ := proposeSeed([]TargetInfo{ssh})
	if len(proposals) != 1 {
		t.Fatalf("want 1 proposal, got %d", len(proposals))
	}
	if len(proposals[0].CI.Attrs) != 0 {
		t.Errorf("zero address/port should be omitted, got %v", proposals[0].CI.Attrs)
	}
	if proposals[0].CI.Name != "h1" {
		t.Errorf("empty target name should fall back to target key, got %q", proposals[0].CI.Name)
	}
}

func TestProposeSeedKeyTooLong(t *testing.T) {
	long := strings.Repeat("a", 60) // "host:" + 60 = 65 > 64
	proposals, skipped := proposeSeed([]TargetInfo{{Key: long, Kind: "ssh"}})
	if len(proposals) != 0 {
		t.Fatalf("expected no proposals for over-long key, got %d", len(proposals))
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0], "derived key too long") {
		t.Errorf("skipped = %v, want derived key too long", skipped)
	}
	// exactly 64 is fine: "host:" (5) + 59
	ok := strings.Repeat("a", 59)
	proposals, _ = proposeSeed([]TargetInfo{{Key: ok, Kind: "ssh"}})
	if len(proposals) != 1 || len(proposals[0].CIKey) != 64 {
		t.Errorf("64-char derived key should be accepted: %+v", proposals)
	}
}

func TestProposeSeedStableOrder(t *testing.T) {
	a := []TargetInfo{target("b", "ssh"), target("a", "ssh"), target("c", "db")}
	b := []TargetInfo{target("c", "db"), target("a", "ssh"), target("b", "ssh")}
	pa, _ := proposeSeed(a)
	pb, _ := proposeSeed(b)
	if len(pa) != len(pb) {
		t.Fatalf("lengths differ")
	}
	for i := range pa {
		if pa[i].CIKey != pb[i].CIKey {
			t.Errorf("order not stable: %s vs %s", pa[i].CIKey, pb[i].CIKey)
		}
	}
	if pa[0].CIKey != "host:a" || pa[1].CIKey != "host:b" || pa[2].CIKey != "db:c" {
		t.Errorf("unexpected order: %s, %s, %s", pa[0].CIKey, pa[1].CIKey, pa[2].CIKey)
	}
}

func TestProposeSeedSkipsCMDBDerivedTargets(t *testing.T) {
	derived := target("db:orders-prod", "db")
	derived.Labels = map[string]string{"cmdb_derived": "1"}
	manual := target("pg-main", "db")
	proposals, skipped := proposeSeed([]TargetInfo{derived, manual})
	if len(proposals) != 1 || proposals[0].CIKey != "db:pg-main" {
		t.Fatalf("proposals = %+v, want only manual db:pg-main", proposals)
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0], "db:orders-prod") || !strings.Contains(skipped[0], "derived from cmdb") {
		t.Fatalf("skipped = %v, want db:orders-prod: derived from cmdb", skipped)
	}
}
