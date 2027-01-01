package triage

import "time"

// shanghai is the 「按日」 timezone: Asia/Shanghai, fixed UTC+8 (no DST).
var shanghai = time.FixedZone("Asia/Shanghai", 8*3600)

// localDayStart returns midnight of t's Asia/Shanghai calendar day.
func localDayStart(t time.Time) time.Time {
	lt := t.In(shanghai)
	return time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, shanghai)
}

// ComputeMetrics derives every number on the triage card from the ledger:
// same-category counts over the last 7 / 30 calendar days and all time,
// consecutive days ending on the event's own day, the previous closed case,
// and whether the cited sources changed since that previous case.
//
// cases are the closed cases of the same category whose event happened no
// later than occurred (the caller queries triage_case that way). Nothing here
// is guessed by the model.
func ComputeMetrics(cases []Case, occurred time.Time, evidence []Evidence) Metrics {
	eventDay := localDayStart(occurred)
	m := Metrics{SameTotal: len(cases), SourceCompare: CompareFirst}

	daySet := map[time.Time]bool{eventDay: true}
	var last *Case
	for i := range cases {
		c := &cases[i]
		day := localDayStart(c.EventOccurredAt)
		diff := int(eventDay.Sub(day).Hours() / 24)
		if diff >= 0 {
			daySet[day] = true
			if diff < 7 {
				m.Same7d++
			}
			if diff < 30 {
				m.Same30d++
			}
		}
		if last == nil ||
			c.EventOccurredAt.After(last.EventOccurredAt) ||
			(c.EventOccurredAt.Equal(last.EventOccurredAt) && c.ClosedAt.After(last.ClosedAt)) {
			last = c
		}
	}
	for d := eventDay; daySet[d]; d = d.AddDate(0, 0, -1) {
		m.ConsecutiveDays++
	}

	if last == nil {
		return m
	}
	m.LastCase = &LastCase{ClosedAt: last.ClosedAt.UTC(), Decision: last.Decision, Answer: last.Answer}

	snapshot := make(map[string]CapturedEvidence, len(last.EvidenceSnapshot))
	for _, s := range last.EvidenceSnapshot {
		snapshot[s.Type+"|"+s.RefID] = s
	}
	matched := false
	for _, e := range evidence {
		old, ok := snapshot[e.Type+"|"+e.RefID]
		if !ok {
			continue
		}
		matched = true
		if old.Value != e.Value || old.Version != e.Version {
			m.SourceCompare = CompareChanged
			m.OldValue = old.Value
			m.NewValue = e.Value
			return m
		}
	}
	if matched {
		m.SourceCompare = CompareUnchanged
	}
	return m
}
