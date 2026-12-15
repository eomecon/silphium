package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// liveView is the only thing redrawn each frame: the input box on top, then the
// status row, the tail of the stream, and the approval prompt below. Everything
// finished is in scrollback already.
func (m *Model) liveView() string {
	var b strings.Builder
	b.WriteString(m.input.View())
	if comp := m.completionView(); comp != "" {
		b.WriteString("\n")
		b.WriteString(comp)
	}
	b.WriteString("\n")
	b.WriteString(m.liveHead())
	return b.String()
}

// liveHead is everything drawn below the input box: status row, stream tail,
// and approval prompt.
func (m *Model) liveHead() string {
	var b strings.Builder
	b.WriteString(m.statusLine())
	if tail := m.streamTail(); tail != "" {
		b.WriteString("\n")
		b.WriteString(tail)
	}
	if prompt := m.approvalPrompt(); prompt != "" {
		b.WriteString("\n")
		b.WriteString(prompt)
	}
	return b.String()
}

// linesAboveInput is where the input box starts inside the view. The input box
// is now at the top, so the offset is zero. The textarea reports its cursor
// inside its own box, and with nothing above it the terminal cursor lands on
// the right line without any adjustment.
func (m *Model) linesAboveInput() int {
	return 0
}

// liveTailLines bounds the redrawn part of the answer. A long reply keeps
// scrolling above the input box; the finished block goes to scrollback whole.
const liveTailLines = 12

// streamTail is the last lines of the running answer, hard-wrapped to the
// terminal width. Wrapping goes through ansi.Hardwrap, which counts display
// columns, so a Chinese line breaks where it looks like it should; len() on
// bytes would cut it a third of the way in.
func (m *Model) streamTail() string {
	text := strings.TrimRight(m.runText.String(), "\n")
	if text == "" {
		return ""
	}
	width := m.width
	if width < 20 {
		width = 20
	}
	lines := strings.Split(ansi.Hardwrap(text, width, false), "\n")
	if len(lines) > liveTailLines {
		lines = lines[len(lines)-liveTailLines:]
	}
	return strings.Join(lines, "\n")
}

// isToolLine reports whether a flushed chunk carries a tool call line, which is
// how the status row knows the run is executing rather than thinking. The line
// is written by cli.App.collect, so the marker is its own.
func isToolLine(text string) bool { return strings.Contains(text, "[工具 ") }

// hasVisibleText reports whether a chunk has anything on screen once ANSI codes
// are stripped.
func hasVisibleText(text string) bool { return strings.TrimSpace(ansi.Strip(text)) != "" }

// approvalPrompt is the dispatch confirmation, drawn inside the live area
// instead of being printed: it has to disappear when it is answered.
func (m *Model) approvalPrompt() string {
	top := m.currentApproval()
	if top == nil {
		return ""
	}
	ap := top.request.Approval
	instruction := ansi.Truncate(ap.Instruction, m.width-2, "…")
	head := fmt.Sprintf("派发任务：%s", instruction)
	meta := fmt.Sprintf("目录 %s · 步数上限 %d", ap.Workdir, ap.MaxSteps)
	ask := fmt.Sprintf("[y/N/理由] > %s", m.reason.String())
	return strings.Join([]string{
		userStyle.Render(head),
		dimStyle.Render(ansi.Truncate(meta, m.width-2, "…")),
		ask,
	}, "\n")
}

// statusLine is model, budget, and state, in one dim row. While there is work
// in flight it leads with the current spinner frame, which is the only moving
// thing in the whole live area.
func (m *Model) statusLine() string {
	parts := make([]string, 0, 4)
	if m.status.spinning() {
		parts = append(parts, taichiFrames[m.spinFrame])
	}
	if m.model != "" {
		parts = append(parts, m.model)
	}
	if m.budget > 0 {
		parts = append(parts, fmt.Sprintf("预算 %d tok", m.budget))
	}
	parts = append(parts, m.status.String())
	return dimStyle.Render(ansi.Truncate(strings.Join(parts, " · "), m.width, "…"))
}
