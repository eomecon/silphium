package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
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
		// The input box is at the top of the live area, so the cursor Y is
		// the textarea's own row offset (0 for a single-line input).
		if want := m.linesAboveInput(); v.Cursor.Y != want {
			t.Fatalf("输入 %q 后光标 Y=%d，期望 %d（输入框在顶部，偏移为 0）", typed, v.Cursor.Y, want)
		}
		// Display width, not len: two Chinese characters are four columns.
		want := inputPromptWidth + ansi.StringWidth(typed)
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

	// Status following the stream: text means thinking, a tool line means
	// executing.
	if m.status != statusThinking {
		t.Fatalf("状态是 %v，期望思考中", m.status)
	}
	m.appendStream("\n[工具 recall_memory {\"q\":\"x\"}]\n")
	if m.status != statusTool {
		t.Fatalf("工具行之后状态是 %v，期望执行任务", m.status)
	}
}

// TestLayoutInputOnTop: the input box is the first line of the live area, the
// status row follows. This is the layout flip from the original design where
// the status row sat above the input.
func TestLayoutInputOnTop(t *testing.T) {
	m := New(Options{})
	m.Init()
	m.SetHeader("test-model", 1000)
	m.input.SetValue("hello")

	view := m.liveView()
	lines := strings.Split(view, "\n")
	if len(lines) < 2 {
		t.Fatalf("liveView 只有 %d 行，期望至少 2 行（输入框 + 状态行）", len(lines))
	}
	// The first line must contain the input prompt.
	if !strings.Contains(lines[0], "你>") {
		t.Fatalf("第一行 %q 不包含输入框 prompt '你>'", lines[0])
	}
	// The second line must be the status row (contains the model name).
	if !strings.Contains(lines[1], "test-model") {
		t.Fatalf("第二行 %q 不包含状态行模型名 'test-model'", lines[1])
	}
}

// TestMultilinePromptOnlyOnTheFirstLine: a Ctrl+J continuation is the same
// message, so it may not be labelled a second time. The textarea's static
// Prompt draws on every line, which turned three typed lines into three
// "你> " rows and made one message look like three. The continuation keeps a
// blank of the label's display width instead of an empty string: without the
// padding the words on the continuation start four columns left of the first
// line, so they do not line up in one column.
func TestMultilinePromptOnlyOnTheFirstLine(t *testing.T) {
	m := New(Options{})
	m.Init()

	if want := 4; inputPromptWidth != want {
		t.Fatalf("inputPromptWidth=%d，期望 %d（两个汉字 + 一个空格）", inputPromptWidth, want)
	}

	// Type three lines the way the user does: Ctrl+J between them.
	typed := []string{"第一行内容", "第二行内容", "第三行"}
	for i, line := range typed {
		if i > 0 {
			m.Update(tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
		}
		m.input.InsertString(line)
	}
	if got := m.input.Value(); got != strings.Join(typed, "\n") {
		t.Fatalf("输入框内容 %q，期望三行用换行分隔", got)
	}

	lines := strings.Split(ansi.Strip(m.input.View()), "\n")
	if len(lines) < len(typed) {
		t.Fatalf("输入框只渲染了 %d 行，期望至少 %d 行", len(lines), len(typed))
	}
	for i, line := range lines[:len(typed)] {
		prefix := ansi.Cut(line, 0, inputPromptWidth)
		body := ansi.Cut(line, inputPromptWidth, inputPromptWidth+ansi.StringWidth(typed[i]))
		if i == 0 {
			if prefix != inputPrompt {
				t.Fatalf("第 1 行前缀 %q，期望 %q", prefix, inputPrompt)
			}
		} else if strings.TrimSpace(prefix) != "" || ansi.StringWidth(prefix) != inputPromptWidth {
			t.Fatalf("第 %d 行前缀 %q：续行只能是与提示符等宽的空白（%d 列）", i+1, prefix, inputPromptWidth)
		}
		if body != typed[i] {
			t.Fatalf("第 %d 行正文 %q，期望 %q（文字左边缘应与第一行对齐）", i+1, body, typed[i])
		}
	}

	// The cursor rides after the prompt on the line it is on. Move it into the
	// second line and it must still sit at the text, not at the box edge.
	m.input.CursorDown()
	if cur := m.View().Cursor; cur == nil {
		t.Fatal("多行输入时 View().Cursor 为 nil，IME 候选框会失去锚点")
	}
}
