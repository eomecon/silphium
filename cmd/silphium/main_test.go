package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
)

// TestPruneAfterFromEnv pins the switch: the default window, the documented way
// to turn it off, and the refusal to guess when the value is wrong.
func TestPruneAfterFromEnv(t *testing.T) {
	cases := []struct {
		name    string
		value   string
		want    time.Duration
		wantErr bool
	}{
		{name: "unset is a week", value: "", want: 168 * time.Hour},
		{name: "zero disables", value: "0", want: 0},
		{name: "a day", value: "24h", want: 24 * time.Hour},
		{name: "minutes", value: "90m", want: 90 * time.Minute},
		{name: "garbage is an error", value: "abc", wantErr: true},
		{name: "a bare number is an error", value: "168", wantErr: true},
		{name: "negative is an error", value: "-1h", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(pruneAfterEnv, tc.value)
			got, err := pruneAfterFromEnv()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("value %q was accepted as %v", tc.value, got)
				}
				if !strings.Contains(err.Error(), pruneAfterEnv) {
					t.Fatalf("error does not name the variable: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("value %q: %v", tc.value, err)
			}
			if got != tc.want {
				t.Fatalf("value %q = %v, want %v", tc.value, got, tc.want)
			}
		})
	}
}

// fakePruneStore replays scripted passes and records what it was asked for.
type fakePruneStore struct {
	preview []store.PruneResult
	results []store.PruneResult
	err     error

	calls     int
	applied   bool
	exported  bool
	gotAfter  time.Duration
	gotSummry bool
}

func (f *fakePruneStore) PruneSessions(_ context.Context, olderThan time.Duration, apply, export bool, summarizer store.ArchiveSummarizer) ([]store.PruneResult, error) {
	f.calls++
	f.gotAfter = olderThan
	if summarizer != nil {
		f.gotSummry = true
	}
	if f.err != nil {
		return nil, f.err
	}
	if !apply {
		return f.preview, nil
	}
	f.applied, f.exported = apply, export
	return f.results, nil
}

// TestAutoPruneQuietWhenNothingMatches: a startup with nothing to release prints
// no release lines at all — a line every launch is noise.
func TestAutoPruneQuietWhenNothingMatches(t *testing.T) {
	fake := &fakePruneStore{}
	var out bytes.Buffer
	autoPrune(context.Background(), fake, 168*time.Hour, nil, &out)

	if out.Len() != 0 {
		t.Fatalf("output = %q, want nothing", out.String())
	}
	if fake.applied {
		t.Fatal("an empty preview still ran the destructive pass")
	}
}

// TestAutoPruneReportsWhatItReleased: one line before, one line after, with the
// counts a reader can check against the archive directory.
func TestAutoPruneReportsWhatItReleased(t *testing.T) {
	fake := &fakePruneStore{
		preview: []store.PruneResult{
			{SessionID: "session:a", Title: "会话一", Turns: 4},
			{SessionID: "session:b", Title: "会话二", Turns: 2},
		},
		results: []store.PruneResult{
			{SessionID: "session:a", Title: "会话一", Turns: 4, Exported: "var/archive/session:a.jsonl.gz", Archived: true, SummaryLen: 80, Candidates: 2},
			{SessionID: "session:b", Title: "会话二", Turns: 2, Exported: "var/archive/session:b.jsonl.gz", Archived: true},
		},
	}
	summarizer := &stubSummarizer{}
	var out bytes.Buffer
	autoPrune(context.Background(), fake, 168*time.Hour, summarizer, &out)

	got := out.String()
	for _, want := range []string{
		"正在释放 2 个 7 天未使用的会话…",
		"已释放 2 个会话（导出在 var/archive/，摘要 1 条，候选 2 条）",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("output missing %q:\n%s", want, got)
		}
	}
	if !fake.applied || !fake.exported {
		t.Fatalf("apply=%v export=%v, want both", fake.applied, fake.exported)
	}
	if !fake.gotSummry {
		t.Fatal("the summarizer was not passed to the real pass")
	}
	if fake.gotAfter != 168*time.Hour {
		t.Fatalf("window = %v", fake.gotAfter)
	}
}

// TestAutoPruneSurvivesAFailure: a broken pass is one line, and startup goes on.
func TestAutoPruneSurvivesAFailure(t *testing.T) {
	fake := &fakePruneStore{err: errors.New("数据库断开了")}
	var out bytes.Buffer
	autoPrune(context.Background(), fake, 168*time.Hour, nil, &out)

	got := out.String()
	if !strings.Contains(got, "自动回收失败：数据库断开了（对话照常开始）") {
		t.Fatalf("output = %q", got)
	}
	if strings.Contains(got, "已释放") {
		t.Fatalf("a failed pass claimed a release:\n%s", got)
	}
}

