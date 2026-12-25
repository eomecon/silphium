package compact

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/core"
)

// ---- fakes ----------------------------------------------------------------

// fakeStore keeps the summary chain in memory and can fail the write, which is
// the rung the ladder needs to reach on purpose.
type fakeStore struct {
	rows      []Summary
	next      int
	appendErr error
	appends   []Summary

	// event-mode state (design 7.1): sessionVersion is session.compact_version.
	sessionVersion int
	// Failure injection for the event path.
	lockErr      error // LockVersion fails with this (unless conflictOnce fires)
	adoptErr     error // AdoptLegacyTail fails with this
	unlockErr    error // LockVersion fails before writing (unlock step)
	lockReadErr  error // LockedSummary read fails
	conflictOnce bool  // next LockVersion behaves as a CAS conflict (other terminal won)
	onConflict   func(*fakeStore)
	// counters for inspecting calls
	lockCalls  int
	adoptCalls int
}

func (s *fakeStore) LatestSummary(context.Context, string) (Summary, bool, error) {
	if len(s.rows) == 0 {
		return Summary{}, false, nil
	}
	return s.rows[len(s.rows)-1], true, nil
}

func (s *fakeStore) AppendSummary(_ context.Context, _ string, sum Summary) (Summary, error) {
	if s.appendErr != nil {
		return Summary{}, s.appendErr
	}
	s.next++
	sum.ID = fmt.Sprintf("conversation_summary:%d", s.next)
	sum.Locked = false
	s.rows = append(s.rows, sum)
	s.appends = append(s.appends, sum)
	return sum, nil
}

// lockedRow returns the index of the single locked row, or -1.
func (s *fakeStore) lockedRow() int {
	for i := len(s.rows) - 1; i >= 0; i-- {
		if s.rows[i].Locked {
			return i
		}
	}
	return -1
}

// legacyTail returns the index of the newest legacy tail (locked=false,
// Version==0, Kind=="legacy"), or -1.
func (s *fakeStore) legacyTail() int {
	best := -1
	for i := len(s.rows) - 1; i >= 0; i-- {
		r := s.rows[i]
		if r.Locked || r.Version != 0 || r.Kind != "legacy" {
			continue
		}
		if best == -1 || r.ToSeq > s.rows[best].ToSeq {
			best = i
		}
	}
	return best
}

// lockedRowCount counts rows currently marked locked.
func (s *fakeStore) lockedRowCount() int {
	n := 0
	for _, r := range s.rows {
		if r.Locked {
			n++
		}
	}
	return n
}

// LockedSummary implements the B2 rule: the locked row and the legacy tail
// compete on to_seq; the tail wins when it is newer (or there is no locked
// row), with LegacyTailPending set and LockedBaseVersion carrying the locked
// row's version.
func (s *fakeStore) LockedSummary(_ context.Context, _ string) (Summary, bool, error) {
	if s.lockReadErr != nil {
		return Summary{}, false, s.lockReadErr
	}
	li := s.lockedRow()
	ti := s.legacyTail()
	if ti >= 0 && (li < 0 || s.rows[ti].ToSeq > s.rows[li].ToSeq) {
		out := s.rows[ti]
		out.LegacyTailPending = true
		if li >= 0 {
			out.LockedBaseVersion = s.rows[li].Version
		}
		return out, true, nil
	}
	if li >= 0 {
		out := s.rows[li]
		out.LockedBaseVersion = out.Version
		return out, true, nil
	}
	return Summary{}, false, nil
}

func (s *fakeStore) LegacyTail(_ context.Context, _ string) (Summary, bool, error) {
	ti := s.legacyTail()
	if ti < 0 {
		return Summary{}, false, nil
	}
	return s.rows[ti], true, nil
}

