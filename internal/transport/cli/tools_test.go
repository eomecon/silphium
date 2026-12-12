package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/tools"
)

// confirmCore is a core that asks the terminal to approve a list of commands
// during its run, the way exec_task does, and reports each answer as text.
type confirmCore struct {
	app      *App
	commands []string

	mu      sync.Mutex // guards answers: the run goroutine may outlive Chat
	answers []string   // "approve", "reject: <reason>" or "error: <err>", in order
}

func (c *confirmCore) addAnswer(text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answers = append(c.answers, text)
}

func (c *confirmCore) got() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.answers...)
}

func (c *confirmCore) Run(ctx context.Context, _ core.Input) (<-chan core.Event, error) {
	out := make(chan core.Event)
	go func() {
		defer close(out)
		for _, cmd := range c.commands {
			ok, err := c.app.confirm(ctx, tools.Action{Kind: "shell", Target: cmd})
			var text string
			var rejected *tools.ConfirmRejected
			switch {
			case tools.IsConfirmRejected(err):
				_ = errors.As(err, &rejected)
				text = "reject: " + rejected.Reason
			case err != nil:
				text = "error: " + err.Error()
			case ok:
				text = "approve"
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

// runConfirmChat drives one chat session over piped input.
func runConfirmChat(t *testing.T, input string, commands ...string) (*confirmCore, *syncBuffer, error) {
	t.Helper()
	st := newFakeStore()
	out := &syncBuffer{}
	app := &App{Store: st, In: strings.NewReader(input), Out: out}
	core := &confirmCore{app: app, commands: commands}
	app.Core = core
	err := app.Chat(context.Background(), ChatOptions{New: true})
	return core, out, err
}

// TestConfirmPromptReadsPipedInput: with stdin piped, the answers written
// after the first line must reach the confirm prompt, in order. A second
// scanner on the same input would find EOF here, because the chat loop's
// reader buffers everything at once.
func TestConfirmPromptReadsPipedInput(t *testing.T) {
	core, out, err := runConfirmChat(t, "改一下\ny\ntoo risky\n/exit\n", "ls", "rm -rf /")
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	want := []string{"approve", "reject: too risky"}
	if strings.Join(core.got(), "|") != strings.Join(want, "|") {
		t.Fatalf("answers = %q, want %q", core.got(), want)
	}
	// The confirm prompt names the command, the run finished with the
	// answers as its reply, and /exit ended the session instead of being
	// consumed as an answer or sent to the model as a message.
	if !strings.Contains(out.String(), "执行？[y/N/理由] rm -rf /") || !strings.Contains(out.String(), "[reject: too risky]") {
		t.Fatalf("output = %q", out.String())
	}
}

// TestConfirmPromptEOFIsARejection: when no input is left, nobody can
// approve, so the command is refused with a reason the model can act on.
func TestConfirmPromptEOFIsARejection(t *testing.T) {
	core, _, err := runConfirmChat(t, "改一下\n", "ls")
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if got := core.got(); len(got) != 1 || got[0] != "reject: 输入已结束，无法确认" {
		t.Fatalf("answers = %q, want one rejection naming the closed input", core.got())
	}
}

// TestConfirmPromptStopsOnCancel: Ctrl-C while a prompt waits must not leave
// the run blocked on input.
func TestConfirmPromptStopsOnCancel(t *testing.T) {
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
	core := &confirmCore{app: app, commands: []string{"ls"}}
	app.Core = core

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Chat(ctx, ChatOptions{New: true}) }()

	deadline := time.After(3 * time.Second)
	for !strings.Contains(out.String(), "执行？") {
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
		t.Fatal("Chat did not return after cancellation at the confirm prompt")
	}
	if got := core.got(); len(got) != 1 || !strings.Contains(got[0], "error: context canceled") {
		t.Fatalf("answers = %q, want the cancellation passed through", core.got())
	}
}

// TestConfirmPromptBareInput covers y/N and free-text reasons on their own.
func TestConfirmPromptBareInput(t *testing.T) {
	core, _, err := runConfirmChat(t, "改一下\nY\nn\n\n只加一行，不要重写\n/exit\n", "a", "b", "c", "d")
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	want := []string{
		"approve",
		"reject: 用户拒绝",
		"reject: 用户拒绝",
		"reject: 只加一行，不要重写",
	}
	if strings.Join(core.got(), "|") != strings.Join(want, "|") {
		t.Fatalf("answers = %q, want %q", core.got(), want)
	}
}
