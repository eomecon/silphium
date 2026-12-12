package cli

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/tools"
)

// dispatchCore is a core that asks the terminal to approve each dispatch, the
// way exec_task does, and reports each answer as text.
type dispatchCore struct {
	app   *App
	tasks []tools.Approval

	mu      sync.Mutex // guards answers: the run goroutine may outlive Chat
	answers []string   // "approve", "reject: <reason>" or "error: <err>", in order
}

func (c *dispatchCore) addAnswer(text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answers = append(c.answers, text)
}

func (c *dispatchCore) got() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.answers...)
}

func (c *dispatchCore) Run(ctx context.Context, _ core.Input) (<-chan core.Event, error) {
	out := make(chan core.Event)
	go func() {
		defer close(out)
		approve := c.app.DispatchPrompt()
		for _, task := range c.tasks {
			decision, err := approve(ctx, task)
			var text string
			switch {
			case err != nil:
				text = "error: " + err.Error()
			case decision.Approved:
				text = "approve"
			default:
				text = "reject: " + decision.Reason
			}
			c.addAnswer(text)
			select {
			case out <- core.Event{Type: core.EventTextDelta, Text: "[" + text + "]\n"}:
			case <-ctx.Done():
				return
			}
		}
		out <- core.Event{Type: core.EventRunEnd, State: core.RunDone}
	}()
	return out, nil
}

// runDispatchChat drives one chat session over piped input.
func runDispatchChat(t *testing.T, input string, tasks ...tools.Approval) (*dispatchCore, *syncBuffer, error) {
	t.Helper()
	st := newFakeStore()
	out := &syncBuffer{}
	app := &App{Store: st, In: strings.NewReader(input), Out: out}
	chatCore := &dispatchCore{app: app, tasks: tasks}
	app.Core = chatCore
	err := app.Chat(context.Background(), ChatOptions{New: true})
	return chatCore, out, err
}

// TestDispatchPromptReadsPipedInput: with stdin piped, the answer written
// after the first line must reach the dispatch prompt, in order. A second
// scanner on the same input would find EOF here, because the chat loop's
// reader buffers everything at once.
func TestDispatchPromptReadsPipedInput(t *testing.T) {
	core, out, err := runDispatchChat(t, "改一下\ny\n/exit\n",
		tools.Approval{Instruction: "加一行", Workdir: "/tmp/repo", MaxSteps: 10})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if got := core.got(); len(got) != 1 || got[0] != "approve" {
		t.Fatalf("answers = %q, want one approval", got)
	}
	// The prompt shows what is being approved: the instruction, the directory
	// and the step budget, then asks once.
	for _, want := range []string{"加一行", "/tmp/repo", "10", "执行这次任务？[y/N/理由]"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output = %q, want it to contain %q", out.String(), want)
		}
	}
}

// TestDispatchPromptRejectWithReason: anything that is not yes is a refusal,
// and free text is carried back as the reason.
func TestDispatchPromptRejectWithReason(t *testing.T) {
	core, _, err := runDispatchChat(t, "改一下\n只改 README 末尾\n/exit\n",
		tools.Approval{Instruction: "重写 README", Workdir: "/tmp/repo", MaxSteps: 10})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if got := core.got(); len(got) != 1 || got[0] != "reject: 只改 README 末尾" {
		t.Fatalf("answers = %q, want one refusal carrying the reason", core.got())
	}
}

// TestDispatchPromptBareRefusals covers n and an empty line.
func TestDispatchPromptBareRefusals(t *testing.T) {
	core, _, err := runDispatchChat(t, "改一下\nn\n\n/exit\n",
		tools.Approval{Instruction: "a", Workdir: "/tmp/repo"},
		tools.Approval{Instruction: "b", Workdir: "/tmp/repo"})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	want := []string{"reject: 用户拒绝", "reject: 用户拒绝"}
	if strings.Join(core.got(), "|") != strings.Join(want, "|") {
		t.Fatalf("answers = %q, want %q", core.got(), want)
	}
}

// TestDispatchPromptEOFIsARejection: when no input is left, nobody can
// approve, so the dispatch is refused with a reason the model can act on.
func TestDispatchPromptEOFIsARejection(t *testing.T) {
	core, _, err := runDispatchChat(t, "改一下\n",
		tools.Approval{Instruction: "加一行", Workdir: "/tmp/repo", MaxSteps: 10})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if got := core.got(); len(got) != 1 || got[0] != "reject: 输入已结束，无法确认" {
		t.Fatalf("answers = %q, want one rejection naming the closed input", core.got())
	}
}

