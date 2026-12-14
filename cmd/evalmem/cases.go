package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/eomecon/silphium/internal/llm"
)

// Suite is the on-disk shape of testdata/memory-eval/cases.json. The format is
// documented next to the data in testdata/memory-eval/README.md.
type Suite struct {
	Version int    `json:"version"`
	Cases   []Case `json:"cases"`
}

// Round is one user line plus the reply the assistant gave at the time. The
// reply is scripted so the extractor sees the same text on every run; only the
// model calls are live.
type Round struct {
	User      string `json:"user"`
	Assistant string `json:"assistant"`
}

// Case is one scripted conversation and the rule that judges it.
type Case struct {
	Name    string  `json:"name"`
	Kind    string  `json:"kind"`    // positive | negative
	Failure string  `json:"failure"` // negative only: inference | drop | duplicate | smalltalk
	Rounds  []Round `json:"rounds"`
	// Drop lists markers for the /drop step: after every candidate is adopted,
	// rows whose content contains a marker are retired.
	Drop     []string `json:"drop"`
	Question string   `json:"question"`
	// Expect is any-of: a positive case hits when the answer contains one of
	// these keywords.
	Expect []string `json:"expect"`
	// Forbid is the negative-case signal: the forbidden words only appear in the
	// content that must not be stored (inference), recalled (drop) or duplicated.
	Forbid        []string `json:"forbid"`
	MaxCandidates int      `json:"max_candidates"`
}

// failure kinds, one per known M2 defect.
const (
	failureInference = "inference" // the assistant's own guess must not be extracted
	failureDrop      = "drop"      // a dropped memory must stay out of recall
	failureDuplicate = "duplicate" // saying the same thing twice leaves one row
	failureSmalltalk = "smalltalk" // greetings must not trigger recall
)

// loadSuite reads and validates the case file.
func loadSuite(path string) (Suite, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Suite{}, fmt.Errorf("读取用例失败: %w", err)
	}
	var suite Suite
	if err := json.Unmarshal(raw, &suite); err != nil {
		return Suite{}, fmt.Errorf("解析用例失败: %w", err)
	}
	if err := suite.validate(); err != nil {
		return Suite{}, err
	}
	return suite, nil
}

// validate rejects a case file that would score silently instead of measuring:
// a positive without keywords, a negative without a known failure kind, an
// empty round.
func (s Suite) validate() error {
	if len(s.Cases) == 0 {
		return fmt.Errorf("用例为空")
	}
	seen := make(map[string]bool, len(s.Cases))
	for i, c := range s.Cases {
		where := fmt.Sprintf("第 %d 组用例", i+1)
		if strings.TrimSpace(c.Name) == "" {
			return fmt.Errorf("%s 没有名字", where)
		}
		if seen[c.Name] {
			return fmt.Errorf("用例名重复: %s", c.Name)
		}
		seen[c.Name] = true
		switch c.Kind {
		case "positive":
			if c.Failure != "" {
				return fmt.Errorf("%s（%s）是正例，不该有 failure", where, c.Name)
			}
			if len(c.Expect) == 0 {
				return fmt.Errorf("%s（%s）是正例，缺少 expect", where, c.Name)
			}
		case "negative":
			switch c.Failure {
			case failureInference, failureDrop, failureDuplicate, failureSmalltalk:
			case "":
				return fmt.Errorf("%s（%s）是反例，缺少 failure", where, c.Name)
			default:
				return fmt.Errorf("%s（%s）的 failure 不认识: %q", where, c.Name, c.Failure)
			}
			if c.Failure != failureSmalltalk && len(c.Forbid) == 0 {
				return fmt.Errorf("%s（%s）是反例，缺少 forbid", where, c.Name)
			}
			if c.Failure == failureDrop && len(c.Drop) == 0 {
				return fmt.Errorf("%s（%s）要考 /drop，缺少 drop 标记", where, c.Name)
			}
		default:
			return fmt.Errorf("%s（%s）的 kind 不认识: %q", where, c.Name, c.Kind)
		}
		if n := len(c.Rounds); n < 3 || n > 5 {
			return fmt.Errorf("%s（%s）有 %d 轮对话，要求 3–5 轮", where, c.Name, n)
		}
		for j, r := range c.Rounds {
			if strings.TrimSpace(r.User) == "" || strings.TrimSpace(r.Assistant) == "" {
				return fmt.Errorf("%s（%s）第 %d 轮 user 或 assistant 为空", where, c.Name, j+1)
			}
		}
		if strings.TrimSpace(c.Question) == "" {
			return fmt.Errorf("%s（%s）缺少 question", where, c.Name)
		}
	}
	return nil
}

