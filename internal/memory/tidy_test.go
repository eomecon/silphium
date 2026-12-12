package memory

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/core"
)

// nearDuplicate builds one member of a cluster: the same sentence with a small
// variation, padded to a realistic length so the 200-rune threshold is about
// the threshold and not about the fixture.
func nearDuplicate(id, status, scope, typ, extra string, minutes int) core.Item {
	content := "发版前要跑一遍 make test，本地手动跑，" + extra +
		"，CI 上的结果不能代替这一步的手工确认和本地验证结论，" +
		"发布流程里默认保留这一步，不要因为流水线绿了就省略本地跑测试"
	return core.Item{
		ID: id, Status: status, Scope: scope, Type: typ, Content: content,
		CreatedAt: time.Now().Add(time.Duration(minutes) * time.Minute),
	}
}

func clusterIDs(clusters []Cluster) [][]string {
	out := make([][]string, 0, len(clusters))
	for _, cluster := range clusters {
		out = append(out, cluster.Ids())
	}
	return out
}

// TestClustersNeedsThreeAndTwoHundredRunes: the thresholds exist so tidy does
// not spend a model call merging two short notes into a shorter one.
func TestClustersNeedsThreeAndTwoHundredRunes(t *testing.T) {
	two := []core.Item{
		nearDuplicate("memory:a", "candidate", "person", "preference", "顺序别改", 0),
		nearDuplicate("memory:b", "candidate", "person", "preference", "顺序保持", 1),
	}
	if got := clusterIDs(Clusters(two)); len(got) != 0 {
		t.Fatalf("two members produced a cluster: %v", got)
	}

	three := append(two, nearDuplicate("memory:c", "candidate", "person", "preference", "顺序不改", 2))
	clusters := Clusters(three)
	if len(clusters) != 1 {
		t.Fatalf("three near-duplicates produced %d clusters", len(clusters))
	}
	if clusters[0].Runes() < MinClusterRunes {
		t.Fatalf("fixture is below the rune threshold: %d", clusters[0].Runes())
	}

	// Three members, but each one short: below the text threshold, no cluster.
	var short []core.Item
	for i, text := range []string{"发版前跑 make test 一", "发版前跑 make test 二", "发版前跑 make test 三"} {
		short = append(short, core.Item{
			ID: fmt.Sprintf("memory:s%d", i), Status: "candidate", Scope: "person",
			Type: "preference", Content: text, CreatedAt: time.Now(),
		})
	}
	if got := clusterIDs(Clusters(short)); len(got) != 0 {
		t.Fatalf("short cluster merged: %v", got)
	}
}

// TestClustersNeverCrossStatus is the design rule: a pending proposal and a row
// in force are different stages of a human decision, so one can never be the
// reason the other retires.
func TestClustersNeverCrossStatus(t *testing.T) {
	items := []core.Item{
		nearDuplicate("memory:c1", "candidate", "person", "preference", "顺序别改", 0),
		nearDuplicate("memory:c2", "candidate", "person", "preference", "顺序保持", 1),
		nearDuplicate("memory:a1", "adopted", "person", "preference", "顺序不改", 2),
	}
	if got := clusterIDs(Clusters(items)); len(got) != 0 {
		t.Fatalf("a mixed-status group clustered: %v", got)
	}

	// The same three, with two of them adopted, do cluster — as adopted.
	items[0].Status = "adopted"
	items[1].Status = "adopted"
	clusters := Clusters(items)
	if len(clusters) != 1 || clusters[0].Status != "adopted" || len(clusters[0].Items) != 3 {
		t.Fatalf("clusters = %+v", clusters)
	}
}

