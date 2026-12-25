package compact

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// ---- helpers ---------------------------------------------------------------

// eventChat is chat(n, runes) with the same first-turn convention line the
// 40-turn fixture uses.
func eventChat(n, runes int) []Turn {
	out := make([]Turn, 0, n)
	for i := 0; i < n; i++ {
		seq := i + 1
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		content := fmt.Sprintf("第 %d 轮：%s", seq, strings.Repeat("内容", runes/2))
		if seq == 3 {
			content = "约定：所有中文文档用全角标点，commit 用中文，不主动 push。"
		}
		out = append(out, turn(seq, role, content))
	}
	return out
}

// conventionSummarizer keeps transcript lines mentioning 约定 and carries the
// previous summary forward, like a real summarizer is told to do.
func conventionSummarizer() *lazySummarizer {
	return &lazySummarizer{reply: func(req Request) string {
		var lines []string
		for _, line := range strings.Split(req.Transcript, "\n") {
			if strings.Contains(line, "约定") {
				lines = append(lines, line)
			}
		}
		kept := ""
		if strings.Contains(req.Previous, "约定") {
			kept = req.Previous
		}
		return "## 当前任务\n继续\n## 用户纠正\n" + kept + "\n" + strings.Join(lines, "\n")
	}}
}

// historyBudget is estimate(digest) + the emitted history rows, the way a
// caller would assemble the segment.
func emittedTokens(row Summary, turns []Turn) int {
	_, history := emit(row, turns)
	return estimate(row.Content, history)
}

// ---- emit -----------------------------------------------------------------

func TestEmitSkipsCoveredTurnsAndAppliesStubMap(t *testing.T) {
	prev := Summary{
		ToSeq:   41,
		Content: "digest",
		StubMap: []Stub{{Seq: 35, Text: "STUB-35"}},
	}
	turns := make([]Turn, 0, 11)
	for seq := 35; seq <= 45; seq++ {
		turns = append(turns, turn(seq, "user", fmt.Sprintf("text-%d", seq)))
	}
	digest, history := emit(prev, turns)
	if digest != "digest" {
		t.Fatalf("digest = %q", digest)
	}
	if len(history) != 5 {
		t.Fatalf("history = %d rows, want 5 (35 stub + 42-45): %+v", len(history), history)
	}
	if history[0].Seq != 35 || history[0].Content != "STUB-35" {
		t.Fatalf("first row = %+v, want seq 35 with stub text", history[0])
	}
	for i, want := range []int{42, 43, 44, 45} {
		if history[i+1].Seq != want || history[i+1].Content != fmt.Sprintf("text-%d", want) {
			t.Fatalf("history[%d] = %+v, want seq %d verbatim", i+1, history[i+1], want)
		}
	}
	before := eventEstimate(prev, turns)
	after := eventEstimate(prev, turns)
	if before != after || before != Estimate("digest")+Estimate("STUB-35")+Estimate("text-42")+Estimate("text-43")+Estimate("text-44")+Estimate("text-45") {
		t.Fatalf("estimate = %d (want consistent sum)", before)
	}
}

// ---- splitAtWatermark -----------------------------------------------------

func TestSplitAtWatermarkTable(t *testing.T) {
	small := func(seq int, role string, runes int) Turn {
		return turn(seq, role, strings.Repeat("字", runes))
	} // Estimate = runes/3

	tests := []struct {
		name       string
		candidate  []Turn
		keepBudget int
		wantMiddle []int
		wantKeep   []int
	}{
		{
			name:       "exactly fits",
			candidate:  []Turn{small(1, "user", 30), small(2, "assistant", 30)}, // 10 + 10
			keepBudget: 20,
			wantMiddle: nil,
			wantKeep:   []int{1, 2},
		},
		{
			name:       "one more turn exceeds budget",
			candidate:  []Turn{small(1, "user", 30), small(2, "assistant", 30), small(3, "user", 30)},
			keepBudget: 20,
			wantMiddle: []int{1},
			wantKeep:   []int{2, 3},
		},
		{
			name:       "tool boundary moves forward",
			candidate:  []Turn{small(1, "user", 30), small(2, "tool", 30), small(3, "assistant", 30)},
			keepBudget: 20,
			// newest (3, 10) + 2 would fit (20) but row 2 is tool: boundary
			// moves to 3, so middle = 1..2.
			wantMiddle: []int{1, 2},
			wantKeep:   []int{3},
		},
		{
			name:       "newest is tool: paired assistant kept",
			candidate:  []Turn{small(1, "user", 300), small(2, "assistant", 300), small(3, "tool", 30)},
			keepBudget: 5,
			// newest tool (10) exceeds budget alone; rule 1 keeps it, rule 2
			// drags the paired assistant row in regardless of budget.
			wantMiddle: []int{1},
			wantKeep:   []int{2, 3},
		},
		{
			name:       "newest alone exceeds budget",
			candidate:  []Turn{small(1, "user", 30), small(2, "assistant", 300)},
			keepBudget: 10,
			wantMiddle: []int{1},
			wantKeep:   []int{2},
		},
		{
			name:       "negative keepBudget",
			candidate:  []Turn{small(1, "user", 30), small(2, "assistant", 30)},
			keepBudget: -50,
			wantMiddle: []int{1},
			wantKeep:   []int{2},
		},
		{
			name:       "single turn",
			candidate:  []Turn{small(1, "user", 30)},
			keepBudget: 0,
			wantMiddle: nil,
			wantKeep:   []int{1},
		},
		{
			name:       "empty candidate",
			candidate:  nil,
			keepBudget: 10,
			wantMiddle: nil,
			wantKeep:   nil,
		},
	}
	seqs := func(turns []Turn) []int {
		var out []int
		for _, t := range turns {
			out = append(out, t.Seq)
		}
		return out
	}
	equal := func(a, b []int) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			middle, keep := splitAtWatermark(tt.candidate, tt.keepBudget)
			if got := seqs(middle); !equal(got, tt.wantMiddle) {
				t.Errorf("middle seqs = %v, want %v", got, tt.wantMiddle)
			}
			if got := seqs(keep); !equal(got, tt.wantKeep) {
				t.Errorf("keep seqs = %v, want %v", got, tt.wantKeep)
			}
			if len(tt.candidate) > 0 && len(keep) == 0 {
				t.Errorf("keep is empty for a non-empty candidate")
			}
		})
	}
}

