package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/store"
)

func TestRunEventType(t *testing.T) {
	tests := []struct {
		kind      string
		wantType  string
		wantStore bool
	}{
		{"assistant", "tool.call", true},
		{"tool", "tool.result", true},
		{"exit", "tool.result", true},
		{"system", "", false},
		{"user", "", false},
		{"done", "", false},
		{"something-new", "", false},
	}
	for _, tc := range tests {
		gotType, gotOK := runEventType(tc.kind)
		if gotType != tc.wantType || gotOK != tc.wantStore {
			t.Errorf("runEventType(%q) = %q, %v; want %q, %v", tc.kind, gotType, gotOK, tc.wantType, tc.wantStore)
		}
	}
}

// TestRunEventOf checks the payload of every stored kind against a real
// heron trajectory, in the order heron emits it.
func TestRunEventOf(t *testing.T) {
	detail := "I will look at the file first.\n$ cat README.md\n$ sed -i '' '$a\\\nBuilt with silphium' README.md"

	eventType, raw, ok := runEventOf("assistant", detail)
	if !ok || eventType != "tool.call" {
		t.Fatalf("assistant = %q, %v", eventType, ok)
	}
	var call struct {
		Kind     string   `json:"kind"`
		Text     string   `json:"text"`
		Commands []string `json:"commands"`
	}
	if err := json.Unmarshal(raw, &call); err != nil {
		t.Fatalf("payload is not JSON: %v (%s)", err, raw)
	}
	if call.Kind != "assistant" || call.Text != "I will look at the file first." {
		t.Fatalf("payload = %+v", call)
	}
	want := []string{"cat README.md", "sed -i '' '$a\\\nBuilt with silphium' README.md"}
	if len(call.Commands) != 2 || call.Commands[0] != want[0] || call.Commands[1] != want[1] {
		t.Fatalf("commands = %q, want %q", call.Commands, want)
	}

	eventType, raw, ok = runEventOf("tool", "# Test Project\n")
	if !ok || eventType != "tool.result" {
		t.Fatalf("tool = %q, %v", eventType, ok)
	}
	if got, want := string(raw), `{"kind":"tool","output":"# Test Project\n"}`; got != want {
		t.Fatalf("tool payload = %s, want %s", got, want)
	}

	eventType, raw, ok = runEventOf("exit", "Submitted")
	if !ok || eventType != "tool.result" {
		t.Fatalf("exit = %q, %v", eventType, ok)
	}
	if got, want := string(raw), `{"kind":"exit","status":"Submitted"}`; got != want {
		t.Fatalf("exit payload = %s, want %s", got, want)
	}

	for _, kind := range []string{"system", "user", "done"} {
		if eventType, _, ok := runEventOf(kind, "anything"); ok || eventType != "" {
			t.Errorf("kind %q was stored as %q", kind, eventType)
		}
	}
}

// TestRunEventOfAssistantWithoutCommands covers a reply that carries text
// only, such as the one heron rejects as a format error.
func TestRunEventOfAssistantWithoutCommands(t *testing.T) {
	_, raw, ok := runEventOf("assistant", "I cannot run commands.")
	if !ok {
		t.Fatal("assistant event must be stored")
	}
	// commands is an empty list, never null, so a reader can index it.
	if !strings.Contains(string(raw), `"commands":[]`) {
		t.Fatalf("payload = %s, want an empty command list", raw)
	}
}

