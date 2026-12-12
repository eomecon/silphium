package tui

import (
	"strings"
)

// historyBlock is one finished exchange, rendered exactly once when it settles
// and then printed into the terminal's scrollback.
//
// Rendering happens once because scrollback is append-only: a block that were
// re-rendered while streaming would either duplicate lines or need the frame
// cache a full-screen UI would bring.
type historyBlock struct {
	user string
	// body is everything the run and its tool lines wrote, in order.
	body string
	// note is the transport's own line about how the run ended, empty for a
	// clean turn.
	note string
	err  string
}

// render is the whole block as one string: the user line, the answer, and at
// most one closing note.
func (b historyBlock) render() string {
	var out strings.Builder
	out.WriteString(userStyle.Render("你> "))
	out.WriteString(b.user)
	if body := strings.TrimRight(b.body, "\n"); body != "" {
		out.WriteString("\n")
		out.WriteString(body)
	}
	if b.note != "" {
		out.WriteString("\n")
		out.WriteString(dimStyle.Render(b.note))
	}
	if b.err != "" {
		out.WriteString("\n")
		out.WriteString(errorStyle.Render("出错: " + b.err))
	}
	return out.String()
}

// visible reports whether anything but the user line survived. A run that
// produced no text (a cancelled start, a store failure) still prints its error.
func (b historyBlock) visible() bool {
	return strings.TrimSpace(b.user) != "" || strings.TrimSpace(b.body) != "" || b.err != ""
}