// ---- US1: one event, then byte-stable segment -----------------------------

func TestEventLockOnceThenBytesStable(t *testing.T) {
	st := &fakeStore{}
	sum := conventionSummarizer()
	c := newEventCompactor(st, sum, 800)
	c.Model = "small-model"

	turns := make([]Turn, 0, 40)
	firstEventAt := -1
	prevSegment := ""
	eventCount := 0
	for i := 0; i < 40; i++ {
		seq := i + 1
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		content := fmt.Sprintf("第 %d 轮：%s", seq, strings.Repeat("内容", 120))
		if seq == 3 {
			content = "约定：所有中文文档用全角标点，commit 用中文，不主动 push。"
		}
		turns = append(turns, turn(seq, role, content))

		callsBefore := len(sum.calls)
		rowsBefore := len(st.rows)
		res, err := c.Prepare(context.Background(), "session:forty", turns, false, "")
		if err != nil {
			t.Fatalf("turn %d Prepare: %v", seq, err)
		}
		if res.Before > 800 && firstEventAt == -1 {
			firstEventAt = seq
		}
		if firstEventAt == -1 {
			continue
		}
		if firstEventAt == seq {
			eventCount++
			if len(sum.calls)-callsBefore != 1 {
				t.Fatalf("first event made %d summary calls, want exactly 1", len(sum.calls)-callsBefore)
			}
			if len(st.rows) != rowsBefore+1 {
				t.Fatalf("first event wrote %d rows, want 1", len(st.rows)-rowsBefore)
			}
			if res.After > 480 && !strings.Contains(res.Note, "已压缩但仍高于安全水位") {
				t.Fatalf("after first event = %d, want <= 480 (note %q)", res.After, res.Note)
			}
			if res.Version != 1 || res.LockedRowVersion != 1 || !res.Locked || res.Kind != "summary" {
				t.Fatalf("first event result = Version %d row %d locked %v kind %q", res.Version, res.LockedRowVersion, res.Locked, res.Kind)
			}
			row := st.rows[len(st.rows)-1]
			if row.Version != 1 || st.sessionVersion != 1 || !row.Locked {
				t.Fatalf("locked row = v%d, session compact_version %d, locked %v", row.Version, st.sessionVersion, row.Locked)
			}
		}
		// After the first event, every turn's emitted segment must be the
		// previous one plus (possibly) new tail rows: the earlier bytes never
		// change. Each serialized segment is the digest + history rows.
		segment := serializeSegment(res)
		if prevSegment != "" && strings.Contains(res.Note, "已压缩但仍高于安全水位") == false {
			// Only compare between non-event turns (an event is the boundary).
			if len(st.rows) == rowsBefore {
				if !strings.HasPrefix(segment, prevSegment) {
					t.Fatalf("turn %d: earlier segment bytes changed\nprev: %q\nnow:  %q", seq, prevSegment, segment)
				}
			}
		}
		prevSegment = segment
	}
	if firstEventAt == -1 {
		t.Fatal("the 40-turn fixture never exceeded the budget")
	}
	if eventCount != 1 {
		// Later turns may still be over budget (a single turn is large); the
		// event count follows the budget, but every event must be locked.
		totalRows := len(st.rows)
		if totalRows != eventCount {
			t.Fatalf("events=%d, rows=%d", eventCount, totalRows)
		}
	}
	if st.lockedRowCount() != 1 {
		t.Fatalf("locked rows = %d, want exactly 1", st.lockedRowCount())
	}
	for _, r := range st.rows {
		if r.InputHash == "" || r.CacheKey != "" || r.Kind != "summary" {
			t.Fatalf("summary row fields: kind=%q input=%q cache=%q", r.Kind, r.InputHash, r.CacheKey)
		}
		if r.PromptVersion != PromptVersion || r.WatermarkPct != DefaultWatermarkPercent {
			t.Fatalf("row prompt/watermark = %q/%d", r.PromptVersion, r.WatermarkPct)
		}
	}
}

func serializeSegment(res Result) string {
	var b strings.Builder
	if res.HasSummary {
		b.WriteString("S:" + res.Summary.Content + "\n")
	}
	for _, t := range res.History {
		fmt.Fprintf(&b, "%d|%s|%s\n", t.Seq, t.Role, t.Content)
	}
	return b.String()
}

// ---- US2: stub map frozen across config changes ---------------------------