func (s *fakeStore) AdoptLegacyTail(_ context.Context, _ string, expectLockedVersion, expectSessionVersion int) (LockResult, bool, error) {
	s.adoptCalls++
	if s.adoptErr != nil {
		return LockResult{}, false, s.adoptErr
	}
	if s.sessionVersion != expectSessionVersion {
		return LockResult{}, false, ErrRecycleConflict
	}
	li := s.lockedRow()
	ti := s.legacyTail()
	if ti < 0 || (li >= 0 && s.rows[ti].ToSeq <= s.rows[li].ToSeq) {
		return LockResult{}, false, nil
	}
	if li >= 0 && s.rows[li].Version != expectLockedVersion {
		return LockResult{}, false, ErrLockConflict
	}
	if li < 0 && expectLockedVersion != 0 {
		return LockResult{}, false, ErrLockConflict
	}
	mx := 0
	for _, r := range s.rows {
		if r.Version > mx {
			mx = r.Version
		}
	}
	if li >= 0 {
		s.rows[li].Locked = false
		s.rows[li].LockedSlot = ""
	}
	s.rows[ti].Locked = true
	s.rows[ti].Version = mx + 1
	s.rows[ti].LockedSlot = "session:t"
	s.rows[ti].LockedAt = time.Now()
	s.sessionVersion++
	return LockResult{Row: s.rows[ti], CompactVersion: s.sessionVersion}, true, nil
}

func (s *fakeStore) LockVersion(_ context.Context, _ string, req LockRequest) (LockResult, error) {
	s.lockCalls++
	if s.unlockErr != nil {
		return LockResult{}, s.unlockErr
	}
	if s.lockErr != nil {
		return LockResult{}, s.lockErr
	}
	if s.conflictOnce {
		s.conflictOnce = false
		if s.onConflict != nil {
			s.onConflict(s)
		}
		return LockResult{}, ErrLockConflict
	}
	if s.sessionVersion != req.ExpectSessionVersion {
		return LockResult{}, ErrRecycleConflict
	}
	li := s.lockedRow()
	if li >= 0 && s.rows[li].Version != req.ExpectedVersion {
		return LockResult{}, ErrLockConflict
	}
	if li < 0 && (req.ExpectedVersion != 0 || req.ExpectUnlock != 0) {
		return LockResult{}, ErrLockConflict
	}
	if li >= 0 && req.ExpectUnlock != 1 {
		return LockResult{}, ErrLockConflict
	}
	mx := 0
	for _, r := range s.rows {
		if r.Version > mx {
			mx = r.Version
		}
	}
	if li >= 0 {
		s.rows[li].Locked = false
		s.rows[li].LockedSlot = ""
	}
	row := req.New
	s.next++
	row.ID = fmt.Sprintf("conversation_summary:%d", s.next)
	row.Version = mx + 1
	row.Locked = true
	row.LockedSlot = "session:t"
	row.LockedAt = time.Now()
	if row.Kind == "stub" {
		row.InputHash = ""
		row.CacheKey = ""
	}
	if row.StubMap == nil {
		row.StubMap = []Stub{}
	}
	s.rows = append(s.rows, row)
	s.sessionVersion++
	return LockResult{Row: row, CompactVersion: s.sessionVersion}, nil
}

func (s *fakeStore) SessionVersion(context.Context, string) (SessionVersion, error) {
	return SessionVersion{CompactVersion: s.sessionVersion}, nil
}

type scripted struct {
	text string
	err  error
}

// fakeSummarizer answers from a script and records every request. When the
// script runs out it answers with a short structured summary, so a test only
// scripts the calls it cares about.
type fakeSummarizer struct {
	script []scripted
	calls  []Request
}

func (f *fakeSummarizer) Summarize(_ context.Context, req Request) (string, error) {
	f.calls = append(f.calls, req)
	if len(f.script) > 0 {
		next := f.script[0]
		f.script = f.script[1:]
		return next.text, next.err
	}
	return "#summary: " + req.Transcript, nil
}

// ---- helpers --------------------------------------------------------------

func turn(seq int, role, content string) Turn {
	return Turn{ID: fmt.Sprintf("turn:%d", seq), Seq: seq, Role: role, Content: content}
}

// chat is a conversation of n turns, alternating user and assistant, each of
// size runes.
func chat(n, runes int) []Turn {
	out := make([]Turn, 0, n)
	for i := 0; i < n; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		out = append(out, turn(i+1, role, strings.Repeat("字", runes)))
	}
	return out
}

