package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/eomecon/silphium/internal/tools"
)

// ConfirmPrompt returns a confirm callback that asks the user on the terminal.
// It reads from in and writes prompts to out.
func ConfirmPrompt(in io.Reader, out io.Writer) func(context.Context, tools.Action) (bool, error) {
	scanner := bufio.NewScanner(in)
	return func(ctx context.Context, a tools.Action) (bool, error) {
		fmt.Fprintf(out, "\n执行？[y/N/理由] %s\n> ", a.Target)
		if !scanner.Scan() {
			return false, fmt.Errorf("读取输入失败")
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "y" || line == "Y" || line == "yes" {
			return true, nil
		}
		// Anything else is a rejection. The text is the reason.
		reason := line
		if reason == "" || reason == "n" || reason == "N" || reason == "no" {
			reason = "用户拒绝"
		}
		return false, &tools.ConfirmRejected{
			Action: a,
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