// TestClustersSkipRules: merging two rules loses the boundary between them, and
// a rule is the memory that must keep its own wording.
func TestClustersSkipRules(t *testing.T) {
	items := []core.Item{
		nearDuplicate("memory:r1", "adopted", "person", "rule", "顺序别改", 0),
		nearDuplicate("memory:r2", "adopted", "person", "rule", "顺序保持", 1),
		nearDuplicate("memory:r3", "adopted", "person", "rule", "顺序不改", 2),
	}
	if got := clusterIDs(Clusters(items)); len(got) != 0 {
		t.Fatalf("rules were clustered: %v", got)
	}
}

// TestClustersSkipPinned: a merge produces an unpinned candidate, so clustering
// a pinned row would drop it out of the always-on block without saying so.
func TestClustersSkipPinned(t *testing.T) {
	items := []core.Item{
		nearDuplicate("memory:p1", "adopted", "person", "preference", "顺序别改", 0),
		nearDuplicate("memory:p2", "adopted", "person", "preference", "顺序保持", 1),
		nearDuplicate("memory:p3", "adopted", "person", "preference", "顺序不改", 2),
	}
	items[0].Pinned = true
	if got := clusterIDs(Clusters(items)); len(got) != 0 {
		t.Fatalf("a pinned row was clustered: %v", got)
	}
}

// TestClustersSeparateScopeAndType: same words under different labels are
// different groups; tidy only rewrites within one.
func TestClustersSeparateScopeAndType(t *testing.T) {
	items := []core.Item{
		nearDuplicate("memory:p1", "candidate", "person", "preference", "顺序别改", 0),
		nearDuplicate("memory:p2", "candidate", "person", "preference", "顺序保持", 1),
		nearDuplicate("memory:x1", "candidate", "project", "decision", "顺序不改", 2),
	}
	if got := clusterIDs(Clusters(items)); len(got) != 0 {
		t.Fatalf("cross-scope group clustered: %v", got)
	}
}

// TestClustersFollowRestatementChains: A~B and B~C but not A~C is one cluster,
// because the rewrite has to see the whole chain to cover it.
func TestClustersFollowRestatementChains(t *testing.T) {
	base := "所有中文文档统一使用中文标点，包括 README、代码注释和提交说明里的文字，不要混用英文标点，评审材料同样适用，这条约定长期有效"
	mid := base + "，评审文档里也不要混用英文标点，提交信息同样如此，需要逐条检查"
	last := "所有中文文档统一使用中文标点，包括 README、代码注释和提交说明，评审材料也一样，不要混用英文标点，这条约定长期有效，提交信息同样如此"
	items := []core.Item{
		{ID: "memory:a", Status: "adopted", Scope: "person", Type: "preference", Content: base, CreatedAt: time.Now()},
		{ID: "memory:b", Status: "adopted", Scope: "person", Type: "preference", Content: mid, CreatedAt: time.Now().Add(time.Minute)},
		{ID: "memory:c", Status: "adopted", Scope: "person", Type: "preference", Content: last, CreatedAt: time.Now().Add(2 * time.Minute)},
	}
	if !Similar(base, mid) || !Similar(mid, last) {
		t.Fatalf("fixture is not a restatement chain: a~b=%v b~c=%v", Similar(base, mid), Similar(mid, last))
	}
	clusters := Clusters(items)
	if len(clusters) != 1 || len(clusters[0].Items) != 3 {
		t.Fatalf("chain did not form one cluster: %+v", clusterIDs(clusters))
	}
	// Members come out oldest first, which is the order the side-by-side shows.
	if ids := clusters[0].Ids(); ids[0] != "memory:a" || ids[2] != "memory:c" {
		t.Fatalf("member order = %v", ids)
	}
}

// TestMergeSources reads the provenance tags back.
func TestMergeSources(t *testing.T) {
	tags := mergeTags([]string{"memory:a", "memory:b"})
	if got := MergeSources(tags); len(got) != 2 || got[0] != "memory:a" || got[1] != "memory:b" {
		t.Fatalf("MergeSources = %v", got)
	}
	if got := MergeSources(tags); strings.Join(got, ",") != "memory:a,memory:b" {
		t.Fatalf("MergeSources = %v", got)
	}
}
