package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/eomecon/silphium/internal/tools"
)

// ConfirmPrompt returns the approval callback for exec_task.
//
// It shares the chat loop's line source instead of opening a second reader on
// the same input: the loop's reader buffers ahead, so with piped input a
// second scanner would find nothing left and every command would look
// refused. The callback is only valid while a turn is running, which is the
// only time a tool can ask.
func (a *App) ConfirmPrompt() func(context.Context, tools.Action) (bool, error) {
	return a.confirm
}

func (a *App) confirm(ctx context.Context, act tools.Action) (bool, error) {
	fmt.Fprintf(a.Out, "\n执行？[y/N/理由] %s\n> ", act.Target)
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case line, ok := <-a.lines:
		if !ok {
			// Nobody is left to approve, so the command must not run.
			return false, &tools.ConfirmRejected{Action: act, Reason: "输入已结束，无法确认"}
		}
		line = strings.TrimSpace(line)
		if line == "y" || line == "Y" || line == "yes" {
			return true, nil
		}
		// Anything else is a rejection. The text is the reason.
		reason := line
		if reason == "" || reason == "n" || reason == "N" || line == "no" {
			reason = "用户拒绝"
		}
		return false, &tools.ConfirmRejected{
			Action: act,
			Reason: reason,
		}
	}
}

// ToolEventPrinter returns an OnEvent callback that prints tool events to out.
func ToolEventPrinter(out io.Writer) func(tools.Event) {
	return func(e tools.Event) {
		switch e.Kind {
		case "assistant":
			// The assistant's text and commands.
			lines := strings.Split(e.Detail, "\n")
			for _, line := range lines {
				if strings.HasPrefix(line, "$ ") {
					// Command line: highlight it.
					fmt.Fprintf(out, "\n\033[1;36m%s\033[0m\n", line)
				} else if strings.TrimSpace(line) != "" {
					// Assistant text: dim it.
					fmt.Fprintf(out, "\033[2m%s\033[0m\n", line)
				}
			}
		case "tool":
			// Command output.
			output := tools.TruncateLines(e.Detail, 20)
			fmt.Fprintln(out, output)
		case "exit":
			// Exit status.
			fmt.Fprintf(out, "\033[2m[退出: %s]\033[0m\n", e.Detail)
		case "done":
			// Final summary.
			fmt.Fprintf(out, "\033[2m[完成: %s]\033[0m\n", e.Detail)
		}
	}
}