// TestRunEventOfClipsOutput keeps one row bounded while preserving both ends.
func TestRunEventOfClipsOutput(t *testing.T) {
	head, tail := strings.Repeat("a", eventOutputLimit*2), "the error is here"
	_, raw, _ := runEventOf("tool", head+tail)
	var out struct {
		Output string `json:"output"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("payload is not JSON: %v", err)
	}
	if len(out.Output) >= len(head+tail) {
		t.Fatalf("output of %d runes was not clipped", len(head+tail))
	}
	if !strings.HasPrefix(out.Output, "aaaa") || !strings.HasSuffix(out.Output, tail) || !strings.Contains(out.Output, "已截断") {
		t.Fatalf("clipped output lost its head, its tail or its marker: %q…", out.Output[:20])
	}

	if _, raw, _ = runEventOf("tool", "short"); !strings.Contains(string(raw), `"output":"short"`) {
		t.Fatalf("short output was altered: %s", raw)
	}
}

// fakeTaskStore records what the runner writes.
type fakeTaskStore struct {
	created  []store.TaskRun
	finished map[string]string // task_run id -> status
	events   map[string][]store.RunEvent
	fail     bool // make every write fail
}

func newFakeTaskStore() *fakeTaskStore {
	return &fakeTaskStore{finished: map[string]string{}, events: map[string][]store.RunEvent{}}
}

func (f *fakeTaskStore) CreateTaskRun(_ context.Context, sessionID, turnID, instruction, workdir string) (store.TaskRun, error) {
	if f.fail {
		return store.TaskRun{}, errors.New("db down")
	}
	run := store.TaskRun{ID: fmt.Sprintf("task_run:%d", len(f.created)+1), SessionID: sessionID, TurnID: turnID,
		Instruction: instruction, Workdir: workdir, Status: "running"}
	f.created = append(f.created, run)
	return run, nil
}

func (f *fakeTaskStore) FinishTaskRun(_ context.Context, id, status string, steps int, cost float64) (store.TaskRun, error) {
	if f.fail {
		return store.TaskRun{}, errors.New("db down")
	}
	f.finished[id] = status
	return store.TaskRun{}, nil
}

func (f *fakeTaskStore) AppendRunEvent(_ context.Context, runID, eventType string, payload json.RawMessage) (store.RunEvent, error) {
	if f.fail {
		return store.RunEvent{}, errors.New("db down")
	}
	seq := len(f.events[runID]) + 1
	f.events[runID] = append(f.events[runID], store.RunEvent{Run: runID, Seq: seq, Type: eventType, Payload: payload})
	return store.RunEvent{}, nil
}

// eventRunner is a Runner that replays a heron trajectory, then returns a
// scripted result.
type eventRunner struct {
	kinds  []string
	result Result
	err    error
	seen   int // events the runner received through OnEvent
}

func (r *eventRunner) Run(_ context.Context, _ Task, opts Options) (Result, error) {
	for _, kind := range r.kinds {
		opts.OnEvent(Event{Kind: kind, Detail: "detail of " + kind})
		r.seen++
	}
	return r.result, r.err
}

// trajectory is one successful heron run in the order heron emits it.
var trajectory = []string{"system", "user", "assistant", "tool", "assistant", "tool", "exit", "done"}

func typesOf(t *testing.T, s *fakeTaskStore, runID string) []string {
	t.Helper()
	var out []string
	for _, ev := range s.events[runID] {
		if ev.Seq != len(out)+1 {
			t.Fatalf("seq = %d at position %d, want %d", ev.Seq, len(out), len(out)+1)
		}
		out = append(out, ev.Type)
	}
	return out
}

func TestDatabaseRunnerWritesTypedEvents(t *testing.T) {
	s := newFakeTaskStore()
	runner := &eventRunner{kinds: trajectory, result: Result{Output: "ok", Steps: 2, Cost: 0.5}}
	var printed []string
	d := NewDatabaseRunner(runner, s, "session:s1", "turn:t1", func(e Event) { printed = append(printed, e.Kind) })

	if _, err := d.Run(context.Background(), Task{Instruction: "add a line", Workdir: "/tmp/repo"}, Options{}); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(s.created) != 1 {
		t.Fatalf("created %d task_runs, want 1", len(s.created))
	}
	run := s.created[0]
	if run.SessionID != "session:s1" || run.TurnID != "turn:t1" || run.Instruction != "add a line" || run.Workdir != "/tmp/repo" {
		t.Fatalf("task_run = %+v", run)
	}

	// Every heron event reaches the runner's own observers, including the
	// ones that are not stored.
	if runner.seen != len(trajectory) || len(printed) != len(trajectory) {
		t.Fatalf("runner saw %d events, printer got %d, want %d", runner.seen, len(printed), len(trajectory))
	}

	// Only the meaningful kinds become rows, so the log reads as call/result
	// pairs that end with the run's exit status.
	want := []string{"tool.call", "tool.result", "tool.call", "tool.result", "tool.result"}
	if got := typesOf(t, s, run.ID); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("stored types = %v, want %v", got, want)
	}
	if s.finished[run.ID] != "done" {
		t.Fatalf("status = %q, want done", s.finished[run.ID])
	}
}

func TestDatabaseRunnerTerminalStates(t *testing.T) {
	tests := []struct {
		name   string
		runner *eventRunner
		want   string
	}{
		{"failure", &eventRunner{kinds: trajectory, err: errors.New("heron: run ended with exit status \"LimitsExceeded\" after 10 model call(s)")}, "failed"},
		{"cancel", &eventRunner{kinds: trajectory[:3], err: context.Canceled}, "failed"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newFakeTaskStore()
			d := NewDatabaseRunner(tc.runner, s, "session:s1", "turn:t1", nil)
			if _, err := d.Run(context.Background(), Task{Instruction: "x"}, Options{}); err == nil {
				t.Fatal("expected the runner's error to be returned unchanged")
			}
			if got := s.finished[s.created[0].ID]; got != tc.want {
				t.Fatalf("status = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestDatabaseRunnerReject: a refused dispatch leaves an aborted task_run and
// one error row that says the dispatch itself was refused. Nothing ran, so
// steps stay 0 and the inner runner is never called.
func TestDatabaseRunnerReject(t *testing.T) {
	s := newFakeTaskStore()
	inner := &fakeRunner{}
	d := NewDatabaseRunner(inner, s, "session:s1", "turn:t1", nil)

	if err := d.Reject(context.Background(),
		Task{Instruction: "改 README", Workdir: "/tmp/repo"}, 10, "先别动"); err != nil {
		t.Fatalf("Reject: %v", err)
	}

	if len(inner.calls) != 0 {
		t.Fatalf("inner runner was called %d times, want 0", len(inner.calls))
	}
	if len(s.created) != 1 {
		t.Fatalf("created %d task_runs, want 1", len(s.created))
	}
	run := s.created[0]
	if run.Instruction != "改 README" || run.Workdir != "/tmp/repo" {
		t.Fatalf("task_run = %+v", run)
	}
	if got := s.finished[run.ID]; got != "aborted" {
		t.Fatalf("status = %q, want aborted", got)
	}
	events := s.events[run.ID]
	if len(events) != 1 || events[0].Type != "error" || events[0].Seq != 1 {
		t.Fatalf("events = %+v, want one error row with seq 1", events)
	}
	var payload struct {
		Kind   string `json:"kind"`
		Reason string `json:"reason"`
		Steps  int    `json:"max_steps"`
	}
	if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
		t.Fatalf("payload is not JSON: %v (%s)", err, events[0].Payload)
	}
	if payload.Kind != "dispatch" || payload.Reason != "先别动" || payload.Steps != 10 {
		t.Fatalf("payload = %+v", payload)
	}
}

// TestDatabaseRunnerFinishesAfterCancel: a run interrupted by Ctrl-C must not
// stay `running` forever. The terminal write runs on a context that outlives
// the cancellation.
func TestDatabaseRunnerFinishesAfterCancel(t *testing.T) {
	s := newFakeTaskStore()
	ctx, cancel := context.WithCancel(context.Background())
	runner := &eventRunner{kinds: trajectory, err: context.Canceled}
	d := NewDatabaseRunner(runner, s, "session:s1", "turn:t1", nil)

	// Cancel while the run is in flight, as Ctrl-C does.
	d.inner = &cancelRunner{onRun: cancel, inner: runner}
	if _, err := d.Run(ctx, Task{Instruction: "x"}, Options{}); err == nil {
		t.Fatal("expected an error")
	}
	if got := s.finished[s.created[0].ID]; got != "failed" {
		t.Fatalf("status = %q, want failed", got)
	}
	// Events raised around the cancellation are still recorded.
	if n := len(s.events[s.created[0].ID]); n == 0 {
		t.Fatal("no event was stored for the cancelled run")
	}
}

// cancelRunner cancels the context first, then replays its trajectory on it.
type cancelRunner struct {
	onRun func()
	inner Runner
}

func (c *cancelRunner) Run(ctx context.Context, task Task, opts Options) (Result, error) {
	c.onRun()
	return c.inner.Run(ctx, task, opts)
}

// TestDatabaseRunnerCreateFails: without a task_run there is nothing to
// attribute events to, so the tool fails before any command runs.
func TestDatabaseRunnerCreateFails(t *testing.T) {
	s := newFakeTaskStore()
	s.fail = true
	runner := &eventRunner{kinds: trajectory}
	d := NewDatabaseRunner(runner, s, "session:s1", "turn:t1", nil)
	if _, err := d.Run(context.Background(), Task{Instruction: "x"}, Options{}); err == nil {
		t.Fatal("expected an error when task_run cannot be created")
	}
	if runner.seen != 0 {
		t.Fatalf("runner emitted %d events, want 0", runner.seen)
	}
}

// TestDatabaseRunnerConcludesOnlyDoneRuns: the conclusion sink sees finished
// work only. A failed or refused run would distil the wrong lesson, and the
// sink must not run before the task_run row is final.
func TestDatabaseRunnerConcludesOnlyDoneRuns(t *testing.T) {
	type seen struct {
		run    store.TaskRun
		result Result
	}

	// done: the sink fires, with the final status and the runner's own summary.
	s := newFakeTaskStore()
	inner := &eventRunner{result: Result{Output: "README.md 已更新", Steps: 3, Cost: 0.2,
		Status: "Submitted", Message: "改完了", LastOutput: "README.md 已更新"}}
	d := NewDatabaseRunner(inner, s, "session:s1", "turn:t1", nil)
	got := make(chan seen, 1)
	d.OnTaskDone = func(_ context.Context, run store.TaskRun, result Result) {
		got <- seen{run: run, result: result}
	}
	if _, err := d.Run(context.Background(), Task{Instruction: "改 README", Workdir: "/tmp/repo"}, Options{}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	select {
	case s := <-got:
		if s.run.Status != "done" || s.run.Instruction != "改 README" {
			t.Fatalf("sink saw %+v", s.run)
		}
		if s.run.TurnID != "turn:t1" || s.run.ID == "" {
			t.Fatalf("sink has no provenance: %+v", s.run)
		}
		if !strings.Contains(s.result.LastOutput, "README.md") {
			t.Fatalf("sink lost the run's output: %+v", s.result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sink was never called for a done run")
	}

	// failed: no call.
	s2 := newFakeTaskStore()
	failing := &eventRunner{err: errors.New("heron: limits exceeded")}
	d2 := NewDatabaseRunner(failing, s2, "session:s1", "turn:t1", nil)
	called := make(chan struct{}, 1)
	d2.OnTaskDone = func(context.Context, store.TaskRun, Result) { called <- struct{}{} }
	if _, err := d2.Run(context.Background(), Task{Instruction: "x"}, Options{}); err == nil {
		t.Fatal("expected the runner's error")
	}
	select {
	case <-called:
		t.Fatal("sink ran for a failed run")
	case <-time.After(200 * time.Millisecond):
	}
}

// TestDatabaseRunnerOnTaskTerminal: the terminal hook fires for done and
// failed runs with the finished status, and never for a refused dispatch.
func TestDatabaseRunnerOnTaskTerminal(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status string
	}{
		{"done", nil, "done"},
		{"failed", errors.New("boom"), "failed"},
	} {
		s := newFakeTaskStore()
		runner := &eventRunner{result: Result{Output: "ok", Steps: 1}, err: tc.err}
		d := NewDatabaseRunner(runner, s, "session:s1", "turn:t1", nil)
		var got []store.TaskRun
		d.OnTaskTerminal = func(_ context.Context, run store.TaskRun) { got = append(got, run) }
		_, _ = d.Run(context.Background(), Task{Instruction: "x"}, Options{})
		if len(got) != 1 {
			t.Fatalf("%s: terminal hook called %d times", tc.name, len(got))
		}
		run := got[0]
		if run.ID != "task_run:1" || run.Status != tc.status || run.SessionID != "session:s1" || run.TurnID != "turn:t1" {
			t.Fatalf("%s: run = %+v", tc.name, run)
		}
	}

	s := newFakeTaskStore()
	d := NewDatabaseRunner(&eventRunner{}, s, "session:s1", "turn:t1", nil)
	called := 0
	d.OnTaskTerminal = func(context.Context, store.TaskRun) { called++ }
	if err := d.Reject(context.Background(), Task{Instruction: "x"}, 1, "先别动"); err != nil {
		t.Fatalf("Reject: %v", err)
	}
	if called != 0 {
		t.Fatalf("aborted dispatch called terminal hook %d times", called)
	}
}