// newCompactor builds a legacy-mode compactor: the existing tests all cover
// the progressive path, which is what ModeLegacy reproduces.
func newCompactor(store Store, sum Summarizer, budget int) *Compactor {
	return &Compactor{
		Store:      store,
		Summarizer: sum,
		MainModel:  "main-model",
		Model:      "small-model",
		Budget:     budget,
		Mode:       ModeLegacy,
	}
}

// newEventCompactor builds an event-mode compactor for the event tests.
func newEventCompactor(store Store, sum Summarizer, budget int) *Compactor {
	return &Compactor{
		Store:      store,
		Summarizer: sum,
		MainModel:  "main-model",
		Model:      "small-model",
		Budget:     budget,
	}
}

// ---- estimate and trigger -------------------------------------------------

func TestEstimateIsRuneBased(t *testing.T) {
	cases := map[string]int{"": 0, "a": 1, "abc": 1, "abcd": 2, "中文": 1, "中文字": 1, "中文字符": 2}
	for text, want := range cases {
		if got := Estimate(text); got != want {
			t.Fatalf("Estimate(%q) = %d, want %d", text, got, want)
		}
	}
}

func TestUnderBudgetIsSkipped(t *testing.T) {
	store := &fakeStore{}
	sum := &fakeSummarizer{}
	// Ten turns of 30 runes each: 100 estimated tokens, budget 120.
	c := newCompactor(store, sum, 120)
	turns := chat(10, 30)

	res, err := c.Prepare(context.Background(), "session:t", turns, false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if !res.Skipped {
		t.Fatal("a context inside the budget must not be compacted")
	}
	if len(sum.calls) != 0 || len(store.rows) != 0 {
		t.Fatal("no model call and no summary row when the budget is not exceeded")
	}
	if len(res.History) != len(turns) {
		t.Fatalf("history = %d turns, want all %d", len(res.History), len(turns))
	}
}

func TestOverBudgetCompactsBackInsideTheBudget(t *testing.T) {
	store := &fakeStore{}
	sum := &fakeSummarizer{script: []scripted{{text: strings.Repeat("摘", 300)}}}
	// Ten turns of 300 runes each: 1000 estimated tokens against a 500 budget.
	c := newCompactor(store, sum, 500)

	res, err := c.Prepare(context.Background(), "session:t", chat(10, 300), false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if res.Turns == 0 || len(store.rows) != 1 {
		t.Fatalf("want one summary row, got %d rows, %d summarized turns", len(store.rows), res.Turns)
	}
	if res.After > c.TokenBudget() {
		t.Fatalf("after compaction %d tokens still exceeds the %d budget", res.After, c.TokenBudget())
	}
	if res.After >= res.Before {
		t.Fatalf("compaction did not shrink the context: %d -> %d", res.Before, res.After)
	}
	if res.CutSeq != res.History[0].Seq {
		t.Fatalf("CutSeq = %d, but the first kept turn is seq %d", res.CutSeq, res.History[0].Seq)
	}
	if res.ToSeq != res.CutSeq-1 {
		t.Fatalf("summary ends at seq %d, first kept is seq %d: the chain has a hole", res.ToSeq, res.CutSeq)
	}
}

// ---- tool trimming --------------------------------------------------------

func TestOldToolOutputIsStubbedShortAndRecentOnesKept(t *testing.T) {
	store := &fakeStore{}
	sum := &fakeSummarizer{}
	c := newCompactor(store, sum, 900)
	c.ToolKeepTurns = 2

	turns := []Turn{
		turn(1, "user", strings.Repeat("问", 100)),
		turn(2, "assistant", "执行"),
		turn(3, "tool", strings.Repeat("长", 2000)), // old + long: stubbed
		turn(4, "tool", "短输出"),                     // old + short: kept
		turn(5, "user", strings.Repeat("再问", 100)),
		turn(6, "assistant", "执行"),
		turn(7, "tool", strings.Repeat("新", 2000)), // within keep window: kept
		turn(8, "user", "好"),
	}

	res, err := c.Prepare(context.Background(), "session:t", turns, false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if res.Trimmed != 1 {
		t.Fatalf("trimmed %d tool results, want 1", res.Trimmed)
	}
	if len(sum.calls) != 0 {
		t.Fatal("trimming to fit must not call the summary model")
	}
	if !strings.Contains(res.History[2].Content, "工具输出已省略 2000 字符") {
		t.Fatalf("old long tool output was not stubbed: %q", res.History[2].Content)
	}
	if res.History[3].Content != "短输出" {
		t.Fatalf("a short tool result must be left alone, got %q", res.History[3].Content)
	}
	if !strings.HasPrefix(res.History[6].Content, "新") {
		t.Fatalf("a tool result inside the keep window must stay verbatim, got %q", res.History[6].Content[:6])
	}
}

func TestTrimmingAloneCanBeEnough(t *testing.T) {
	store := &fakeStore{}
	sum := &fakeSummarizer{}
	c := newCompactor(store, sum, 400)
	c.ToolKeepTurns = 2

	// The tool dump alone is 900 tokens; after the stub the window fits.
	turns := []Turn{
		turn(1, "user", "做点事"),
		turn(2, "assistant", "执行"),
		turn(3, "tool", strings.Repeat("x", 2700)),
		turn(4, "user", "继续"),
		turn(5, "assistant", "好"),
	}
	res, err := c.Prepare(context.Background(), "session:t", turns, false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if res.Turns != 0 || len(store.rows) != 0 {
		t.Fatal("trimming was enough; no summary should have been written")
	}
	if res.Trimmed != 1 || res.After > c.TokenBudget() {
		t.Fatalf("trimmed=%d after=%d, want one stub and a context inside 400 tokens", res.Trimmed, res.After)
	}
}

// ---- cut point and rolling ------------------------------------------------

func TestCutPointNeverLandsOnAToolResult(t *testing.T) {
	c := newCompactor(&fakeStore{}, &fakeSummarizer{}, 100) // keep window: 50 tokens
	turns := []Turn{
		turn(1, "user", strings.Repeat("a", 60)),      // 20 tokens, summarized
		turn(2, "assistant", "执行"),                    // 1 token, summarized
		turn(3, "tool", strings.Repeat("b", 120)),     // 40 tokens: the boundary
		turn(4, "user", strings.Repeat("c", 30)),      // 10 tokens, kept
		turn(5, "assistant", strings.Repeat("d", 30)), // 10 tokens, kept
	}
	middle, keep := c.split(turns)
	if len(keep) == 0 || keep[0].Role == "tool" {
		t.Fatalf("cut landed on a tool result: keep starts with %q", keep[0].Role)
	}
	// The tool result must travel with the call it answers, in the same half.
	if len(middle) != 3 || middle[2].Role != "tool" {
		t.Fatalf("the tool result belongs in the summarized half, got middle=%d", len(middle))
	}
	if keep[0].Seq != 4 {
		t.Fatalf("first kept seq = %d, want 4", keep[0].Seq)
	}
}

func TestSecondCompressionStartsAtTheFirstKeptTurn(t *testing.T) {
	store := &fakeStore{}
	sum := &fakeSummarizer{script: []scripted{
		{text: "## 当前任务\n第一版摘要"},
		{text: "## 当前任务\n第二版摘要"},
	}}
	c := newCompactor(store, sum, 500)

	// First pass over seq 1..10 folds 1..8 and keeps 9,10.
	first, err := c.Prepare(context.Background(), "session:t", chat(10, 300), false, "")
	if err != nil {
		t.Fatalf("Prepare 1: %v", err)
	}
	if first.ToSeq == 0 || first.CutSeq == 0 {
		t.Fatalf("first pass did not summarize anything: to=%d cut=%d", first.ToSeq, first.CutSeq)
	}

	// The conversation continues. The turns kept last time (from CutSeq on) are
	// now old enough to fold, and the cut must start there — not after the
	// summary row — or the boundary turns would never be covered.
	all := chat(14, 300)
	second, err := c.Prepare(context.Background(), "session:t", all, false, "")
	if err != nil {
		t.Fatalf("Prepare 2: %v", err)
	}
	if len(sum.calls) != 2 {
		t.Fatalf("second pass made no summarization call: %d calls", len(sum.calls))
	}
	transcript := sum.calls[1].Transcript
	if !strings.Contains(transcript, fmt.Sprintf("seq %d", first.CutSeq)) {
		t.Fatalf("second pass does not include the turn kept last time (seq %d):\n%s", first.CutSeq, transcript)
	}
	if second.FromSeq != first.FromSeq {
		t.Fatalf("rolling summary starts at seq %d, want %d (the whole span)", second.FromSeq, first.FromSeq)
	}
	if second.FromSeq != 1 || second.ToSeq < first.CutSeq {
		t.Fatalf("coverage starts at %d and ends at %d; first kept turn was seq %d", second.FromSeq, second.ToSeq, first.CutSeq)
	}
	if store.rows[1].Supersedes != store.rows[0].ID {
		t.Fatalf("chain link: supersedes = %q, want %q", store.rows[1].Supersedes, store.rows[0].ID)
	}
	if !strings.Contains(sum.calls[1].Previous, "第一版摘要") {
		t.Fatalf("second pass did not carry the previous summary: %q", sum.calls[1].Previous)
	}
	// No hole: every seq from the start to the new to_seq is either in the
	// downloaded transcript or was already summarized... the check that matters
	// is that the second transcript starts exactly at the first kept turn.
	if !strings.Contains(transcript, fmt.Sprintf("seq %d", first.ToSeq+1)) {
		t.Fatalf("second transcript does not start at seq %d:\n%s", first.ToSeq+1, transcript)
	}
}

// ---- failure ladder -------------------------------------------------------

func TestSummarizerFailureRetriesOnTheMainModel(t *testing.T) {
	store := &fakeStore{}
	sum := &fakeSummarizer{script: []scripted{
		{err: errors.New("small model down")},
		{text: "## 当前任务\n主模型写的摘要"},
	}}
	c := newCompactor(store, sum, 500)

	res, err := c.Prepare(context.Background(), "session:t", chat(10, 300), false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(sum.calls) != 2 {
		t.Fatalf("want one retry, got %d calls", len(sum.calls))
	}
	if sum.calls[1].Model != "main-model" {
		t.Fatalf("retry used model %q, want the main model", sum.calls[1].Model)
	}
	if res.Fallback || res.Truncated || res.Paused != 0 {
		t.Fatalf("a successful retry must not leave the ladder: %+v", res)
	}
	if store.rows[0].Model != "main-model" {
		t.Fatalf("summary recorded model %q, want main-model", store.rows[0].Model)
	}
}

func TestBothModelsFailingWritesFallbackThenPauses(t *testing.T) {
	store := &fakeStore{}
	sum := &fakeSummarizer{script: []scripted{
		{err: errors.New("down")},
		{err: errors.New("down too")},
		{text: "## 当前任务\n恢复后的摘要"},
	}}
	c := newCompactor(store, sum, 500)
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	c.Now = func() time.Time { return now }

	res, err := c.Prepare(context.Background(), "session:t", chat(10, 300), false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if !res.Fallback {
		t.Fatal("both models failed; the fallback summary must be used")
	}
	if res.Paused != 30*time.Second {
		t.Fatalf("cooldown = %s, want 30s", res.Paused)
	}
	if len(store.rows) != 1 || !strings.Contains(store.rows[0].Content, "此处省略") {
		t.Fatalf("fallback summary was not stored: %+v", store.rows)
	}
	if !strings.Contains(store.rows[0].Content, "seq 1–") {
		t.Fatalf("fallback summary does not say which range was elided: %q", store.rows[0].Content)
	}

	// While cooling, the model is not called again: the turn-count window is
	// what gets sent, and the reason is reported.
	paused, err := c.Prepare(context.Background(), "session:t", chat(20, 300), false, "")
	if err != nil {
		t.Fatalf("Prepare paused: %v", err)
	}
	if !paused.Truncated || paused.Paused <= 0 {
		t.Fatalf("a turn during cooldown must fall back to truncation: %+v", paused)
	}
	if len(paused.History) != 12 || paused.History[0].Seq != 9 {
		t.Fatalf("truncation window = %d turns starting at seq %d, want the 12 turns after the summary",
			len(paused.History), paused.History[0].Seq)
	}
	if len(sum.calls) != 2 {
		t.Fatalf("the model was called during the cooldown: %d calls", len(sum.calls))
	}
	if !strings.Contains(paused.Note, "按轮数截断") {
		t.Fatalf("truncation was silent: %q", paused.Note)
	}

	// After the pause, the next attempt succeeds and clears the cooldown.
	now = now.Add(31 * time.Second)
	resumed, err := c.Prepare(context.Background(), "session:t", chat(20, 300), false, "")
	if err != nil {
		t.Fatalf("Prepare resumed: %v", err)
	}
	if resumed.Truncated || resumed.Fallback {
		t.Fatalf("the attempt after the cooldown must use the model again: %+v", resumed)
	}
	if len(sum.calls) != 3 {
		t.Fatalf("want 3 summary calls, got %d", len(sum.calls))
	}
}

func TestCooldownDoublesAndIsCapped(t *testing.T) {
	c := newCompactor(&fakeStore{}, &fakeSummarizer{}, 100)
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	c.Now = func() time.Time { return now }

	want := []time.Duration{30 * time.Second, 60 * time.Second, 120 * time.Second, 240 * time.Second, 300 * time.Second, 300 * time.Second}
	for i, expected := range want {
		if got := c.penalize(); got != expected {
			t.Fatalf("failure %d: cooldown = %s, want %s", i+1, got, expected)
		}
	}
	if c.paused() != 300*time.Second {
		t.Fatalf("paused = %s", c.paused())
	}
	c.recover()
	if c.paused() != 0 {
		t.Fatal("recover must clear the pause")
	}
	if got := c.penalize(); got != 30*time.Second {
		t.Fatalf("after recovery the cooldown starts over, got %s", got)
	}
}

func TestStoreFailureFallsBackToTurnCountTruncation(t *testing.T) {
	store := &fakeStore{appendErr: errors.New("db down")}
	sum := &fakeSummarizer{}
	c := newCompactor(store, sum, 500)
	c.FallbackTurns = 6

	res, err := c.Prepare(context.Background(), "session:t", chat(12, 300), false, "")
	if err != nil {
		t.Fatalf("a broken database must not fail the turn: %v", err)
	}
	if !res.Truncated {
		t.Fatal("no summary row could be written; the result must say it truncated")
	}
	if len(res.History) != 6 {
		t.Fatalf("truncation kept %d turns, want the newest 6", len(res.History))
	}
	if res.History[0].Seq != 7 {
		t.Fatalf("truncation starts at seq %d, want 7", res.History[0].Seq)
	}
	if !strings.Contains(res.Note, "写不进库") {
		t.Fatalf("the database failure was reported as %q", res.Note)
	}
}

// ---- summary length -------------------------------------------------------

func TestOverlongSummaryIsShrunk(t *testing.T) {
	store := &fakeStore{}
	sum := &fakeSummarizer{script: []scripted{
		{text: strings.Repeat("长", 3000)},
		{text: strings.Repeat("短", 1000)},
	}}
	c := newCompactor(store, sum, 500)
	c.MaxSummaryRunes = 2000

	res, err := c.Prepare(context.Background(), "session:t", chat(10, 300), false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(sum.calls) != 2 || sum.calls[1].Shrink == 0 {
		t.Fatalf("an overlong summary must be sent back once with a shrink limit: %d calls", len(sum.calls))
	}
	if got := len([]rune(res.Summary.Content)); got != 1000 {
		t.Fatalf("summary length = %d, want the shrunk 1000", got)
	}
}

func TestHardTruncationIsRecorded(t *testing.T) {
	store := &fakeStore{}
	sum := &fakeSummarizer{script: []scripted{
		{text: strings.Repeat("长", 3000)},
		{text: strings.Repeat("还", 3000)},
	}}
	c := newCompactor(store, sum, 500)
	c.MaxSummaryRunes = 2000

	res, err := c.Prepare(context.Background(), "session:t", chat(10, 300), false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if got := len([]rune(res.Summary.Content)); got != DefaultMaxSummaryRunes {
		t.Fatalf("summary length = %d, want a hard cut at %d", got, DefaultMaxSummaryRunes)
	}
	if !strings.Contains(res.Note, "截断") {
		t.Fatalf("a hard cut must be recorded, note = %q", res.Note)
	}
}

// TestSmallBudgetStillFits: the 2000-character design cap is larger than a
// small budget can hold, so the cap follows the budget instead of overshooting.
func TestSmallBudgetStillFits(t *testing.T) {
	store := &fakeStore{}
	sum := &fakeSummarizer{script: []scripted{{text: strings.Repeat("摘", 3000)}}}
	c := newCompactor(store, sum, 400)

	if got, want := c.maxSummaryRunes(), 600; got != want {
		t.Fatalf("summary cap = %d runes, want %d for a 400-token budget", got, want)
	}
	res, err := c.Prepare(context.Background(), "session:t", chat(10, 300), false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if res.After > c.TokenBudget() {
		t.Fatalf("after = %d tokens, over the %d budget", res.After, c.TokenBudget())
	}
	if len(store.rows) != 1 || len([]rune(store.rows[0].Content)) > 600 {
		t.Fatalf("stored summary is longer than the cap: %d runes", len([]rune(store.rows[0].Content)))
	}
}

// ---- files ----------------------------------------------------------------

func TestFilesCarryAcrossCompactions(t *testing.T) {
	store := &fakeStore{}
	sum := &fakeSummarizer{script: []scripted{
		{text: "## 当前状态\n改了 main.go"},
		{text: "## 当前状态\n继续"},
	}}
	c := newCompactor(store, sum, 500)

	turns := chat(10, 300)
	turns[1].Calls = []Call{{Name: "exec_task", Arguments: `{"instruction":"改 bug","workdir":"/repo"}`}}
	if _, err := c.Prepare(context.Background(), "session:t", turns, false, ""); err != nil {
		t.Fatalf("Prepare 1: %v", err)
	}
	if !strings.Contains(store.rows[0].Content, "文件: /repo") {
		t.Fatalf("first summary does not record the touched file: %q", store.rows[0].Content)
	}
	if _, err := c.Prepare(context.Background(), "session:t", chat(14, 300), false, ""); err != nil {
		t.Fatalf("Prepare 2: %v", err)
	}
	if len(sum.calls[1].Files) == 0 || sum.calls[1].Files[0] != "/repo" {
		t.Fatalf("the previous file list was lost: %v", sum.calls[1].Files)
	}
	if !strings.Contains(store.rows[1].Content, "文件: /repo") {
		t.Fatalf("second summary lost the file list: %q", store.rows[1].Content)
	}
}

// ---- the 40-turn scenario, offline ---------------------------------------

func TestFortyTurnConversationStaysInsideTheBudget(t *testing.T) {
	store := &fakeStore{}
	// The fake summarizer keeps every line that mentions a convention, which is
	// what a real summary has to do: it is the "user correction" that must
	// survive.
	sum := &fakeSummarizer{}
	sumReply := func(req Request) string {
		var lines []string
		for _, line := range strings.Split(req.Transcript, "\n") {
			if strings.Contains(line, "约定") {
				lines = append(lines, line)
			}
		}
		// Carry the previous summary forward, the way the prompt asks a real
		// model to: update, do not rewrite.
		kept := ""
		if strings.Contains(req.Previous, "约定") {
			kept = req.Previous
		}
		return "## 当前任务\n继续\n## 用户纠正\n" + kept + "\n" + strings.Join(lines, "\n")
	}
	engine := &lazySummarizer{reply: sumReply, fallback: sum}

	c := newCompactor(store, engine, 800)
	c.Model = "small-model"

	turns := make([]Turn, 0, 40)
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

		res, err := c.Prepare(context.Background(), "session:forty", turns, false, "")
		if err != nil {
			t.Fatalf("turn %d: %v", seq, err)
		}
		if res.After > c.TokenBudget() {
			t.Fatalf("turn %d sends %d tokens, over the %d budget", seq, res.After, c.TokenBudget())
		}
	}

	if len(store.rows) == 0 {
		t.Fatal("a 40-turn conversation must have produced at least one summary")
	}
	last := store.rows[len(store.rows)-1]
	if !strings.Contains(last.Content, "全角标点") {
		t.Fatalf("the convention from turn 3 did not survive compaction:\n%s", last.Content)
	}
	if last.Focus != "" {
		t.Fatalf("an automatic compaction must not invent a focus: %q", last.Focus)
	}
}

// lazySummarizer defers the answer to a function, so a test can build it from
// the request it receives.
type lazySummarizer struct {
	reply    func(Request) string
	fallback *fakeSummarizer
	calls    []Request
}

func (l *lazySummarizer) Summarize(ctx context.Context, req Request) (string, error) {
	l.calls = append(l.calls, req)
	if req.Shrink > 0 {
		return truncateRunes(req.Previous, req.Shrink), nil
	}
	return l.reply(req), nil
}

// fnSummarizer adapts a function that can fail to the Summarizer interface.
type fnSummarizer struct {
	fn    func(Request) (string, error)
	calls []Request
}

func (f *fnSummarizer) Summarize(_ context.Context, req Request) (string, error) {
	f.calls = append(f.calls, req)
	return f.fn(req)
}

// ---- on_pre_compress ------------------------------------------------------

// fakeExtractor records the transcripts it was handed and returns a fixed set
// of candidates, so the test can assert the hook fired and the sink got them.
type fakeExtractor struct {
	texts [][]string
	out   []core.Candidate
}

func (f *fakeExtractor) FromTexts(_ context.Context, texts []string) []core.Candidate {
	f.texts = append(f.texts, texts)
	return f.out
}

// TestPreCompressExtractionFeedsCandidates is the on_pre_compress contract: a
// segment that is being folded is extracted first, each candidate is stamped
// with a source turn, and the sink receives them so memory.Propose can run.
func TestPreCompressExtractionFeedsCandidates(t *testing.T) {
	store := &fakeStore{}
	c := newCompactor(store, &fakeSummarizer{}, 500)
	ext := &fakeExtractor{out: []core.Candidate{
		{Scope: "person", Type: "preference", Content: "中文文档统一用全角标点"},
	}}
	c.Extractor = ext

	var got []core.Candidate
	c.OnPreCompress = func(_ context.Context, candidates []core.Candidate) {
		got = append(got, candidates...)
	}

	res, err := c.Prepare(context.Background(), "session:t", chat(10, 300), false, "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if res.Turns == 0 {
		t.Fatal("the compaction did not fold a segment; the test needs a real fold")
	}
	if len(ext.texts) != 1 {
		t.Fatalf("extractor called %d times, want 1", len(ext.texts))
	}
	if len(ext.texts[0]) == 0 || !strings.Contains(ext.texts[0][0], "用户") {
		t.Fatalf("extractor did not receive the formatted transcript: %v", ext.texts)
	}
	if len(got) != 1 || got[0].Content != "中文文档统一用全角标点" {
		t.Fatalf("sink received %+v, want one candidate", got)
	}
	if got[0].SourceTurn == "" {
		t.Fatal("candidate has no source turn; provenance was not stamped")
	}
}

// TestPreCompressNotCalledUnderBudget: extraction is a model call, so it must
// not fire on turns that do not compact.
func TestPreCompressNotCalledUnderBudget(t *testing.T) {
	store := &fakeStore{}
	c := newCompactor(store, &fakeSummarizer{}, 8000)
	ext := &fakeExtractor{out: []core.Candidate{{Scope: "person", Type: "fact", Content: "不该被抽"}}}
	c.Extractor = ext
	called := false
	c.OnPreCompress = func(context.Context, []core.Candidate) { called = true }

	if _, err := c.Prepare(context.Background(), "session:t", chat(4, 20), false, ""); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(ext.texts) != 0 || called {
		t.Fatalf("extraction ran on an under-budget turn: %d calls", len(ext.texts))
	}
}