// TestDispatchPromptStopsOnCancel: Ctrl-C while a prompt waits must not leave
// the run blocked on input.
func TestDispatchPromptStopsOnCancel(t *testing.T) {
	st := newFakeStore()
	out := &syncBuffer{}
	// Input stays open: the prompt is blocked on a real read when Ctrl-C
	// arrives, which is the interactive case.
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	go func() {
		time.Sleep(10 * time.Millisecond)
		_, _ = pw.Write([]byte("改一下\n"))
	}()
	app := &App{Store: st, In: pr, Out: out}
	chatCore := &dispatchCore{app: app, tasks: []tools.Approval{
		{Instruction: "加一行", Workdir: "/tmp/repo", MaxSteps: 10},
	}}
	app.Core = chatCore

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Chat(ctx, ChatOptions{New: true}) }()

	deadline := time.After(3 * time.Second)
	for !strings.Contains(out.String(), "执行这次任务？") {
		select {
		case <-deadline:
			t.Fatalf("no prompt appeared: %q", out.String())
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	select {
	case err := <-done:
		// Cancellation and the end of piped input can become ready at the
		// same instant; either ends the session, and neither hangs.
		if err != nil && !strings.Contains(err.Error(), "中断") {
			t.Fatalf("Chat returned %v, want nil or ErrInterrupted", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Chat did not return after cancellation at the dispatch prompt")
	}
	if got := waitAnswers(t, chatCore, 1); !strings.Contains(got[0], "error: context canceled") {
		t.Fatalf("answers = %q, want the cancellation passed through", got)
	}
}

// waitAnswers blocks until the core's goroutine has recorded n answers. Chat
// returning means the session ended, not that the dispatch goroutine finished
// its bookkeeping: on a slow scheduler it can record the answer after Chat
// returns, so a bare read right after is a race the test would lose.
func waitAnswers(t *testing.T, c *dispatchCore, n int) []string {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		if got := c.got(); len(got) >= n {
			return got
		}
		select {
		case <-deadline:
			t.Fatalf("core recorded %d answers, want %d: %q", len(c.got()), n, c.got())
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// scriptedLLM replays one scripted stream per request.
type scriptedLLM struct {
	scripts  [][]llm.Chunk
	requests []llm.Request
}

func (s *scriptedLLM) Stream(ctx context.Context, req llm.Request) (<-chan llm.Chunk, error) {
	s.requests = append(s.requests, req)
	idx := len(s.requests) - 1
	if idx >= len(s.scripts) {
		// An extra request means the loop asked again: answer with an empty
		// ending stream so the run stops instead of hanging.
		idx = len(s.scripts) - 1
	}
	chunks := s.scripts[idx]
	out := make(chan llm.Chunk)
	go func() {
		defer close(out)
		for _, c := range chunks {
			select {
			case out <- c:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// stubRunner is a Runner that must never run in the rejection test.
type stubRunner struct {
	calls int
}

func (r *stubRunner) Run(context.Context, tools.Task, tools.Options) (tools.Result, error) {
	r.calls++
	return tools.Result{}, nil
}

// TestChatRejectDispatchKeepsTurnAlive is the rejection path end to end over
// a real core: the model asks for exec_task, the user refuses, the refusal
// travels back as the tool result, and the model's new plan is stored as a
// complete assistant turn. Only one question is asked.
func TestChatRejectDispatchKeepsTurnAlive(t *testing.T) {
	dir := t.TempDir()
	args := `{"instruction":"重写 README","workdir":"` + dir + `"}`
	client := &scriptedLLM{scripts: [][]llm.Chunk{
		{
			{ToolCalls: []llm.ToolCall{{ID: "call_1", Name: "exec_task", Arguments: args}}},
			{Done: true},
		},
		{
			{Text: "好，我换个办法，只改末尾一行。"},
			{Done: true},
		},
	}}
	runner := &stubRunner{}
	asked := 0
	st := newFakeStore()
	out := &syncBuffer{}
	app := &App{Store: st, In: strings.NewReader("改一下\n先别动这个仓库\n/exit\n"), Out: out}
	registry := tools.NewRegistry(tools.RegistryConfig{
		Runner:   runner,
		ExecRoot: dir,
		Approve: func(ctx context.Context, a tools.Approval) (tools.Decision, error) {
			asked++
			return app.DispatchPrompt()(ctx, a)
		},
	})
	chatCore := core.NewChat(client)
	chatCore.Tools = registry

	app.Core = chatCore
	if err := app.Chat(context.Background(), ChatOptions{New: true}); err != nil {
		t.Fatalf("Chat: %v", err)
	}

	if asked != 1 {
		t.Fatalf("asked %d times, want exactly 1", asked)
	}
	if runner.calls != 0 {
		t.Fatalf("runner ran %d times after a refusal, want 0", runner.calls)
	}
	if len(client.requests) != 2 {
		t.Fatalf("model was called %d times, want 2 (tool round + new plan)", len(client.requests))
	}
	// The second request must carry the refusal as the tool result.
	var fedBack string
	for _, m := range client.requests[1].Messages {
		if m.Role == "tool" && m.ToolCallID == "call_1" {
			fedBack = m.Content
		}
	}
	if !strings.Contains(fedBack, "用户拒绝这次执行") || !strings.Contains(fedBack, "先别动这个仓库") {
		t.Fatalf("tool result = %q, want the refusal and its reason", fedBack)
	}
	// The turn survived: the new plan is stored as a complete reply.
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.turns) != 2 {
		t.Fatalf("stored %d turns, want user + assistant", len(st.turns))
	}
	reply := st.turns[1]
	if reply.Role != "assistant" || reply.Interrupted || !strings.Contains(reply.Content, "换个办法") {
		t.Fatalf("assistant turn = %+v", reply)
	}
}
