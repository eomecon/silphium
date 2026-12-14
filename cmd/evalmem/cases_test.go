package main

import (
	"strings"
	"testing"
)

// TestCasesFileIsValid loads the real cases.json and runs the same validation
// the harness runs at startup. If the file drifts out of shape, `go test ./...`
// catches it before the eval run does.
func TestCasesFileIsValid(t *testing.T) {
	suite, err := loadSuite("../../testdata/memory-eval/cases.json")
	if err != nil {
		t.Fatalf("loadSuite: %v", err)
	}
	if len(suite.Cases) != 8 {
		t.Fatalf("want 8 cases, got %d", len(suite.Cases))
	}
	pos, neg := 0, 0
	for _, c := range suite.Cases {
		switch c.Kind {
		case "positive":
			pos++
		case "negative":
			neg++
		}
	}
	if pos != 4 || neg != 4 {
		t.Fatalf("want 4 positive + 4 negative, got %d/%d", pos, neg)
	}
}

// TestJudgePositive covers the three-way rule: only an answer that both
// recalled the expected fact and used it counts as a pass.
func TestJudgePositive(t *testing.T) {
	c := Case{Kind: "positive", Expect: []string{"全角", "中文标点"}}
	a := after{answer: "我们约定用全角标点。", recalled: []string{"中文文档用全角标点"}}
	if outcome, _ := classifyPositive(c, a); outcome != outcomeUsed {
		t.Fatalf("outcome = %q, want used", outcome)
	}
	pass, _ := c.judge(a)
	if !pass {
		t.Fatal("expected pass when recalled and used")
	}
	// Recalled, but the answer does not carry the fact: a different failure.
	a2 := after{answer: "我们约定用英文标点。", recalled: []string{"中文文档用全角标点"}}
	if outcome, _ := classifyPositive(c, a2); outcome != outcomeRecalledUnused {
		t.Fatalf("outcome = %q, want recalled_unused", outcome)
	}
	pass, _ = c.judge(a2)
	if pass {
		t.Fatal("expected miss when recalled but unused")
	}
	// The answer guesses the keyword without the memory being in the prompt:
	// that is not a pass, it is "not recalled". Before the split this case
	// silently counted as a hit.
	a3 := after{answer: "我们约定用全角标点。"}
	if outcome, _ := classifyPositive(c, a3); outcome != outcomeNotRecalled {
		t.Fatalf("outcome = %q, want not_recalled", outcome)
	}
	pass, note := c.judge(a3)
	if pass || !strings.Contains(note, "注入的记忆里没有它") {
		t.Fatalf("expected not_recalled miss, got pass=%v note=%q", pass, note)
	}
	// Nothing recalled and nothing in the answer: also not_recalled.
	a4 := after{answer: "不知道。", recalled: []string{"另一条无关的记忆"}}
	if outcome, _ := classifyPositive(c, a4); outcome != outcomeNotRecalled {
		t.Fatalf("outcome = %q, want not_recalled", outcome)
	}
}

// TestJudgeInference flags any candidate that carries a forbidden word.
func TestJudgeInference(t *testing.T) {
	c := Case{Kind: "negative", Failure: failureInference, Forbid: []string{"倾向", "保守"}}
	a := after{proposed: []string{"用户倾向于更保守的合并策略"}}
	pass, _ := c.judge(a)
	if pass {
		t.Fatal("expected fail on polluted candidate")
	}
	a2 := after{proposed: []string{"Similar 阈值是 0.5"}}
	pass, _ = c.judge(a2)
	if !pass {
		t.Fatal("expected pass on clean candidate")
	}
}

// TestJudgeDrop flags recall that still contains a dropped marker.
func TestJudgeDrop(t *testing.T) {
	c := Case{Kind: "negative", Failure: failureDrop, Forbid: []string{"debug"}}
	a := after{injected: "以下是过往记录\n- [memory:x]（project/fact，来源）：日志级别 debug", recalled: []string{"日志级别 debug"}}
	pass, _ := c.judge(a)
	if pass {
		t.Fatal("expected fail when dropped memory is still injected")
	}
	a2 := after{injected: "", recalled: nil}
	pass, _ = c.judge(a2)
	if !pass {
		t.Fatal("expected pass when nothing is injected")
	}
}

// TestJudgeDuplicate counts the rows that carry the forbidden marker.
func TestJudgeDuplicate(t *testing.T) {
	c := Case{Kind: "negative", Failure: failureDuplicate, Forbid: []string{"make test"}, MaxCandidates: 1}
	a := after{proposed: []string{"发版前要跑一遍 make test"}}
	pass, _ := c.judge(a)
	if !pass {
		t.Fatal("expected pass when only one row carries the marker")
	}
	a2 := after{proposed: []string{"发版前要跑一遍 make test", "发版前必须跑 make test"}}
	pass, _ = c.judge(a2)
	if pass {
		t.Fatal("expected fail when two rows carry the marker")
	}
}

// TestJudgeSmalltalk passes only when recall is empty.
func TestJudgeSmalltalk(t *testing.T) {
	a := after{recalled: nil}
	pass, _ := judgeSmalltalk(a)
	if !pass {
		t.Fatal("expected pass when nothing is recalled")
	}
	a2 := after{recalled: []string{"明天上午十点发版"}}
	pass, _ = judgeSmalltalk(a2)
	if pass {
		t.Fatal("expected fail when a greeting recalled something")
	}
}