// TestAutoPruneSummarisesSkippedSessions: sessions that failed on their own are
// not silent, and they do not stop the ones that worked.
func TestAutoPruneSummarisesSkippedSessions(t *testing.T) {
	fake := &fakePruneStore{
		preview: []store.PruneResult{{SessionID: "session:a", Turns: 1}, {SessionID: "session:b", Turns: 1}},
		results: []store.PruneResult{
			{SessionID: "session:a", Archived: true},
			{SessionID: "session:b", Error: "归档摘要失败: 模型拒绝: upstream"},
		},
	}
	var out bytes.Buffer
	autoPrune(context.Background(), fake, 24*time.Hour, nil, &out)

	got := out.String()
	for _, want := range []string{
		"正在释放 2 个 1 天未使用的会话…",
		"已释放 1 个会话",
		"有 1 个会话没释放：归档摘要失败: 模型拒绝: upstream",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("output missing %q:\n%s", want, got)
		}
	}
}

// TestAutoPruneDisabled: the switch off means the store is never asked.
func TestAutoPruneDisabled(t *testing.T) {
	fake := &fakePruneStore{preview: []store.PruneResult{{SessionID: "session:a"}}}
	var out bytes.Buffer
	autoPrune(context.Background(), fake, 0, nil, &out)

	if fake.calls != 0 {
		t.Fatalf("store was queried %d times with the switch off", fake.calls)
	}
	if out.Len() != 0 {
		t.Fatalf("output = %q", out.String())
	}
}

// stubSummarizer satisfies store.ArchiveSummarizer without a model.
type stubSummarizer struct{}

func (stubSummarizer) ArchiveSummary(context.Context, []store.Turn) (string, []core.Candidate, error) {
	return "", nil, nil
}

func (stubSummarizer) Propose(context.Context, core.Candidate) (string, error) {
	return "memory:stub", nil
}

// TestWatermarkFromEnv pins SILPHIUM_COMPACT_WATERMARK: default 60, the
// inclusive 10..95 range, and a loud failure on anything else.
func TestWatermarkFromEnv(t *testing.T) {
	cases := []struct {
		name    string
		value   string
		set     bool
		want    int
		wantErr bool
	}{
		{name: "unset is 60", want: 60},
		{name: "lower bound", value: "10", set: true, want: 10},
		{name: "upper bound", value: "95", set: true, want: 95},
		{name: "middle", value: "50", set: true, want: 50},
		{name: "below range", value: "9", set: true, wantErr: true},
		{name: "above range", value: "96", set: true, wantErr: true},
		{name: "zero", value: "0", set: true, wantErr: true},
		{name: "garbage", value: "abc", set: true, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv("SILPHIUM_COMPACT_WATERMARK", tc.value)
			} else {
				t.Setenv("SILPHIUM_COMPACT_WATERMARK", "")
			}
			got, err := watermarkFromEnv()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("watermarkFromEnv() = %d, want error", got)
				}
				if !strings.Contains(err.Error(), "SILPHIUM_COMPACT_WATERMARK") {
					t.Fatalf("error %q does not name the variable", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("watermarkFromEnv() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("watermarkFromEnv() = %d, want %d", got, tc.want)
			}
		})
	}
}

// TestCompactModeFromEnv pins SILPHIUM_COMPACT_MODE: event by default, legacy
// as the rollback switch, anything else rejected with the variable named.
func TestCompactModeFromEnv(t *testing.T) {
	cases := []struct {
		name    string
		value   string
		want    string
		wantErr bool
	}{
		{name: "unset is event", want: "event"},
		{name: "event", value: "event", want: "event"},
		{name: "legacy", value: "legacy", want: "legacy"},
		{name: "typo", value: "evnt", wantErr: true},
		{name: "empty is default", value: "", want: "event"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SILPHIUM_COMPACT_MODE", tc.value)
			got, err := compactModeFromEnv()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("compactModeFromEnv() = %q, want error", got)
				}
				if !strings.Contains(err.Error(), "SILPHIUM_COMPACT_MODE") {
					t.Fatalf("error %q does not name the variable", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("compactModeFromEnv() error = %v", err)
			}
			if got != tc.want {
				t.Fatalf("compactModeFromEnv() = %q, want %q", got, tc.want)
			}
		})
	}
}
