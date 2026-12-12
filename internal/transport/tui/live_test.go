package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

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