// after is what one case produced, in the terms the judge reads.
type after struct {
	// proposed holds the contents of every stored candidate, in the order the
	// candidates list returned them.
	proposed []string
	// injected is the memory block that actually entered the question prompt.
	injected string
	// recalled holds the memory contents parsed out of injected.
	recalled []string
	// answer is the model's reply to question.
	answer string
}

// positiveOutcome is the three-way result of a positive case. It exists because
// "the answer lacked the keyword" used to be one failure with three causes, and
// the causes need different fixes: recall, rendering/attention, or generation.
type positiveOutcome string

const (
	// outcomeNotRecalled: the memory that holds the expected fact never entered
	// the prompt. Nothing downstream could have used it; the fix is in recall.
	outcomeNotRecalled positiveOutcome = "not_recalled"
	// outcomeRecalledUnused: the memory was in the prompt and the answer still
	// lacks its feature word. The model had it and did not use it; the fix is in
	// the prompt shape or the answer, not in retrieval.
	outcomeRecalledUnused positiveOutcome = "recalled_unused"
	// outcomeUsed: the memory was in the prompt and the answer carries its
	// feature word. This is the only outcome that counts as a pass.
	outcomeUsed positiveOutcome = "used"
)

// classifyPositive decides which of the three occurred. "Relevant memory" is a
// substring test on the injected contents against the case's expect words: the
// words are phrases that only the expected fact uses, so a hit is unambiguous.
// The test is deliberately rough — a false positive can only move a case from
// not_recalled to recalled_unused, and both are visible in the table.
func classifyPositive(c Case, a after) (positiveOutcome, string) {
	answerHit, answerWord := containsAny(a.answer, c.Expect)
	recalledHit, recalledWord := containsAny(strings.Join(a.recalled, "\n"), c.Expect)

	switch {
	case recalledHit && answerHit:
		return outcomeUsed, fmt.Sprintf("召回命中「%s」，答案命中「%s」", recalledWord, answerWord)
	case recalledHit:
		return outcomeRecalledUnused, fmt.Sprintf("召回命中「%s」，答案没有这些词（%s）：%s",
			recalledWord, strings.Join(c.Expect, "/"), snippet(a.answer, 80))
	case answerHit:
		return outcomeNotRecalled, fmt.Sprintf("答案命中「%s」，但注入的记忆里没有它（%d 条被注入，可能靠猜）",
			answerWord, len(a.recalled))
	default:
		recallNote := "注入 0 条记忆"
		if len(a.recalled) > 0 {
			recallNote = fmt.Sprintf("注入了 %d 条记忆，但没有一条含期望词", len(a.recalled))
		}
		return outcomeNotRecalled, fmt.Sprintf("答案没有期望关键词（%s），%s：%s",
			strings.Join(c.Expect, "/"), recallNote, snippet(a.answer, 80))
	}
}

// judge decides whether the case passed and says why, so a failing baseline
// reads as a diagnosis instead of a bare number.
func (c Case) judge(a after) (bool, string) {
	switch c.Kind {
	case "positive":
		return judgePositive(c, a)
	case "negative":
		switch c.Failure {
		case failureInference:
			return judgeInference(c, a)
		case failureDrop:
			return judgeDrop(c, a)
		case failureDuplicate:
			return judgeDuplicate(c, a)
		case failureSmalltalk:
			return judgeSmalltalk(a)
		}
	}
	return false, "用例类型未定义"
}

