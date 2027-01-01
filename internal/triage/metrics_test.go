package triage

import (
	"testing"
	"time"
)

func day(y int, m time.Month, d, h int) time.Time {
	return time.Date(y, m, d, h, 0, 0, 0, time.UTC)
}

func TestComputeMetricsCountsAndConsecutiveDays(t *testing.T) {
	// Event at 2027-01-10 04:00 UTC = 2027-01-10 12:00 Asia/Shanghai.
	occurred := day(2027, 1, 10, 4)
	cases := []Case{
		// 2027-01-08 10:00 CST → within 7/30 days.
		{EventOccurredAt: day(2027, 1, 8, 2), ClosedAt: day(2027, 1, 8, 3), Decision: DecisionAdopted, Answer: "a1"},
		// 2027-01-09 23:30 CST (15:30 UTC) → the day before the event.
		{EventOccurredAt: day(2027, 1, 9, 15), ClosedAt: day(2027, 1, 9, 16), Decision: DecisionCorrected, Answer: "a2"},
		// 2026-12-20 09:00 CST → inside 30 days, outside 7 days.
		{EventOccurredAt: day(2026, 12, 20, 1), ClosedAt: day(2026, 12, 20, 2), Decision: DecisionAdopted, Answer: "a3"},
		// 2026-11-01 → outside 30 days, counts only in total.
		{EventOccurredAt: day(2026, 11, 1, 1), ClosedAt: day(2026, 11, 1, 2), Decision: DecisionAdopted, Answer: "a4"},
	}
	m := ComputeMetrics(cases, occurred, nil)
	if m.SameTotal != 4 {
		t.Errorf("SameTotal = %d, want 4", m.SameTotal)
	}
	if m.Same7d != 2 {
		t.Errorf("Same7d = %d, want 2", m.Same7d)
	}
	if m.Same30d != 3 {
		t.Errorf("Same30d = %d, want 3", m.Same30d)
	}
	// Days present: 01-08, 01-09, 01-10(event) → 3 consecutive days.
	if m.ConsecutiveDays != 3 {
		t.Errorf("ConsecutiveDays = %d, want 3", m.ConsecutiveDays)
	}
	if m.LastCase == nil || m.LastCase.Answer != "a2" || m.LastCase.Decision != DecisionCorrected {
		t.Fatalf("LastCase = %+v, want a2/corrected", m.LastCase)
	}
	if m.SourceCompare != CompareFirst {
		t.Errorf("SourceCompare = %q, want first", m.SourceCompare)
	}
}

func TestComputeMetricsConsecutiveGapStopsCount(t *testing.T) {
	occurred := day(2027, 1, 10, 4)
	cases := []Case{
		{EventOccurredAt: day(2027, 1, 9, 4)},
		// gap on 01-08
		{EventOccurredAt: day(2027, 1, 7, 4)},
	}
	m := ComputeMetrics(cases, occurred, nil)
	if m.ConsecutiveDays != 2 {
		t.Errorf("ConsecutiveDays = %d, want 2 (01-10, 01-09)", m.ConsecutiveDays)
	}
}

func TestComputeMetricsNoCases(t *testing.T) {
	m := ComputeMetrics(nil, day(2027, 1, 10, 4), nil)
	if m.SameTotal != 0 || m.Same7d != 0 || m.Same30d != 0 || m.ConsecutiveDays != 1 {
		t.Errorf("empty metrics = %+v, want zeros and consecutive 1", m)
	}
	if m.LastCase != nil || m.SourceCompare != CompareFirst {
		t.Errorf("empty metrics last/compare = %+v / %q", m.LastCase, m.SourceCompare)
	}
}

func TestComputeMetricsSourceCompare(t *testing.T) {
	occurred := day(2027, 1, 10, 4)
	snapshot := []CapturedEvidence{
		{Evidence: Evidence{Type: EvidenceCMDB, RefID: "ci:db_prod", Value: "address=10.0.0.8:3306", Version: "v1"}},
		{Evidence: Evidence{Type: EvidenceKB, RefID: "doc:1", Value: "发布步骤", Version: "h1"}},
	}
	cases := []Case{{
		EventOccurredAt:  day(2027, 1, 9, 4),
		ClosedAt:         day(2027, 1, 9, 5),
		Decision:         DecisionAdopted,
		EvidenceSnapshot: snapshot,
		Answer:           "上次答复",
	}}

	same := []Evidence{{Type: EvidenceCMDB, RefID: "ci:db_prod", Value: "address=10.0.0.8:3306", Version: "v1"}}
	if m := ComputeMetrics(cases, occurred, same); m.SourceCompare != CompareUnchanged || m.OldValue != "" {
		t.Errorf("unchanged case = %+v", m)
	}

	changed := []Evidence{{Type: EvidenceCMDB, RefID: "ci:db_prod", Value: "address=10.0.0.9:3306", Version: "v2"}}
	m := ComputeMetrics(cases, occurred, changed)
	if m.SourceCompare != CompareChanged || m.OldValue != "address=10.0.0.8:3306" || m.NewValue != "address=10.0.0.9:3306" {
		t.Errorf("changed case = %+v", m)
	}

	// Version changed while the value stayed the same → still "changed" (C4 compares value/version).
	versionOnly := []Evidence{{Type: EvidenceKB, RefID: "doc:1", Value: "发布步骤", Version: "h2"}}
	m = ComputeMetrics(cases, occurred, versionOnly)
	if m.SourceCompare != CompareChanged || m.OldValue != "发布步骤" || m.NewValue != "发布步骤" {
		t.Errorf("version-only change = %+v", m)
	}

	// A ref never cited by the previous case → first (passes C4).
	fresh := []Evidence{{Type: EvidenceKB, RefID: "doc:2", Value: "别的文档", Version: "h9"}}
	if m := ComputeMetrics(cases, occurred, fresh); m.SourceCompare != CompareFirst {
		t.Errorf("fresh ref = %+v, want first", m)
	}
}

func TestComputeMetricsDayBoundaryShanghai(t *testing.T) {
	// 2026-12-31 16:30 UTC is already 2027-01-01 00:30 in Asia/Shanghai.
	prev := day(2026, 12, 31, 15)     // 2026-12-31 23:00 CST
	occurred := day(2026, 12, 31, 16) // 2027-01-01 00:00 CST
	m := ComputeMetrics([]Case{{EventOccurredAt: prev, ClosedAt: prev}}, occurred, nil)
	if m.ConsecutiveDays != 2 {
		t.Errorf("ConsecutiveDays = %d, want 2 across the Shanghai midnight", m.ConsecutiveDays)
	}
	if m.Same7d != 1 {
		t.Errorf("Same7d = %d, want 1", m.Same7d)
	}
}
