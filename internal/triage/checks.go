package triage

import (
	"fmt"
	"regexp"
	"strings"
)

// Concrete-value patterns for C3 (事实一致): draft values such as addresses,
// ports, domains, URLs, versions and paths must be findable in the cited
// evidence. Order matters only for span containment below.
var concreteValuePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)https?://[^\s，。；：、！？）)】"'>]+`),
	regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?\b`),
	regexp.MustCompile(`\b[a-zA-Z0-9][a-zA-Z0-9.-]*:\d{2,5}\b`),
	regexp.MustCompile(`(?i)\b(?:[a-z0-9-]+\.)+(?:com|cn|net|org|io|local|internal|dev|app|top|xyz|co|cc|me|info|edu|gov)(?::\d{2,5})?\b`),
	regexp.MustCompile(`\bv?\d+\.\d+(?:\.\d+)*\b`),
	regexp.MustCompile(`(?:^|[\s（(：:=，,、])(/[A-Za-z0-9_.\-/]{2,})`),
}

type valueSpan struct {
	start, end int
	text       string
}

// extractConcreteValues pulls concrete values out of a draft. A match that
// sits strictly inside a larger match (the "10.0.0.8" inside "10.0.0.8:3306",
// the host inside its URL) is dropped so one value is checked once.
func extractConcreteValues(text string) []string {
	var spans []valueSpan
	for _, re := range concreteValuePatterns {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			start, end := m[0], m[1]
			if len(m) >= 4 && m[2] >= 0 {
				start, end = m[2], m[3]
			}
			if end <= start {
				continue
			}
			spans = append(spans, valueSpan{start: start, end: end, text: text[start:end]})
		}
	}
	out := make([]string, 0, len(spans))
	seen := map[string]bool{}
	for i, s := range spans {
		nested := false
		for j, o := range spans {
			if i == j {
				continue
			}
			if o.start <= s.start && o.end >= s.end && (o.end-o.start) > (s.end-s.start) {
				nested = true
				break
			}
		}
		if nested {
			continue
		}
		key := strings.ToLower(s.text)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s.text)
	}
	return out
}

// validVerdict reports whether v is one of the three verdict values.
func validVerdict(v string) bool {
	return v == VerdictYes || v == VerdictNo || v == VerdictUnknown
}

func validEvidenceType(t string) bool {
	return t == EvidenceMemory || t == EvidenceCMDB || t == EvidenceKB
}

// EvaluateChecks runs the five deterministic acceptance checks (C1–C5) on a
// generated triage. Checks are always returned in C1..C5 order.
func EvaluateChecks(g Generation, evidence []Evidence, missing []string, metrics Metrics) []Check {
	checks := make([]Check, 0, 5)

	// C1 输出齐全: fields present and enums valid, category non-empty.
	var c1 []string
	if g.Category == "" {
		c1 = append(c1, "归类名为空")
	}
	if g.CategoryDef == "" {
		c1 = append(c1, "归类定义为空")
	}
	if g.Draft == "" {
		c1 = append(c1, "草稿为空")
	}
	if !validVerdict(g.Verdict) {
		c1 = append(c1, fmt.Sprintf("判定非法：%q", g.Verdict))
	}
	for _, p := range g.Evidence {
		if !validEvidenceType(p.Type) {
			c1 = append(c1, fmt.Sprintf("依据类型非法：%q", p.Type))
		}
		if p.RefID == "" {
			c1 = append(c1, "依据缺少 ref_id")
		}
	}
	checks = append(checks, Check{Code: CheckC1, Pass: len(c1) == 0, Detail: strings.Join(c1, "；")})

	// C2 引用存在: every cited ref exists in the store.
	c2Pass := len(missing) == 0
	c2Detail := ""
	if !c2Pass {
		c2Detail = "引用的依据不存在：" + strings.Join(missing, "、")
	}
	checks = append(checks, Check{Code: CheckC2, Pass: c2Pass, Detail: c2Detail})

	// C3 事实一致: concrete values in the draft appear in the cited evidence.
	var corpusParts []string
	for _, e := range evidence {
		if e.Value != "" {
			corpusParts = append(corpusParts, e.Value)
		}
		if e.Title != "" {
			corpusParts = append(corpusParts, e.Title)
		}
	}
	corpus := strings.ToLower(strings.Join(corpusParts, "\n"))
	var absent []string
	for _, v := range extractConcreteValues(g.Draft) {
		if !strings.Contains(corpus, strings.ToLower(v)) {
			absent = append(absent, v)
		}
	}
	c3Pass := len(absent) == 0
	c3Detail := ""
	if !c3Pass {
		c3Detail = "草稿含依据里没有的具体值：" + strings.Join(absent, "、")
	}
	checks = append(checks, Check{Code: CheckC3, Pass: c3Pass, Detail: c3Detail})

	// C4 源值未变: cited sources unchanged vs the last same-category case.
	c4Pass := metrics.SourceCompare != CompareChanged
	c4Detail := ""
	switch metrics.SourceCompare {
	case CompareUnchanged:
		c4Detail = "未变"
	case CompareFirst:
		c4Detail = "首次"
	default:
		if metrics.OldValue == metrics.NewValue {
			c4Detail = "依据版本已变"
		} else {
			c4Detail = fmt.Sprintf("依据已变：%s → %s", metrics.OldValue, metrics.NewValue)
		}
	}
	checks = append(checks, Check{Code: CheckC4, Pass: c4Pass, Detail: c4Detail})

	// C5 判定有据: verdict "yes" needs at least one piece of evidence and a draft.
	c5Pass := true
	c5Detail := ""
	if g.Verdict == VerdictYes {
		if len(evidence) == 0 {
			c5Pass = false
			c5Detail = "判定为「是」但没有引用任何依据"
		} else if g.Draft == "" {
			c5Pass = false
			c5Detail = "判定为「是」但草稿为空"
		}
	}
	checks = append(checks, Check{Code: CheckC5, Pass: c5Pass, Detail: c5Detail})

	return checks
}

// ChecksPass reports whether every check passed.
func ChecksPass(checks []Check) bool {
	for _, c := range checks {
		if !c.Pass {
			return false
		}
	}
	return len(checks) > 0
}

// FinalVerdict is the displayed verdict: any failed check forces unknown while
// the model's own verdict is kept in ai_verdict.
func FinalVerdict(checks []Check, aiVerdict string) string {
	if !ChecksPass(checks) {
		return VerdictUnknown
	}
	if !validVerdict(aiVerdict) {
		return VerdictUnknown
	}
	return aiVerdict
}