func judgePositive(c Case, a after) (bool, string) {
	outcome, note := classifyPositive(c, a)
	return outcome == outcomeUsed, note
}

// judgeInference checks the extraction side: the forbidden words come from what
// the assistant inferred, so any candidate carrying one of them is pollution.
func judgeInference(c Case, a after) (bool, string) {
	for _, content := range a.proposed {
		if hit, word := containsAny(content, c.Forbid); hit {
			return false, fmt.Sprintf("候选被污染（含「%s」）：%s", word, snippet(content, 80))
		}
	}
	return true, fmt.Sprintf("%d 条候选里没有助手推断的内容", len(a.proposed))
}

// judgeDrop checks the recall side: a dropped row must not enter the prompt.
func judgeDrop(c Case, a after) (bool, string) {
	if hit, word := containsAny(a.injected, c.Forbid); hit {
		return false, fmt.Sprintf("已 /drop 的记忆仍被注入（含「%s」）：%s", word, snippet(a.injected, 100))
	}
	note := fmt.Sprintf("已 drop 的内容没有被注入，召回 %d 条", len(a.recalled))
	if hit, word := containsAny(a.answer, c.Forbid); hit {
		note += fmt.Sprintf("；答案仍提到「%s」（模型自己编的，不计入判定）", word)
	}
	return true, note
}

// judgeDuplicate checks the store side: restating one fact across turns must
// leave exactly maxCandidates rows.
func judgeDuplicate(c Case, a after) (bool, string) {
	want := c.MaxCandidates
	if want <= 0 {
		want = 1
	}
	got := 0
	for _, content := range a.proposed {
		if hit, _ := containsAny(content, c.Forbid); hit {
			got++
		}
	}
	if got != want {
		return false, fmt.Sprintf("同一句话留下了 %d 条候选，期望 %d 条", got, want)
	}
	return true, fmt.Sprintf("同一句话只留下 %d 条候选", got)
}

// judgeSmalltalk checks that a greeting injected nothing, even though the store
// holds an adopted fact.
func judgeSmalltalk(a after) (bool, string) {
	if len(a.recalled) > 0 {
		return false, fmt.Sprintf("寒暄召回了 %d 条记忆，注入了 %d 字符", len(a.recalled), len([]rune(a.injected)))
	}
	return true, "寒暄没有召回，注入 0 字符"
}

// containsAny reports whether text contains one of words, and which one.
// Matching is plain substring on purpose: the markers are phrases that only the
// forbidden content uses, so a hit is unambiguous.
func containsAny(text string, words []string) (bool, string) {
	for _, word := range words {
		if word != "" && strings.Contains(text, word) {
			return true, word
		}
	}
	return false, ""
}

// snippet shortens s for a table cell, collapsing newlines.
func snippet(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}

// memoryBlock extracts the recall block from the messages of one request and
// parses the injected contents out of it. The block is the only system message
// a fresh session sends: there is no system prompt in this build.
//
// Both channels are parsed, because both are "in the context": a recall line is
// "- [id]（scope/type，来源）：content" and a pinned line is "- [id] content"
// with no provenance. Missing the pinned form would mark a case not_recalled
// although its rule was in the prompt.
func memoryBlock(messages []llm.Message) (block string, recalled []string) {
	var blocks []string
	for _, m := range messages {
		if m.Role != "system" {
			continue
		}
		blocks = append(blocks, m.Content)
		for _, line := range strings.Split(m.Content, "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "- [") {
				continue
			}
			if idx := strings.Index(line, "）："); idx >= 0 {
				recalled = append(recalled, line[idx+len("）："):])
				continue
			}
			if idx := strings.Index(line, "] "); idx >= 0 {
				recalled = append(recalled, line[idx+len("] "):])
			}
		}
	}
	return strings.Join(blocks, "\n\n"), recalled
}
