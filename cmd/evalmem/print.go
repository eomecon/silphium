package main

import (
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"
)

// printTable writes the eight detail lines. Columns are padded by display
// width (CJK characters count as two) so the table lines up in a terminal
// even though the case names are Chinese.
//
// A positive case's 结果 column is the three-way outcome rather than a bare
// hit/miss: "没召回" (not_recalled), "召回没用" (recalled_unused), "用上了"
// (used). Those are the three failures the old keyword-only judge collapsed
// into one, and only "用上了" is a pass.
func printTable(results []result) {
	headers := []column{
		{"用例", 28},
		{"类型", 6},
		{"结果", 10},
		{"注入", 6},
		{"候选", 6},
		{"召回", 6},
		{"说明", 40},
	}
	printRow(headers, true)
	for _, r := range results {
		kind := "正例"
		if r.Kind == "negative" {
			kind = "反例"
		}
		verdict := outcomeLabel(r)
		row := []column{
			{r.Name, 28},
			{kind, 6},
			{verdict, 10},
			{fmt.Sprintf("%d", r.Injected), 6},
			{fmt.Sprintf("%d", r.Candidates), 6},
			{fmt.Sprintf("%d", r.Recalled), 6},
			{r.Note, 40},
		}
		printRow(row, false)
	}
}

// outcomeLabel is the 结果 cell: the three-way outcome for a positive case, the
// pass/fail word for a negative one.
func outcomeLabel(r result) string {
	switch r.Kind {
	case "positive":
		switch positiveOutcome(r.Outcome) {
		case outcomeUsed:
			return "用上了"
		case outcomeRecalledUnused:
			return "召回没用"
		case outcomeNotRecalled:
			return "没召回"
		default:
			return "未判定"
		}
	default:
		if r.Pass {
			return "通过"
		}
		return "未通过"
	}
}

type column struct {
	text  string
	width int
}

func printRow(cols []column, header bool) {
	sep := "  "
	var b strings.Builder
	for i, c := range cols {
		if i > 0 {
			b.WriteString(sep)
		}
		b.WriteString(pad(c.text, c.width))
	}
	if header {
		fmt.Println(b.String())
		// A thin separator under the header, same widths.
		var line strings.Builder
		for i, c := range cols {
			if i > 0 {
				line.WriteString(sep)
			}
			line.WriteString(strings.Repeat("─", c.width))
		}
		fmt.Println(line.String())
		return
	}
	fmt.Println(b.String())
}

// pad right-pads s to the given display width, counting CJK runes as two.
// If s is already wider, it is truncated with an ellipsis.
func pad(s string, width int) string {
	sw := displayWidth(s)
	if sw == width {
		return s
	}
	if sw > width {
		return truncate(s, width)
	}
	return s + strings.Repeat(" ", width-sw)
}

func truncate(s string, width int) string {
	runes := []rune(s)
	w := 0
	for i, r := range runes {
		rw := runeWidth(r)
		if w+rw > width-1 {
			return string(runes[:i]) + "…"
		}
		w += rw
	}
	return s
}

func displayWidth(s string) int {
	w := 0
	for _, r := range s {
		w += runeWidth(r)
	}
	return w
}

// runeWidth is a small heuristic: CJK ideographs and fullwidth forms are
// double-width in a terminal, everything else is single.
func runeWidth(r rune) int {
	if unicode.Is(unicode.Han, r) {
		return 2
	}
	if r >= 0x1100 && r <= 0x115F {
		return 2
	}
	if r >= 0x3000 && r <= 0x9FFF {
		return 2
	}
	if r >= 0xFF00 && r <= 0xFF60 {
		return 2
	}
	if r >= 0xFE30 && r <= 0xFE4F {
		return 2
	}
	return 1
}

// printSummary writes the summary line, the cost line, and the doc line.
// The doc line is the one that goes into docs/memory-redesign.md; it is
// printed here so the number in the doc matches the run that produced it.
func printSummary(results []result, elapsed time.Duration, calls, chars int) error {
	var (
		posTotal, posPass           int
		negTotal, negPass           int
		notRecalled, recalledUnused int
		injSum, rounds              int
		candSum                     int
	)
	for _, r := range results {
		switch r.Kind {
		case "positive":
			posTotal++
			if r.Pass {
				posPass++
			}
			switch positiveOutcome(r.Outcome) {
			case outcomeNotRecalled:
				notRecalled++
			case outcomeRecalledUnused:
				recalledUnused++
			}
		case "negative":
			negTotal++
			if r.Pass {
				negPass++
			}
		}
		injSum += r.Injected
		rounds += r.Rounds
		candSum += r.Candidates
	}
	avgInj := 0.0
	if len(results) > 0 {
		avgInj = float64(injSum) / float64(len(results))
	}
	avgCand := 0.0
	if rounds > 0 {
		avgCand = float64(candSum) / float64(rounds)
	}

	fmt.Println()
	fmt.Printf("汇总：正例 %d/%d，反例 %d/%d，平均注入 %.0f 字符/轮，平均候选 %.1f 条/轮。\n",
		posPass, posTotal, negPass, negTotal, avgInj, avgCand)
	// The three-way split of the positive cases. The total is posTotal, so the
	// misses are the sum of the first two; a gap would mean a case was never
	// classified, which the table would show as 未判定.
	fmt.Printf("正例分项：用上了 %d 条，召回没用 %d 条，没召回 %d 条（共 %d 条）。\n",
		posPass, recalledUnused, notRecalled, posTotal)
	fmt.Printf("耗时 %s，模型调用 %d 次，收发 %d 字符（约 %d tokens，按 3 字符/token 估算）。\n",
		elapsed.Round(time.Millisecond), calls, chars, chars/3)

	commit := gitCommit()
	date := time.Now().Format("2006-01-02")
	_, _ = fmt.Fprintf(os.Stdout, "基线（%s，%s）：正例 %d/%d（用上了 %d，召回没用 %d，没召回 %d），反例 %d/%d，平均注入 %.0f 字符/轮，平均候选 %.1f 条/轮。\n",
		date, commit, posPass, posTotal, posPass, recalledUnused, notRecalled, negPass, negTotal, avgInj, avgCand)
	if gitDirty() {
		fmt.Fprintln(os.Stderr, "注意：工作区有未提交改动，基线 commit 是近似值。")
	}
	return nil
}