func TestEventStubMapFrozenAcrossConfigChanges(t *testing.T) {
	st := &fakeStore{}
	sum := &fakeSummarizer{script: []scripted{{text: "## 当前状态\n压好"}}}
	c := newEventCompactor(st, sum, 5000)
	c.ToolStubRunes = 1500
	c.ToolKeepTurns = 2

	turns := make([]Turn, 0, 8)
	for i := 0; i < 8; i++ {
		seq := i + 1
		role := "tool"
		content := fmt.Sprintf("输出 %d：%s", seq, strings.Repeat("数", 3000))
		if i == 0 {
			role = "user"
			content = "开始"
		}
		turns = append(turns, turn(seq, role, content))
	}
	res, err := c.Prepare(context.Background(), "session:stub", turns, false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(st.rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(st.rows))
	}
	row := st.rows[0]
	if row.Kind != "stub" && row.Kind != "summary" {
		t.Fatalf("kind = %q", row.Kind)
	}
	if len(row.StubMap) == 0 {
		t.Fatalf("stub_map is empty")
	}
	frozenMap := append([]Stub(nil), row.StubMap...)
	frozenHistory := serializeSegment(res)
	if row.Kind == "stub" {
		// Stub row: to_seq stays at the previous value (0) and the stub rows
		// are the emitted history.
		if row.ToSeq != 0 {
			t.Fatalf("stub row to_seq = %d, want 0", row.ToSeq)
		}
		if row.InputHash != "" || row.CacheKey != "" {
			t.Fatalf("stub row input_hash/cache_key = %q/%q, want empty", row.InputHash, row.CacheKey)
		}
	}

	// Five more turns, config changed both ways: the frozen map and the
	// emitted history bytes must not move.
	for i := 0; i < 5; i++ {
		seq := len(turns) + 1
		turns = append(turns, turn(seq, "user", "新问题"))
		if i == 2 {
			c.ToolStubRunes = 300
			c.ToolKeepTurns = 6
		}
		res2, err := c.Prepare(context.Background(), "session:stub", turns, false, "")
		if err != nil {
			t.Fatalf("Prepare after config change: %v", err)
		}
		cur, found, _ := st.LockedSummary(context.Background(), "session:stub")
		if !found {
			t.Fatal("no locked row")
		}
		if len(cur.StubMap) != len(frozenMap) {
			t.Fatalf("stub_map changed length: %d -> %d", len(frozenMap), len(cur.StubMap))
		}
		for j := range frozenMap {
			if cur.StubMap[j] != frozenMap[j] {
				t.Fatalf("stub_map[%d] changed: %+v -> %+v", j, frozenMap[j], cur.StubMap[j])
			}
		}
		if len(st.rows) > 1 && row.Kind == "stub" {
			t.Fatalf("an event fired under budget after a stub lock (rows=%d)", len(st.rows))
		}
		if strings.HasPrefix(serializeSegment(res2), frozenHistory) == false {
			t.Fatalf("emitted flat history changed after config change:\nold: %q\nnew: %q", frozenHistory, serializeSegment(res2))
		}
	}
}

// ---- US3: second event supersedes and boundary ----------------------------

func TestEventSecondEventSupersedesAndBoundary(t *testing.T) {
	st := &fakeStore{}
	sum := conventionSummarizer()
	c := newEventCompactor(st, sum, 800)
	c.Model = "small-model"

	turns := make([]Turn, 0, 60)
	eventRows := 0
	for i := 0; i < 60 && eventRows < 2; i++ {
		seq := i + 1
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		content := fmt.Sprintf("第 %d 轮：%s", seq, strings.Repeat("内容", 120))
		if seq == 3 {
			content = "约定：所有中文文档用全角标点，commit 用中文，不主动 push。"
		}
		turns = append(turns, turn(seq, role, content))
		before := len(st.rows)
		res, err := c.Prepare(context.Background(), "session:second", turns, false, "")
		if err != nil {
			t.Fatalf("turn %d: %v", seq, err)
		}
		if len(st.rows) == before {
			continue
		}
		eventRows = len(st.rows)
		if eventRows == 1 {
			continue
		}
		// Second event.
		first, second := st.rows[0], st.rows[1]
		if second.Version != 2 || res.Version != 2 || res.LockedRowVersion != 2 {
			t.Fatalf("second event versions: row %d, Version %d, rowver %d", second.Version, res.Version, res.LockedRowVersion)
		}
		if second.Supersedes != first.ID {
			t.Fatalf("second.Supersedes = %q, want %q", second.Supersedes, first.ID)
		}
		if first.Locked || first.Supersedes != "" {
			t.Fatalf("first row after second event: locked %v supersedes %q", first.Locked, first.Supersedes)
		}
		if second.FromSeq != first.FromSeq {
			t.Fatalf("from_seq = %d, want prev.FromSeq %d", second.FromSeq, first.FromSeq)
		}
		// The cut: to_seq is the last folded middle row, to_seq+1 is the first
		// kept tail row (no gap) — unless nothing followed the cut.
		if second.ToSeq < 1 {
			t.Fatalf("to_seq = %d", second.ToSeq)
		}
		if second.ToSeq+1 <= len(turns) {
			// The first turn after to_seq must appear in the emitted history
			// verbatim (it is the kept tail's first row).
			want := turns[second.ToSeq] // index seq-1 == to_seq
			found := false
			for _, h := range res.History {
				if h.Seq == want.Seq && h.Content == want.Content {
					found = true
				}
			}
			if !found {
				t.Fatalf("to_seq+1 row (seq %d) not the first kept tail row: history seqs %v", want.Seq, histSeqs(res.History))
			}
		}
		if st.sessionVersion != 2 {
			t.Fatalf("compact_version = %d, want 2", st.sessionVersion)
		}
		if second.Kind != "summary" || second.InputHash == "" || second.CacheKey != "" {
			t.Fatalf("second row fields: kind=%q input=%q cache=%q", second.Kind, second.InputHash, second.CacheKey)
		}
	}
	if eventRows < 2 {
		t.Fatalf("only %d events fired in 60 turns", eventRows)
	}
}

func histSeqs(turns []Turn) []int {
	out := make([]int, 0, len(turns))
	for _, t := range turns {
		out = append(out, t.Seq)
	}
	return out
}

// ---- B1: recycles do not make compact_version regress ----------------------

