package tui

import (
	"strings"
)

// slashCommands is the full list of slash commands the TUI offers. The order
// matches the grouping in memoryUsage: memory commands first, then history,
// then session control. Each entry is the command word the user types; the
// completion list shows them verbatim so the user can pick one.
var slashCommands = []string{
	"/memo",
	"/adopt",
	"/drop",
	"/mem",
	"/mem --search",
	"/mem show",
	"/mem edit",
	"/mem merge",
	"/mem forget",
	"/mem restore",
	"/mem pin",
	"/mem unpin",
	"/mem stale-suggest",
	"/mem tidy",
	"/compact",
	"/history",
	"/exit",
	"/quit",
}

// completionMaxVisible bounds the popup: past this the list scrolls, keeping
// the selected item in view. Ten rows fit comfortably above a 30-line pane
// without eating the status row.
const completionMaxVisible = 10

// matchCompletions returns the commands whose first word starts with prefix.
// An empty prefix (just "/") matches everything; a prefix like "/mem" matches
// "/mem", "/memo", "/mem --search", etc. The match is case-sensitive because
// the command set is small and fixed.
func matchCompletions(prefix string) []string {
	if prefix == "" || prefix == "/" {
		return append([]string(nil), slashCommands...)
	}
	var out []string
	for _, cmd := range slashCommands {
		if strings.HasPrefix(cmd, prefix) {
			out = append(out, cmd)
		}
	}
	return out
}

// completionView renders the popup when completions are active, or an empty
// string when they are not. The popup sits between the input box and the
// status row in the live area.
func (m *Model) completionView() string {
	if !m.showCompletions || len(m.completions) == 0 {
		return ""
	}
	// Scroll the window so the selected item is always visible.
	start, end := 0, len(m.completions)
	if end > completionMaxVisible {
		// Keep the selected row inside the window.
		if m.completionIndex < m.completionScroll {
			m.completionScroll = m.completionIndex
		}
		if m.completionIndex >= m.completionScroll+completionMaxVisible {
			m.completionScroll = m.completionIndex - completionMaxVisible + 1
		}
		start = m.completionScroll
		end = start + completionMaxVisible
		if end > len(m.completions) {
			end = len(m.completions)
			start = end - completionMaxVisible
		}
	}
	var b strings.Builder
	for i := start; i < end; i++ {
		if i > start {
			b.WriteString("\n")
		}
		cmd := m.completions[i]
		if i == m.completionIndex {
			b.WriteString(completionSelectedStyle.Render("▸ " + cmd))
		} else {
			b.WriteString(completionStyle.Render("  " + cmd))
		}
	}
	return b.String()
}

// updateCompletions is called after every input change. It opens the popup
// when the box starts with "/" and closes it otherwise. The index resets to 0
// because the match set changed.
func (m *Model) updateCompletions() {
	val := m.input.Value()
	if strings.HasPrefix(val, "/") && !strings.Contains(val, "\n") {
		m.completions = matchCompletions(val)
		if len(m.completions) > 0 {
			m.showCompletions = true
			m.completionIndex = 0
			m.completionScroll = 0
			return
		}
	}
	m.closeCompletions()
}

// closeCompletions hides the popup and resets the scroll.
func (m *Model) closeCompletions() {
	m.showCompletions = false
	m.completions = nil
	m.completionIndex = 0
	m.completionScroll = 0
}

// acceptCompletion replaces the input box content with the selected command
// plus a trailing space (so the user can type arguments immediately), then
// closes the popup.
func (m *Model) acceptCompletion() {
	if !m.showCompletions || len(m.completions) == 0 {
		return
	}
	cmd := m.completions[m.completionIndex]
	m.input.SetValue(cmd + " ")
	// Move the cursor to the end of the new value.
	m.input.CursorEnd()
	m.closeCompletions()
}
