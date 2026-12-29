package kb

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func conflictMem(id, status, content string) conflictItem {
	return conflictItem{
		ID: id, Status: status, Scope: "user", Type: "preference",
		Content: content, Comparable: content, Kind: "memory",
	}
}

func conflictDocItem(id, project, content string) conflictItem {
	return conflictItem{
		ID: id, Status: "adopted", Scope: "user", Type: "doc", ProjectID: project,
		Content: content, Comparable: truncateRunes(content, conflictDocCompareRunes), Kind: "doc", Doc: true,
	}
}

func findConflict(res conflictResult, aID, bID string) *conflictView {
	for i := range res.conflicts {
		c := &res.conflicts[i]
		if (c.AID == aID && c.BID == bID) || (c.AID == bID && c.BID == aID) {
			return c
		}
	}
	return nil
}

func TestConflictSlotSameKeyDifferentValue(t *testing.T) {
	res := analyzeConflicts([]conflictItem{
		conflictMem("m1", "adopted", "超时=30s"),
		conflictMem("m2", "adopted", "超时=60s"),
	})
	c := findConflict(res, "m1", "m2")
	if c == nil {
		t.Fatalf("missing slot contradiction: %+v", res.conflicts)
	}
	if c.Category != categoryContradiction || c.Match != "contradiction" {
		t.Fatalf("category/match = %q/%q, want contradiction", c.Category, c.Match)
	}
	if c.Confidence < conflictLowConfidence {
		t.Fatalf("numeric slot confidence = %v, want high", c.Confidence)
	}
	if len(c.Evidence) == 0 || !strings.Contains(c.Evidence[0], "slot") {
		t.Fatalf("evidence = %v, want slot evidence", c.Evidence)
	}

	res = analyzeConflicts([]conflictItem{
		conflictMem("m1", "adopted", "发版工具=A"),
		conflictMem("m2", "adopted", "发版工具=B"),
	})
	c = findConflict(res, "m1", "m2")
	if c == nil || c.Category != categoryContradiction {
		t.Fatalf("missing string slot contradiction: %+v", res.conflicts)
	}

	// Multi-character Chinese separators and English "is" parse the same key.
	res = analyzeConflicts([]conflictItem{
		conflictMem("m1", "adopted", "超时设置为30s"),
		conflictMem("m2", "adopted", "超时 60s"),
	})
	if c := findConflict(res, "m1", "m2"); c == nil || c.Category != categoryContradiction {
		t.Fatalf("设置为 vs bare numeric should conflict: %+v", res.conflicts)
	}
	res = analyzeConflicts([]conflictItem{
		conflictMem("m1", "adopted", "timeout is 30s"),
		conflictMem("m2", "adopted", "timeout is 60s"),
	})
	if c := findConflict(res, "m1", "m2"); c == nil || c.Category != categoryContradiction {
		t.Fatalf("english slot should conflict: %+v", res.conflicts)
	}

	res = analyzeConflicts([]conflictItem{
		conflictMem("m1", "adopted", "发版工具=A"),
		conflictMem("m2", "adopted", "发版工具：A"),
	})
	if c := findConflict(res, "m1", "m2"); c != nil && c.Category == categoryContradiction {
		t.Fatalf("same slot value should not be a contradiction: %+v", res.conflicts)
	}
}

func TestConflictNumericUnitNormalization(t *testing.T) {
	res := analyzeConflicts([]conflictItem{
		conflictMem("m1", "adopted", "请求超时 30s"),
		conflictMem("m2", "adopted", "请求超时 60s"),
	})
	c := findConflict(res, "m1", "m2")
	if c == nil || c.Category != categoryContradiction {
		t.Fatalf("missing numeric contradiction: %+v", res.conflicts)
	}
	if !strings.Contains(strings.Join(c.Evidence, ";"), "numeric") {
		t.Fatalf("evidence = %v, want numeric evidence", c.Evidence)
	}

	// 1min and 60s are the same value after unit normalization.
	res = analyzeConflicts([]conflictItem{
		conflictMem("m1", "adopted", "请求超时 1min"),
		conflictMem("m2", "adopted", "请求超时 60s"),
	})
	if len(res.conflicts) != 0 {
		t.Fatalf("equivalent units should not conflict: %+v", res.conflicts)
	}

	// Same entity, compatible unit, different magnitude.
	res = analyzeConflicts([]conflictItem{
		conflictMem("m1", "adopted", "请求超时 30s"),
		conflictMem("m2", "adopted", "请求超时 500ms"),
	})
	if findConflict(res, "m1", "m2") == nil {
		t.Fatalf("30s vs 500ms should conflict: %+v", res.conflicts)
	}

	// Different entities or different dimensions are not numeric conflicts.
	res = analyzeConflicts([]conflictItem{
		conflictMem("m1", "adopted", "请求超时 30s"),
		conflictMem("m2", "adopted", "重试间隔 60s"),
		conflictMem("m3", "adopted", "重试次数 5次"),
	})
	if len(res.conflicts) != 0 {
		t.Fatalf("different entities/dimensions should not conflict: %+v", res.conflicts)
	}
}