func TestEventAfterRecycleVersionsDoNotRegress(t *testing.T) {
	st := &fakeStore{}
	sum := &fakeSummarizer{script: []scripted{
		{text: "## 当前状态\n第一版摘要"},
		{text: "## 当前状态\n第二版摘要"},
		{text: "## 当前状态\n第三版摘要"},
	}}
	c := newEventCompactor(st, sum, 500)

	turns := chat(20, 200) // first event: row v1, compact_version 1
	res, err := c.Prepare(context.Background(), "session:recycle", turns, false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if res.Version != 1 || res.LockedRowVersion != 1 {
		t.Fatalf("first event = Version %d row %d", res.Version, res.LockedRowVersion)
	}

	// One recycle: compact_version 1 -> 2; the locked row stays v1.
	st.sessionVersion++
	turns = append(turns, chat(20, 200)[0]) // seq 21
	turns = append(turns, chat(21, 200)[20])
	res, err = c.Prepare(context.Background(), "session:recycle", turns, true, "")
	if err != nil {
		t.Fatalf("Prepare after first recycle: %v", err)
	}
	if res.Version != 3 || res.LockedRowVersion != 2 || st.sessionVersion != 3 {
		t.Fatalf("after one recycle: Version %d row %d session %d, want 3/2/3", res.Version, res.LockedRowVersion, st.sessionVersion)
	}

	// Two more recycles (sv 3 -> 5) and two events: rows v3 / compact 6, v4 / 7.
	st.sessionVersion += 2 // sv = 5
	turns = append(turns, turn(22, "user", strings.Repeat("内容", 200)))
	res, err = c.Prepare(context.Background(), "session:recycle", turns, true, "")
	if err != nil {
		t.Fatalf("Prepare after two recycles: %v", err)
	}
	if res.Version != 6 || res.LockedRowVersion != 3 || st.sessionVersion != 6 {
		t.Fatalf("after two recycles: Version %d row %d session %d, want 6/3/6", res.Version, res.LockedRowVersion, st.sessionVersion)
	}
	if res.Version < res.LockedRowVersion {
		t.Fatalf("compact_version %d regressed below row version %d", res.Version, res.LockedRowVersion)
	}
	turns = append(turns, turn(23, "assistant", strings.Repeat("内容", 200)))
	res, err = c.Prepare(context.Background(), "session:recycle", turns, true, "")
	if err != nil {
		t.Fatalf("Prepare again: %v", err)
	}
	if res.Version != 7 || res.LockedRowVersion != 4 || st.sessionVersion != 7 {
		t.Fatalf("second event after recycles: Version %d row %d session %d, want 7/4/7", res.Version, res.LockedRowVersion, st.sessionVersion)
	}
	// compact_version never went backwards across the whole sequence.
	if res.Version < res.LockedRowVersion {
		t.Fatalf("Version %d < row %d", res.Version, res.LockedRowVersion)
	}
}

// ---- B2: legacy tail adopted before an event ------------------------------

func TestEventLegacyTailAdoptedBeforeEvent(t *testing.T) {
	st := &fakeStore{
		rows: []Summary{
			{ID: "conversation_summary:old", FromSeq: 1, ToSeq: 10, Content: "legacy locked", Model: "m",
				Version: 1, Locked: true, LockedSlot: "session:t", Kind: "legacy"},
			{ID: "conversation_summary:tail", FromSeq: 11, ToSeq: 30, Content: "legacy tail", Model: "m",
				Kind: "legacy", Locked: false, Version: 0},
		},
		sessionVersion: 1,
	}
	sum := &fakeSummarizer{}
	c := newEventCompactor(st, sum, 5000)

	// Within budget: send the tail as-is; no write, no adoption.
	turns := chat(34, 60) // seq 1..34; tail covers to_seq 30, so 31..34 are tail rows
	res, err := c.Prepare(context.Background(), "session:t", turns, false, "")
	if err != nil {
		t.Fatalf("Prepare under budget: %v", err)
	}
	if st.adoptCalls != 0 || len(st.rows) != 2 {
		t.Fatalf("under budget: adoptCalls=%d rows=%d, want 0/2", st.adoptCalls, len(st.rows))
	}
	if res.Skipped != true {
		t.Fatalf("under budget: Skipped = %v", res.Skipped)
	}
	if res.Summary.ID != "conversation_summary:tail" || res.LockedRowVersion != 1 {
		t.Fatalf("under budget: summary %q rowver %d (want tail / old locked version 1)", res.Summary.ID, res.LockedRowVersion)
	}
	if len(res.History) != 4 || res.History[0].Seq != 31 || res.History[3].Seq != 34 {
		t.Fatalf("under budget history = %v, want 31..34", histSeqs(res.History))
	}

	// Over budget / force: adopt the tail first, then run the event. Turns 31..34
	// are large enough that after the tail (to_seq 30) the candidate still
	// exceeds the budget, so the event folds instead of locking a stub row.
	for i := 30; i < 34; i++ {
		turns[i] = turn(turns[i].Seq, turns[i].Role, strings.Repeat("字", 600))
	}
	sum = &fakeSummarizer{script: []scripted{{text: "## 当前状态\n补锁后摘要"}}}
	c.Summarizer = sum
	c.Budget = 1000
	before := len(st.rows)
	res, err = c.Prepare(context.Background(), "session:t", turns, true, "")
	if err != nil {
		t.Fatalf("Prepare(force): %v", err)
	}
	if st.adoptCalls != 1 {
		t.Fatalf("adoptCalls = %d, want 1", st.adoptCalls)
	}
	if len(st.rows) != before+1 {
		t.Fatalf("rows after event = %d, want %d", len(st.rows), before+1)
	}
	// The adopted tail is row 2: its version became 2 (MaxVersion+1) and kind
	// stayed legacy; the new event row is version 3 and locked, so the tail is
	// unlocked again by the event. compact_version ended at 3 (adopt 1->2,
	// event 2->3).
	tail := st.rows[1]
	if tail.Version != 2 || tail.Kind != "legacy" || tail.Locked {
		t.Fatalf("adopted tail after event = %+v", tail)
	}
	if st.rows[0].Locked {
		t.Fatalf("old locked row still locked")
	}
	eventRow := st.rows[2]
	if eventRow.Version != 3 || eventRow.Kind != "summary" || !eventRow.Locked {
		t.Fatalf("event row = v%d kind %q locked %v", eventRow.Version, eventRow.Kind, eventRow.Locked)
	}
	if res.Version != 3 || res.LockedRowVersion != 3 {
		t.Fatalf("result = Version %d row %d, want 3/3", res.Version, res.LockedRowVersion)
	}
	if st.sessionVersion != 3 {
		t.Fatalf("session compact_version = %d, want 3", st.sessionVersion)
	}
}

// ---- US11 / F3: fallback locks and cools down -----------------------------

func TestEventFallbackLocksAndCoolsDown(t *testing.T) {
	st := &fakeStore{}
	failing := &fnSummarizer{fn: func(req Request) (string, error) {
		if req.Shrink > 0 {
			return truncateRunes(req.Previous, req.Shrink), nil
		}
		return "", errors.New("model down")
	}}
	now := time.Now()
	c := newEventCompactor(st, failing, 500)
	c.Now = func() time.Time { return now }

	turns := chat(12, 200)
	res, err := c.Prepare(context.Background(), "session:cool", turns, false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if !res.Fallback || !res.Locked || res.Version != 1 || res.LockedRowVersion != 1 {
		t.Fatalf("fallback event result = Fallback %v Locked %v Version %d row %d", res.Fallback, res.Locked, res.Version, res.LockedRowVersion)
	}
	if len(st.rows) != 1 || st.rows[0].Model != "fallback" || st.rows[0].Kind != "summary" {
		t.Fatalf("fallback row = %+v", st.rows[0])
	}
	if c.paused() <= 0 {
		t.Fatalf("cooldown not entered after both models failed")
	}

	// Inside the cooldown: over budget again; no model call, still locks.
	modelCalls := len(failing.calls) // main model retry was attempted; record count
	turns = append(turns, turn(13, "user", strings.Repeat("内容", 400)), turn(14, "assistant", strings.Repeat("内容", 400)))
	res, err = c.Prepare(context.Background(), "session:cool", turns, false, "")
	if err != nil {
		t.Fatalf("Prepare in cooldown: %v", err)
	}
	if len(failing.calls) != modelCalls {
		t.Fatalf("model called during cooldown: %d -> %d", modelCalls, len(failing.calls))
	}
	if !res.Fallback || res.Version != 2 || res.LockedRowVersion != 2 || len(st.rows) != 2 {
		t.Fatalf("cooldown event: Fallback %v Version %d row %d rows %d", res.Fallback, res.Version, res.LockedRowVersion, len(st.rows))
	}
	// Cooldown was not extended by the cooldown-path event.
	if d := c.paused(); d > cooldownBase+time.Second {
		t.Fatalf("cooldown grew during cooldown-path event: %s", d)
	}

	// After the cooldown expires, the model is called again.
	now = now.Add(cooldownMax + time.Second)
	turns = append(turns, turn(15, "user", strings.Repeat("内容", 400)), turn(16, "assistant", strings.Repeat("内容", 400)))
	res, err = c.Prepare(context.Background(), "session:cool", turns, false, "")
	if err != nil {
		t.Fatalf("Prepare after cooldown: %v", err)
	}
	if len(failing.calls) == modelCalls {
		t.Fatalf("model not called after cooldown expiry")
	}
	if res.Version < 3 {
		t.Fatalf("Version after cooldown = %d, want >= 3", res.Version)
	}
}

// ---- US11: lock write failure degrades to turn-count truncation ------------

func TestEventLockFailureDegradesToTurnCount(t *testing.T) {
	st := &fakeStore{lockErr: errors.New("db gone")}
	sum := &fakeSummarizer{script: []scripted{{text: "## 当前状态\n摘要"}}}
	c := newEventCompactor(st, sum, 500)
	c.FallbackTurns = 4

	turns := chat(12, 200)
	res, err := c.Prepare(context.Background(), "session:fail", turns, false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if !res.Truncated {
		t.Fatalf("Truncated = false")
	}
	if len(res.History) != c.fallbackTurns() {
		t.Fatalf("History = %d rows, want fallbackTurns %d", len(res.History), c.fallbackTurns())
	}
	if res.Version != 0 || res.Summary.Content != "" {
		t.Fatalf("Version = %d digest = %q, want unchanged progress", res.Version, res.Summary.Content)
	}
	if res.LockedRowVersion != 0 || len(st.rows) != 0 {
		t.Fatalf("row written on failure: rowver %d rows %d", res.LockedRowVersion, len(st.rows))
	}
	if !strings.Contains(res.Note, "摘要写不进库") {
		t.Fatalf("Note = %q", res.Note)
	}
}

// ---- Q8/US14: CAS conflict handling ----------------------------------------

func TestEventCASConflictReadsAndSends(t *testing.T) {
	t.Run("other writer fits: read and send, no model call", func(t *testing.T) {
		st := &fakeStore{sessionVersion: 1}
		st.rows = []Summary{{ID: "conversation_summary:v1", FromSeq: 1, ToSeq: 10, Content: "first", Model: "m",
			Version: 1, Locked: true, LockedSlot: "session:t", Kind: "summary"}}
		sum := &fakeSummarizer{script: []scripted{{text: "## 当前状态\n模型不该被调用"}}}
		c := newEventCompactor(st, sum, 2000)
		// Other terminal writes v2 (compact_version 2, to_seq covering most
		// of the history) before our LockVersion runs.
		st.conflictOnce = true
		st.onConflict = func(s *fakeStore) {
			s.rows[0].Locked = false
			s.rows = append(s.rows, Summary{ID: "conversation_summary:v2", FromSeq: 1, ToSeq: 20, Content: "other terminal", Model: "m",
				Version: 2, Locked: true, LockedSlot: "session:t", Kind: "summary"})
			s.sessionVersion = 2
		}
		// Turns 11..20 are large enough that the first attempt must fold (not a
		// stub-only lock); once v2 (to_seq 20) exists only the small 21..22 remain.
		turns := make([]Turn, 0, 22)
		for seq := 1; seq <= 22; seq++ {
			content := "旧"
			switch {
			case seq >= 11 && seq <= 20:
				content = strings.Repeat("字", 600)
			case seq >= 21:
				content = "小"
			}
			role := "user"
			if seq%2 == 0 {
				role = "assistant"
			}
			turns = append(turns, turn(seq, role, content))
		}
		res, err := c.Prepare(context.Background(), "session:t", turns, true, "")
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		if len(sum.calls) != 1 {
			t.Fatalf("summarizer calls = %d, want 1 (one attempt before the conflict, none after)", len(sum.calls))
		}
		if !res.Conflict || res.ConflictFrom != 1 || res.ConflictTo != 2 {
			t.Fatalf("Conflict %v from %d to %d, want true 1->2", res.Conflict, res.ConflictFrom, res.ConflictTo)
		}
		if res.Version != 2 || res.LockedRowVersion != 2 || res.Summary.Content != "other terminal" {
			t.Fatalf("result = Version %d row %d content %q", res.Version, res.LockedRowVersion, res.Summary.Content)
		}
		if res.Note != "另一终端已完成压缩" {
			t.Fatalf("Note = %q", res.Note)
		}
		// The conflict result must not be overwritten by this event's local
		// newRow/folded values: After is the estimate of the row we send, and
		// no fallback/pause/watermark suffix leaks in.
		cur, found, _ := st.LockedSummary(context.Background(), "session:t")
		if !found {
			t.Fatal("no locked row after conflict")
		}
		if want := eventEstimate(cur, turns); res.After != want {
			t.Fatalf("After = %d, want eventEstimate(cur) = %d", res.After, want)
		}
		if res.Fallback || res.Paused != 0 {
			t.Fatalf("conflict result carries local ladder state: Fallback %v Paused %v", res.Fallback, res.Paused)
		}
		if len(st.rows) != 2 {
			t.Fatalf("rows = %d, the conflicting write must not land", len(st.rows))
		}
	})

	t.Run("other writer still over budget: retry once, then succeed", func(t *testing.T) {
		st := &fakeStore{sessionVersion: 1}
		st.rows = []Summary{{ID: "conversation_summary:v1", FromSeq: 1, ToSeq: 10, Content: "first", Model: "m",
			Version: 1, Locked: true, LockedSlot: "session:t", Kind: "summary"}}
		sum := &fakeSummarizer{script: []scripted{
			{text: "## 当前状态\n第一次尝试"},
			{text: "## 当前状态\n重试成功"},
		}}
		c := newEventCompactor(st, sum, 500)
		st.conflictOnce = true
		st.onConflict = func(s *fakeStore) {
			s.rows[0].Locked = false
			s.rows = append(s.rows, Summary{ID: "conversation_summary:v2", FromSeq: 1, ToSeq: 10, Content: "other terminal", Model: "m",
				Version: 2, Locked: true, LockedSlot: "session:t", Kind: "summary"})
			s.sessionVersion = 2
		}
		turns := chat(30, 200)
		res, err := c.Prepare(context.Background(), "session:t", turns, true, "")
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		if len(sum.calls) != 2 {
			t.Fatalf("summarizer calls = %d, want 2 (one failed attempt, one retry)", len(sum.calls))
		}
		if res.Conflict {
			t.Fatalf("Conflict still set after a successful retry: %+v", res)
		}
		if res.Version != 3 || res.LockedRowVersion != 3 || st.sessionVersion != 3 {
			t.Fatalf("after retry: Version %d row %d session %d, want 3/3/3", res.Version, res.LockedRowVersion, st.sessionVersion)
		}
		row := st.rows[len(st.rows)-1]
		if row.Version != 3 || row.Supersedes != "conversation_summary:v2" {
			t.Fatalf("retry row = v%d supersedes %q", row.Version, row.Supersedes)
		}
	})

	t.Run("retry conflicts again: stop and send current locked row", func(t *testing.T) {
		st := &fakeStore{sessionVersion: 1}
		st.rows = []Summary{{ID: "conversation_summary:v1", FromSeq: 1, ToSeq: 10, Content: "first", Model: "m",
			Version: 1, Locked: true, LockedSlot: "session:t", Kind: "summary"}}
		sum := &fakeSummarizer{script: []scripted{
			{text: "## 当前状态\n第一次尝试"},
			{text: "## 当前状态\n重试尝试"},
		}}
		c := newEventCompactor(st, sum, 500)
		st.conflictOnce = true
		// After the first conflict, leave conflictOnce on (set again by the
		// test's LockVersion? We re-arm it right before the retry using the
		// onConflict hook).
		st.onConflict = func(s *fakeStore) {
			s.rows[0].Locked = false
			s.rows = append(s.rows, Summary{ID: "conversation_summary:v2", FromSeq: 1, ToSeq: 10, Content: "other terminal", Model: "m",
				Version: 2, Locked: true, LockedSlot: "session:t", Kind: "summary"})
			s.sessionVersion = 2
			s.conflictOnce = true // arm again for the retry
			s.onConflict = func(s *fakeStore) {
				s.sessionVersion = 3 // a recycle happened meanwhile, locked row stays v2
			}
		}
		turns := chat(30, 200)
		res, err := c.Prepare(context.Background(), "session:t", turns, true, "")
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		if len(sum.calls) != 2 {
			t.Fatalf("summarizer calls = %d, want 2 (at most one retry)", len(sum.calls))
		}
		if !res.Conflict {
			t.Fatalf("Conflict not set after the second conflict")
		}
		if res.Version != 3 || res.LockedRowVersion != 2 {
			t.Fatalf("result Version %d row %d, want 3 (compact_version after recycle) / 2 (locked row)", res.Version, res.LockedRowVersion)
		}
		if len(st.rows) != 2 {
			t.Fatalf("rows = %d, no write may land after the second conflict", len(st.rows))
		}
		// The retry's local newRow/folded values must not overwrite the
		// conflict result either.
		if res.Note != "另一终端已完成压缩" {
			t.Fatalf("Note = %q, want 另一终端已完成压缩", res.Note)
		}
		cur, found, _ := st.LockedSummary(context.Background(), "session:t")
		if !found {
			t.Fatal("no locked row after retry conflict")
		}
		if want := eventEstimate(cur, turns); res.After != want {
			t.Fatalf("After = %d, want eventEstimate(cur) = %d", res.After, want)
		}
		if res.Fallback || res.Paused != 0 {
			t.Fatalf("retry conflict result carries local ladder state: Fallback %v Paused %v", res.Fallback, res.Paused)
		}
	})
}

// ---- Q2: --fresh ----------------------------------------------------------

func TestEventFreshFromSeqOneNoPrevious(t *testing.T) {
	st := &fakeStore{
		rows: []Summary{{ID: "conversation_summary:v1", FromSeq: 5, ToSeq: 3, Content: "旧摘要", Model: "m",
			Version: 1, Locked: true, LockedSlot: "session:t", Kind: "summary",
			StubMap: []Stub{{Seq: 2, Text: "OLD-STUB"}}}},
		sessionVersion: 1,
	}
	sum := &lazySummarizer{reply: func(req Request) string {
		if req.Previous != "" {
			t.Errorf("PrepareFresh sent Previous = %q, want empty", req.Previous)
		}
		return "## 当前状态\n全新摘要"
	}}
	c := newEventCompactor(st, sum, 1000)
	c.ToolStubRunes = 2500
	c.ToolKeepTurns = 1

	// seq 2 and 4 are 3000-rune tool rows: with ToolStubRunes 2500 and
	// ToolKeepTurns 1 both are stubbable, ignoring the old map's OLD-STUB.
	turns := make([]Turn, 0, 6)
	for seq := 1; seq <= 6; seq++ {
		role := "user"
		content := fmt.Sprintf("轮 %d", seq)
		if seq%2 == 0 {
			role = "tool"
			content = strings.Repeat("数", 3000)
		}
		turns = append(turns, turn(seq, role, content))
	}
	res, err := c.PrepareFresh(context.Background(), "session:t", turns, "聚焦", false)
	if err != nil {
		t.Fatalf("PrepareFresh: %v", err)
	}
	if len(st.rows) != 2 {
		t.Fatalf("rows after fresh = %d, want 2", len(st.rows))
	}
	prev := st.rows[0]
	row := st.rows[1]
	if row.FromSeq != 1 {
		t.Fatalf("from_seq = %d, want 1", row.FromSeq)
	}
	if row.Supersedes != prev.ID {
		t.Fatalf("supersedes = %q, want %q", row.Supersedes, prev.ID)
	}
	if row.Kind != "summary" || row.PromptVersion != PromptVersion || row.Focus != "聚焦" {
		t.Fatalf("row kind/prompt/focus = %q/%q/%q", row.Kind, row.PromptVersion, row.Focus)
	}
	if len(row.StubMap) != 2 || row.StubMap[0].Seq != 2 || row.StubMap[1].Seq != 4 {
		t.Fatalf("fresh stub_map = %+v, want recomputed seq 2 and 4", row.StubMap)
	}
	for _, s := range row.StubMap {
		if s.Text == "OLD-STUB" {
			t.Fatalf("fresh merged the old stub map: %+v", row.StubMap)
		}
	}
	if res.Version != res.LockedRowVersion || row.Version == prev.Version {
		t.Fatalf("fresh versions: Version %d row %d (prev row %d)", res.Version, res.LockedRowVersion, prev.Version)
	}
}

// ---- US1: under budget does no work ---------------------------------------

func TestEventUnderBudgetDoesNoWork(t *testing.T) {
	st := &fakeStore{
		rows: []Summary{{ID: "conversation_summary:v1", FromSeq: 1, ToSeq: 10, Content: "digest", Model: "m",
			Version: 1, Locked: true, LockedSlot: "session:t", Kind: "summary", StubMap: []Stub{{Seq: 5, Text: "STUB"}}}},
		sessionVersion: 3, // compact_version differs from row version (B1)
	}
	sum := &fakeSummarizer{}
	ext := &fakeExtractor{}
	c := newEventCompactor(st, sum, 2000)
	c.Extractor = ext

	turns := make([]Turn, 0, 14)
	for seq := 1; seq <= 14; seq++ {
		role := "user"
		if seq%2 == 0 {
			role = "assistant"
		}
		content := fmt.Sprintf("轮 %d", seq)
		turns = append(turns, turn(seq, role, content))
	}
	res, err := c.Prepare(context.Background(), "session:t", turns, false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if !res.Skipped {
		t.Fatalf("Skipped = false")
	}
	if len(sum.calls) != 0 || len(ext.texts) != 0 {
		t.Fatalf("work was done under budget: summarizer %d, extractor %d", len(sum.calls), len(ext.texts))
	}
	if len(st.rows) != 1 || st.lockCalls != 0 || st.adoptCalls != 0 {
		t.Fatalf("writes under budget: rows %d lockCalls %d adoptCalls %d", len(st.rows), st.lockCalls, st.adoptCalls)
	}
	if res.Version != 3 {
		t.Fatalf("Version = %d, want the read compact_version 3 (not the row version 1)", res.Version)
	}
	if res.LockedRowVersion != 1 || res.Kind != "summary" || !res.Locked {
		t.Fatalf("result metadata: row %d kind %q locked %v", res.LockedRowVersion, res.Kind, res.Locked)
	}
	// emit: seq 5 is the frozen stub; seq 11..14 are the tail.
	if len(res.History) != 5 || res.History[0].Seq != 5 || res.History[0].Content != "STUB" {
		t.Fatalf("history = %v, want seq 5 (stub) + 11..14", histSeqs(res.History))
	}
}

// ---- 4.1: stub rows are not truncated -------------------------------------

func TestEventSkipsTruncationOfStubRows(t *testing.T) {
	st := &fakeStore{
		rows: []Summary{{ID: "conversation_summary:v1", FromSeq: 1, ToSeq: 41,
			Content: "digest", Model: "m", Version: 1, Locked: true, LockedSlot: "session:t", Kind: "summary",
			StubMap: []Stub{{Seq: 35, Text: "STUB-35"}}}},
		sessionVersion: 1,
	}
	sum := &fakeSummarizer{}
	c := newEventCompactor(st, sum, 100000)

	turns := make([]Turn, 0, 11)
	for seq := 35; seq <= 45; seq++ {
		turns = append(turns, turn(seq, "user", fmt.Sprintf("text-%d", seq)))
	}
	res, err := c.Prepare(context.Background(), "session:t", turns, false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if !res.Skipped {
		t.Fatalf("Skipped = false")
	}
	if len(res.History) != 5 || res.History[0].Seq != 35 || res.History[0].Content != "STUB-35" {
		t.Fatalf("history = %+v", res.History)
	}
	// Before and After are both eventEstimate(prev, turns): digest + stub + 42..45.
	want := Estimate("digest") + Estimate("STUB-35")
	for seq := 42; seq <= 45; seq++ {
		want += Estimate(fmt.Sprintf("text-%d", seq))
	}
	if res.Before != want || res.After != want {
		t.Fatalf("Before/After = %d/%d, want %d", res.Before, res.After, want)
	}
}

// ---- US12: watermark boundary ---------------------------------------------

func TestWatermarkBoundary(t *testing.T) {
	st := &fakeStore{}
	sum := conventionSummarizer()
	c := newEventCompactor(st, sum, 10000)
	c.WatermarkPercent = 50

	turns := eventChat(40, 900) // 300 tokens per turn: 12000 > 10000
	res, err := c.Prepare(context.Background(), "session:wm", turns, false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if res.Watermark != 50 {
		t.Fatalf("Watermark = %d, want 50", res.Watermark)
	}
	if st.rows[0].WatermarkPct != 50 {
		t.Fatalf("row watermark_pct = %d", st.rows[0].WatermarkPct)
	}
	if res.After > 5000 {
		if !strings.Contains(res.Note, "已压缩但仍高于安全水位") {
			t.Fatalf("after = %d > 5000 without the note (note %q)", res.After, res.Note)
		}
	}

	// WatermarkPercent 0 resolves to the default 60.
	c2 := newEventCompactor(&fakeStore{}, sum, 10000)
	if c2.watermarkPercent() != DefaultWatermarkPercent || c2.watermark() != 6000 {
		t.Fatalf("default watermark = %d%% -> %d, want 60%% -> 6000", c2.watermarkPercent(), c2.watermark())
	}
}

// ---- US12: legacy mode unchanged ------------------------------------------

func TestLegacyModeUnchanged(t *testing.T) {
	st := &fakeStore{}
	sum := &fakeSummarizer{script: []scripted{{text: "## 当前状态\n旧式摘要"}}}
	c := newCompactor(st, sum, 500) // newCompactor sets ModeLegacy
	if c.mode() != ModeLegacy {
		t.Fatalf("mode = %q, want legacy", c.mode())
	}
	turns := chat(20, 200)
	res, err := c.Prepare(context.Background(), "session:legacy", turns, false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(st.appends) != 1 || len(st.rows) != 1 {
		t.Fatalf("appends = %d rows = %d, want 1", len(st.appends), len(st.rows))
	}
	if st.lockCalls != 0 || st.adoptCalls != 0 {
		t.Fatalf("legacy called event-mode writers: lock %d adopt %d", st.lockCalls, st.adoptCalls)
	}
	if st.sessionVersion != 0 || res.Version != 0 || res.Locked || res.LockedRowVersion != 0 {
		t.Fatalf("legacy versions: session %d Version %d Locked %v rowver %d", st.sessionVersion, res.Version, res.Locked, res.LockedRowVersion)
	}
	if st.appends[0].Locked {
		t.Fatalf("legacy AppendSummary wrote a locked row")
	}
	if res.Kind != "" {
		t.Fatalf("legacy Kind = %q", res.Kind)
	}
}

// ---- failure paths F1 / F1b -----------------------------------------------

func TestEventReadFailureSendsUncompacted(t *testing.T) {
	st := &fakeStore{lockReadErr: errors.New("db away")}
	sum := &fakeSummarizer{}
	c := newEventCompactor(st, sum, 10)
	turns := chat(5, 100)
	res, err := c.Prepare(context.Background(), "session:readfail", turns, false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if !res.Skipped || res.Version != 0 || res.Locked {
		t.Fatalf("result = Skipped %v Version %d Locked %v", res.Skipped, res.Version, res.Locked)
	}
	if len(res.History) != len(turns) {
		t.Fatalf("History = %d, want all %d turns", len(res.History), len(turns))
	}
	if res.Note != "读取锁定版本失败，按未压缩处理" {
		t.Fatalf("Note = %q", res.Note)
	}
	if len(st.rows) != 0 || st.lockCalls != 0 {
		t.Fatalf("writes after read failure: rows %d lockCalls %d", len(st.rows), st.lockCalls)
	}
}

func TestEventAdoptFailureSendsCurrentVersion(t *testing.T) {
	st := &fakeStore{
		rows: []Summary{
			{ID: "conversation_summary:old", FromSeq: 1, ToSeq: 10, Content: "old locked", Version: 1, Locked: true, Kind: "legacy"},
			{ID: "conversation_summary:tail", FromSeq: 11, ToSeq: 30, Content: "tail", Kind: "legacy"},
		},
		sessionVersion: 1,
		adoptErr:       errors.New("transaction broke"),
	}
	sum := &fakeSummarizer{}
	c := newEventCompactor(st, sum, 10) // over budget: tail rows 31..34 = 80 tokens
	turns := chat(34, 60)
	res, err := c.Prepare(context.Background(), "session:adoptfail", turns, false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if !res.Skipped || len(st.rows) != 2 || st.adoptCalls != 1 {
		t.Fatalf("adopt failure: Skipped %v rows %d adoptCalls %d", res.Skipped, len(st.rows), st.adoptCalls)
	}
	if res.Note != "legacy 尾行补锁失败，本轮未压缩" {
		t.Fatalf("Note = %q", res.Note)
	}
	if res.LockedRowVersion != 1 {
		t.Fatalf("LockedRowVersion = %d, want old locked version 1", res.LockedRowVersion)
	}
}
