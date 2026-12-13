package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// TestViewCursorFollowsTheCaret: the frame has to hand the terminal a real
// cursor at the caret, because an IME candidate window anchors to it. A
// textarea left in its default virtual-cursor mode draws a styled block inside
// the text and reports no cursor at all, so the real one never moves and the
// candidate box stays behind while the text moves on.
func TestViewCursorFollowsTheCaret(t *testing.T) {
	m := New(Options{})
	// Focus is what makes the textarea report a caret; Init does that.
	m.Init()
	if !m.input.Focused() {
		t.Fatal("Init 之后输入框仍未聚焦")
	}

	cases := []string{"ab", "你好", "abc你好"}
	for _, typed := range cases {
		m.input.SetValue(typed)
		v := m.View()
		if v.Cursor == nil {
			t.Fatalf("输入 %q 后 View().Cursor 为 nil，终端光标不会跟随", typed)
		}
		if want := m.linesAboveInput(); v.Cursor.Y != want {
			t.Fatalf("输入 %q 后光标 Y=%d，期望 %d（输入框所在行）", typed, v.Cursor.Y, want)
		}
		// Display width, not len: two Chinese characters are four columns.
		want := ansi.StringWidth(m.input.Prompt) + ansi.StringWidth(typed)
		if v.Cursor.X != want {
			t.Fatalf("输入 %q 后光标 X=%d，期望 %d（prompt 宽度 + 已输入显示宽度）", typed, v.Cursor.X, want)
		}
	}

	// A blurred box has nothing to put a cursor on; leaving one in place would
	// park a stale caret in the middle of the live area.
	m.input.Blur()
	if v := m.View(); v.Cursor != nil {
		t.Fatalf("失焦后 View().Cursor 仍为 %+v，期望 nil", v.Cursor)
	}
}

// TestStreamTailKeepsLastLinesAndColumns: the live area shows a tail, never the
// whole answer, and its width is counted in display columns so a Chinese line
// wraps where it looks like it should rather than at a byte count.
func TestStreamTailKeepsLastLinesAndColumns(t *testing.T) {
	m := New(Options{})
	m.resize(20)

	for i := 0; i < 40; i++ {
		m.appendStream("第" + strings.Repeat("字", 18) + "\n")
	}
	tail := m.streamTail()

	lines := strings.Split(tail, "\n")
	if len(lines) != liveTailLines {
		t.Fatalf("尾巴有 %d 行，期望 %d 行", len(lines), liveTailLines)
	}
	for _, line := range lines {
		if width := ansi.StringWidth(line); width > 20 {
			t.Fatalf("行宽 %d 超过终端 20 列: %q", width, line)
		}
	}

	// Status follows the stream: text means thinking, a tool line means
	// executing.
	if m.status != statusThinking {
		t.Fatalf("状态是 %v，期望思考中", m.status)
	}
	m.appendStream("\n[工具 recall_memory {\"q\":\"x\"}]\n")
	if m.status != statusTool {
		t.Fatalf("工具行之后状态是 %v，期望执行任务", m.status)
	}
}
