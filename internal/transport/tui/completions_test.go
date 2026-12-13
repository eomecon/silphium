package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// TestMatchCompletionsPrefix: prefix matching covers exact commands, partial
// prefixes that match several, and the bare "/" that lists everything.
func TestMatchCompletionsPrefix(t *testing.T) {
	// Bare slash matches all commands.
	all := matchCompletions("/")
	if len(all) != len(slashCommands) {
		t.Fatalf("/ 匹配 %d 条，期望 %d 条（全部命令）", len(all), len(slashCommands))
	}

	// "/mem" matches /mem, /memo, /mem --search, /mem show, etc.
	mem := matchCompletions("/mem")
	if len(mem) < 3 {
		t.Fatalf("/mem 只匹配 %d 条，期望至少 3 条（/mem, /memo, /mem --search 等）", len(mem))
	}
	for _, cmd := range mem {
		if !strings.HasPrefix(cmd, "/mem") {
			t.Fatalf("/mem 匹配了不以 /mem 开头的命令: %q", cmd)
		}
	}

	// "/memo" matches exactly one command.
	memo := matchCompletions("/memo")
	if len(memo) != 1 || memo[0] != "/memo" {
		t.Fatalf("/memo 匹配 %v，期望 [/memo]", memo)
	}

	// "/xyz" matches nothing.
	none := matchCompletions("/xyz")
	if len(none) != 0 {
		t.Fatalf("/xyz 匹配 %d 条，期望 0 条", len(none))
	}
}

// TestCompletionPopupOpensAndCloses: typing "/" opens the popup, typing a
// non-slash prefix closes it, and Esc dismisses it.
func TestCompletionPopupOpensAndCloses(t *testing.T) {
	m := New(Options{})
	m.Init()

	// Typing "/" opens the popup.
	m.input.SetValue("/")
	m.updateCompletions()
	if !m.showCompletions {
		t.Fatal("输入 / 后补全弹窗没有打开")
	}
	if len(m.completions) == 0 {
		t.Fatal("补全列表为空")
	}

	// Typing a non-slash value closes it.
	m.input.SetValue("hello")
	m.updateCompletions()
	if m.showCompletions {
		t.Fatal("输入非 / 开头的内容后补全弹窗仍打开")
	}

	// Typing "/mem" opens it again with a filtered list.
	m.input.SetValue("/mem")
	m.updateCompletions()
	if !m.showCompletions {
		t.Fatal("输入 /mem 后补全弹窗没有打开")
	}
	for _, cmd := range m.completions {
		if !strings.HasPrefix(cmd, "/mem") {
			t.Fatalf("补全列表包含不匹配的项: %q", cmd)
		}
	}
}

// TestCompletionNavigation: up/down arrows move the selection within bounds.
func TestCompletionNavigation(t *testing.T) {
	m := New(Options{})
	m.Init()
	m.input.SetValue("/mem")
	m.updateCompletions()
	if !m.showCompletions {
		t.Fatal("补全弹窗没有打开")
	}
	n := len(m.completions)
	if n < 2 {
		t.Fatal("补全列表不足 2 条，无法测试导航")
	}

	// Initial index is 0.
	if m.completionIndex != 0 {
		t.Fatalf("初始索引 %d，期望 0", m.completionIndex)
	}

	// Down arrow moves forward.
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.completionIndex != 1 {
		t.Fatalf("按下箭头后索引 %d，期望 1", m.completionIndex)
	}

	// Up arrow moves back.
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.completionIndex != 0 {
		t.Fatalf("按上箭头后索引 %d，期望 0", m.completionIndex)
	}

	// Up at the top stays at 0.
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.completionIndex != 0 {
		t.Fatalf("顶部按上箭头后索引 %d，期望 0", m.completionIndex)
	}

	// Down to the bottom and one more stays at the last.
	for i := 0; i < n+5; i++ {
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	if m.completionIndex != n-1 {
		t.Fatalf("底部按下箭头后索引 %d，期望 %d", m.completionIndex, n-1)
	}
}

// TestCompletionAccept: Tab fills the input with the selected command plus a
// trailing space and closes the popup.
func TestCompletionAccept(t *testing.T) {
	m := New(Options{})
	m.Init()
	m.input.SetValue("/mem")
	m.updateCompletions()
	if !m.showCompletions {
		t.Fatal("补全弹窗没有打开")
	}

	// Select the second item.
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	selected := m.completions[m.completionIndex]

	// Tab accepts.
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.showCompletions {
		t.Fatal("Tab 之后补全弹窗仍打开")
	}
	want := selected + " "
	if m.input.Value() != want {
		t.Fatalf("Tab 之后输入框 %q，期望 %q", m.input.Value(), want)
	}
}

// TestCompletionEsc: Esc closes the popup without changing the input.
func TestCompletionEsc(t *testing.T) {
	m := New(Options{})
	m.Init()
	m.input.SetValue("/mem")
	m.updateCompletions()
	if !m.showCompletions {
		t.Fatal("补全弹窗没有打开")
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.showCompletions {
		t.Fatal("Esc 之后补全弹窗仍打开")
	}
	if m.input.Value() != "/mem" {
		t.Fatalf("Esc 之后输入框 %q，期望 /mem（不变）", m.input.Value())
	}
}

// TestCompletionViewRendering: the popup renders the right number of lines and
// marks the selected item.
func TestCompletionViewRendering(t *testing.T) {
	m := New(Options{})
	m.Init()
	m.input.SetValue("/")
	m.updateCompletions()
	if !m.showCompletions {
		t.Fatal("补全弹窗没有打开")
	}

	view := m.completionView()
	if view == "" {
		t.Fatal("补全视图为空")
	}
	lines := strings.Split(view, "\n")
	// The list is capped at completionMaxVisible; the rest scroll.
	expectedLines := len(m.completions)
	if expectedLines > completionMaxVisible {
		expectedLines = completionMaxVisible
	}
	if len(lines) != expectedLines {
		t.Fatalf("补全视图 %d 行，期望 %d 行", len(lines), expectedLines)
	}
	// The first line (index 0) must contain the selection marker.
	if !strings.Contains(lines[0], "▸") {
		t.Fatalf("选中项没有 ▸ 标记: %q", lines[0])
	}
}