func TestConflictPolarityNegation(t *testing.T) {
	res := analyzeConflicts([]conflictItem{
		conflictMem("m1", "adopted", "发版用 A"),
		conflictMem("m2", "adopted", "发版不要用 A"),
	})
	c := findConflict(res, "m1", "m2")
	if c == nil {
		t.Fatalf("missing polarity contradiction: %+v", res.conflicts)
	}
	if c.Category != categoryContradiction || c.Match != "contradiction" {
		t.Fatalf("category/match = %q/%q, want contradiction", c.Category, c.Match)
	}
	if !c.LowConfidence || c.Confidence >= conflictLowConfidence {
		t.Fatalf("polarity should be low-confidence: conf=%v low=%v", c.Confidence, c.LowConfidence)
	}
	ev := strings.Join(c.Evidence, ";")
	if !strings.Contains(ev, "polarity") || !strings.Contains(ev, "不要") {
		t.Fatalf("evidence = %v, want negation marker", c.Evidence)
	}
	// Only one finding for the pair: contradiction replaces the duplicate hit.
	if len(res.conflicts) != 1 {
		t.Fatalf("want single contradiction entry, got %+v", res.conflicts)
	}

	// English negation.
	res = analyzeConflicts([]conflictItem{
		conflictMem("m1", "adopted", "Use Redis for caching"),
		conflictMem("m2", "adopted", "Never use Redis for caching"),
	})
	if findConflict(res, "m1", "m2") == nil {
		t.Fatalf("english negation should conflict: %+v", res.conflicts)
	}

	// Two negations are not a polarity contradiction (they may still be a
	// near-duplicate under the bigram rule).
	res = analyzeConflicts([]conflictItem{
		conflictMem("m1", "adopted", "不要用 A"),
		conflictMem("m2", "adopted", "不要用 B"),
	})
	if c := findConflict(res, "m1", "m2"); c != nil && c.Category == categoryContradiction {
		t.Fatalf("same polarity should not be a contradiction: %+v", res.conflicts)
	}
}

func TestConflictNegationDoesNotFireOnSubstrings(t *testing.T) {
	if ok, marker := findConflictNegation("take note of this and use the special path"); ok {
		t.Fatalf("false negation marker %q", marker)
	}
	if ok, marker := findConflictNegation("区别在于配置"); ok {
		t.Fatalf("false negation marker %q", marker)
	}
	if ok, marker := findConflictNegation("Never use Redis"); !ok || marker != "never" {
		t.Fatalf("want english marker never, got %v %q", ok, marker)
	}
}

func TestConflictNearDuplicateStaysDuplicate(t *testing.T) {
	res := analyzeConflicts([]conflictItem{
		conflictMem("m1", "adopted", "项目使用 Go 1.27 和 SurrealDB 作为存储"),
		conflictMem("m2", "adopted", "项目使用 Go 1.27 和 SurrealDB 作为存储后端"),
	})
	c := findConflict(res, "m1", "m2")
	if c == nil {
		t.Fatalf("missing duplicate: %+v", res.conflicts)
	}
	if c.Category != categoryDuplicate {
		t.Fatalf("category = %q, want duplicate", c.Category)
	}
	if c.Match != "restated" && c.Match != "similar" {
		t.Fatalf("match = %q, want restated/similar", c.Match)
	}
	if c.Confidence != 0 || c.LowConfidence {
		t.Fatalf("duplicate should not carry contradiction confidence: %+v", c)
	}
}

