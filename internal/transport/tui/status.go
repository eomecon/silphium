package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// status is the state word at the left of the live status row.
type status int

const (
	statusIdle status = iota
	statusThinking
	statusTool
	statusApproval
	statusCompacting
)

// String is what the user reads.
func (s status) String() string {
	switch s {
	case statusThinking:
		return "思考中"
	case statusTool:
		return "执行任务"
	case statusApproval:
		return "等确认"
	case statusCompacting:
		return "压缩中"
	default:
		return "空闲"
	}
}

// spinning reports whether the status row should animate. Only real work does:
// an idle program that keeps waking up every 120ms is a battery drain on a
// laptop for a row that shows the same word anyway.
func (s status) spinning() bool { return s != statusIdle }

// taichiFrames is the spinner: the four half-disc glyphs, once each.
//
// Unicode has one tai chi glyph (☯) and no rotated variants of it, and a
// terminal cannot rotate a character, so the motion has to come from changing
// the glyph. These four half-discs are the closest thing: the lit half moves
// once around the circle, one frame per quarter turn.
//
// Four frames at 120ms is a 480ms lap, which is what the eye sees. Listing the
// same four twice would not add a fifth picture — the second pass is identical
// to the first, so the visible lap would still be 480ms while the timer woke
// up twice as often. The shorter list is therefore the same animation for half
// the wakeups, which is why it is not padded out to eight.
var taichiFrames = []string{"◐", "◓", "◑", "◒"}

// spinInterval is one frame. 120ms is brisk enough to read as motion on a
// terminal that may not repaint between frames, and slow enough that a
// four-frame loop costs four wakeups a second instead of a continuous drain.
// With the four frames above that is a 480ms lap.
const spinInterval = 120 * time.Millisecond

// spinMsg is one frame of the spinner. It carries nothing: the frame index
// lives on the model, and the only fact the message needs to convey is that
// the timer fired.
type spinMsg struct{}

// tickSpin schedules the next frame. Tick, not Every: the interval should be
// measured from now, not rounded to the system clock, or the last frame of a
// second would be shorter than the others.
func tickSpin() tea.Cmd {
	return tea.Tick(spinInterval, func(time.Time) tea.Msg { return spinMsg{} })
}
