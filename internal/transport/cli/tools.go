package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/eomecon/silphium/internal/tools"
)

// DispatchPrompt returns the approval callback for exec_task.
//
// It asks once per dispatch, before the runner starts. Confirming every
// command instead turned one decision into dozens of prompts (23 for a
// one-line README edit), while the user had already read the instruction.
//
// It shares the chat loop's line source instead of opening a second reader on
// the same input: the loop's reader buffers ahead, so with piped input a
// second scanner would find nothing left and every dispatch would look
// refused. The callback is only valid while a turn is running, which is the
// only time a tool can ask.
func (a *App) DispatchPrompt() func(context.Context, tools.Approval) (tools.Decision, error) {
	return a.approveDispatch
}

func (a *App) approveDispatch(ctx context.Context, ap tools.Approval) (tools.Decision, error) {
	_, _ = fmt.Fprintf(a.Out, "派发任务：\n  指令：%s\n  目录：%s\n  步数上限：%d\n执行这次任务？[y/N/理由] > ",
		ap.Instruction, ap.Workdir, ap.MaxSteps)
	select {
	case <-ctx.Done():
		return tools.Decision{}, ctx.Err()
	case line, ok := <-a.lines:
		if !ok {
			// Nobody is left to approve, so nothing may run.
			return tools.Decision{Reason: "输入已结束，无法确认"}, nil
		}
		line = strings.TrimSpace(line)
		if line == "y" || line == "Y" || line == "yes" {
			return tools.Decision{Approved: true}, nil
		}
		// Anything else is a refusal. The text is the reason.
		reason := line
		if reason == "" || reason == "n" || reason == "N" || reason == "no" {
			reason = "用户拒绝"
		}
		return tools.Decision{Reason: reason}, nil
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
					_, _ = fmt.Fprintf(out, "\n\033[1;36m%s\033[0m\n", line)
				} else if strings.TrimSpace(line) != "" {
					// Assistant text: dim it.
					_, _ = fmt.Fprintf(out, "\033[2m%s\033[0m\n", line)
				}
			}
		case "tool":
			// Command output.
			output := tools.TruncateLines(e.Detail, 20)
			_, _ = fmt.Fprintln(out, output)
		case "exit":
			// Exit status.
			_, _ = fmt.Fprintf(out, "\033[2m[退出: %s]\033[0m\n", e.Detail)
		case "done":
			// Final summary.
			_, _ = fmt.Fprintf(out, "\033[2m[完成: %s]\033[0m\n", e.Detail)
		}
	}
}