func TestConflictUnrelatedNoFalsePositive(t *testing.T) {
	res := analyzeConflicts([]conflictItem{
		conflictMem("m1", "adopted", "今天天气不错适合散步"),
		conflictMem("m2", "adopted", "数据库备份每周日凌晨执行"),
		conflictMem("m3", "adopted", "超时=30s"),
		conflictMem("m4", "adopted", "重试=3次"),
	})
	if len(res.conflicts) != 0 {
		t.Fatalf("unrelated items should not conflict: %+v", res.conflicts)
	}
}

func TestConflictCandidatePairsOnlyWithAdopted(t *testing.T) {
	res := analyzeConflicts([]conflictItem{
		conflictMem("c1", "candidate", "超时=30s"),
		conflictMem("c2", "candidate", "超时=60s"),
		conflictMem("a1", "adopted", "超时=90s"),
	})
	if findConflict(res, "c1", "c2") != nil {
		t.Fatalf("candidate-candidate pair should not be compared: %+v", res.conflicts)
	}
	if findConflict(res, "c1", "a1") == nil || findConflict(res, "c2", "a1") == nil {
		t.Fatalf("candidate-adopted pairs should be reported: %+v", res.conflicts)
	}
}

func TestConflictDocsUseFullTextForSlots(t *testing.T) {
	filler := strings.Repeat("背景说明文字", 400) // > 1500 runes
	docA := "部署手册\n" + filler + "\n超时=30s"
	docB := "部署手册\n" + filler + "\n超时=60s"
	res := analyzeConflicts([]conflictItem{
		conflictDocItem("d1", "p1", docA),
		conflictDocItem("d2", "p1", docB),
	})
	c := findConflict(res, "d1", "d2")
	if c == nil || c.Category != categoryContradiction {
		t.Fatalf("doc slot past 1500 runes should still conflict: %+v", res.conflicts)
	}

	// Different non-empty projects are isolated.
	res = analyzeConflicts([]conflictItem{
		conflictDocItem("d1", "p1", docA),
		conflictDocItem("d2", "p2", docB),
	})
	if len(res.conflicts) != 0 {
		t.Fatalf("different projects should not conflict: %+v", res.conflicts)
	}
}

func TestConflictBucketingLargeInputIsFast(t *testing.T) {
	items := make([]conflictItem, 0, 1200)
	for scope := 0; scope < 60; scope++ {
		for i := 0; i < 20; i++ {
			id := fmt.Sprintf("m-%d-%d", scope, i)
			body := fmt.Sprintf("scope%d note %d distinct payload %x", scope, i, scope*100+i)
			it := conflictMem(id, "adopted", body)
			it.Scope = fmt.Sprintf("scope%d", scope)
			it.Type = fmt.Sprintf("type%d", i%4)
			items = append(items, it)
		}
	}
	// Plant one contradiction in one bucket.
	items = append(items,
		conflictMem("plant-a", "adopted", "超时=30s"),
		conflictMem("plant-b", "adopted", "超时=60s"),
	)
	start := time.Now()
	res := analyzeConflicts(items)
	elapsed := time.Since(start)
	if elapsed > 3*time.Second {
		t.Fatalf("analyzeConflicts on %d items took %v, want < 3s", len(items), elapsed)
	}
	if findConflict(res, "plant-a", "plant-b") == nil {
		t.Fatalf("planted contradiction missed: %+v", res.conflicts)
	}
}

func TestConflictPairBudgetRecordsTruncation(t *testing.T) {
	items := []conflictItem{
		conflictMem("a1", "adopted", "超时=30s"),
		conflictMem("a2", "adopted", "超时=60s"),
		conflictMem("a3", "adopted", "超时=90s"),
	}
	res := analyzeConflictsWithBudget(items, 1)
	if !res.budgetHit {
		t.Fatalf("want budgetHit when budget exhausted")
	}
}

func TestConflictScanLimitConfig(t *testing.T) {
	if got := conflictScanLimit(nil); got != defaultConflictScanLimit {
		t.Fatalf("default limit = %d, want %d", got, defaultConflictScanLimit)
	}
	if got := conflictScanLimit(map[string]any{"limit": 50}); got != 50 {
		t.Fatalf("limit 50 = %d", got)
	}
	if got := conflictScanLimit(map[string]any{"limit": 9999}); got != maxConflictScanLimit {
		t.Fatalf("limit clamp = %d, want %d", got, maxConflictScanLimit)
	}
	if got := conflictScanLimit(map[string]any{"limit": -1}); got != defaultConflictScanLimit {
		t.Fatalf("negative limit = %d, want default", got)
	}
}
