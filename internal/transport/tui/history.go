package tui

import (
	"strings"
)

// userLine is what the user submitted, rendered on one line. The TUI prints it
// the moment Enter is pressed, before the model has answered anything: the
// terminal should show what was sent while the reply is still being produced,
// not only once the turn settles.
func userLine(text string) string {
	return userStyle.Render("你> ") + text
}

// answerBlock is the model's half of one finished exchange, rendered once when
// it settles and then printed into the terminal's scrollback. The user line is
// already there (printed at submit), so it is not repeated here.
//
// Rendering happens once because scrollback is append-only: a block that were
// re-rendered while streaming would either duplicate lines or need the frame
// cache a full-screen UI would bring.
type answerBlock struct {
	// body is everything the run and its tool lines wrote, in order.
	body string
	// note is the transport's own line about how the run ended, empty for a
	// clean turn.
	note string
	err  string
}

// render is the answer and at most one closing note.
func (b answerBlock) render() string {
	var out strings.Builder
	out.WriteString(strings.TrimRight(b.body, "\n"))
	if b.note != "" {
		out.WriteString("\n")
		out.WriteString(dimStyle.Render(b.note))
	}
	if b.err != "" {
		out.WriteString("\n")
		out.WriteString(errorStyle.Render("出错: " + b.err))
	}
	return strings.TrimRight(out.String(), "\n")
}

// visible reports whether the run produced anything beyond the user line. A
// clean turn that wrote no text still prints its error; a turn that produced
// neither prints nothing and leaves the echoed user line alone.
func (b answerBlock) visible() bool {
	return strings.TrimSpace(b.body) != "" || b.err != ""
}
