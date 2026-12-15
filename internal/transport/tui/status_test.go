package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// TestTaichiFrames: four half-disc glyphs, each exactly once. Repeating one
// would add no new picture while doubling the wakeups, so the list is kept to
// the four distinct frames.
func TestTaichiFrames(t *testing.T) {
	if len(taichiFrames) != 4 {
		t.Fatalf("帧数是 %d，期望 4", len(taichiFrames))
	}
	want := []string{"◐", "◓", "◑", "◒"}
	for i, glyph := range want {
		if taichiFrames[i] != glyph {
			t.Fatalf("第 %d 帧是 %q，期望 %q", i, taichiFrames[i], glyph)
		}
	}
	// Four distinct glyphs: a repeated frame would look like a stutter, and an
	// all-identical list would still satisfy the index checks above.
	distinct := map[string]bool{}
	for _, glyph := range taichiFrames {
		distinct[glyph] = true
	}
	if len(distinct) != len(taichiFrames) {
		t.Fatalf("不重复的字形有 %d 个，期望 %d 个（否则看起来没有在转）",
			len(distinct), len(taichiFrames))
	}
}

// TestIdleDoesNotScheduleSpins: an idle program must not keep waking up. Both
// ways in — a spinMsg that arrives after the run settled, and a fresh model
// asked to start spinning — have to answer nil.
func TestIdleDoesNotScheduleSpins(t *testing.T) {
	m := New(Options{})
	if m.status != statusIdle {
		t.Fatalf("新模型状态是 %v，期望空闲", m.status)
	}
	if cmd := m.startSpin(); cmd != nil {
		t.Fatal("空闲时 startSpin 排了 tick")
	}
	_, cmd := m.Update(spinMsg{})
	if cmd != nil {
		t.Fatal("空闲时收到 spinMsg 又排了下一个 tick，程序会永远醒着")
	}
	// Repeating it must stay nil: this is the "never renew itself" case.
	for i := 0; i < 5; i++ {
		if _, again := m.Update(spinMsg{}); again != nil {
			t.Fatalf("空闲时第 %d 次 spinMsg 仍排了 tick", i+2)
		}
	}
	if m.spinning {
		t.Fatal("空闲状态下 spinning 仍为 true")
	}
}

// TestWorkingStatusesSpin: every state that means work schedules a tick, and
// only one chain exists no matter how many transitions ask for it.
func TestWorkingStatusesSpin(t *testing.T) {
	for _, s := range []status{statusThinking, statusTool, statusCompacting, statusApproval} {
		m := New(Options{})
		cmd := m.setStatus(s)
		if cmd == nil {
			t.Fatalf("进入 %v 没有排 tick，状态行不会动", s)
		}
		if !m.spinning {
			t.Fatalf("进入 %v 后 spinning 仍为 false", s)
		}
		// A second entry into the same state (every streamed chunk calls
		// setStatus again) must not start a second chain: two chains would
		// interleave and double the frame rate.
		if second := m.setStatus(s); second != nil {
			t.Fatalf("%v 状态下第二次 setStatus 又排了 tick，会出现两条链", s)
		}
	}
}

// TestSpinAdvancesAndReschedules: while a state animates, each tick moves the
// frame by one (wrapping) and schedules the next one.
func TestSpinAdvancesAndReschedules(t *testing.T) {
	m := New(Options{})
	m.setStatus(statusThinking)
	first := m.spinFrame

	for i := 1; i <= len(taichiFrames)+1; i++ {
		_, cmd := m.Update(spinMsg{})
		if cmd == nil {
			t.Fatalf("思考中第 %d 帧之后没有排下一个 tick", i)
		}
		if want := (first + i) % len(taichiFrames); m.spinFrame != want {
			t.Fatalf("第 %d 个 tick 之后帧是 %d，期望 %d", i, m.spinFrame, want)
		}
	}
	// Full circles come back to the same frame.
	if m.spinFrame != (first+len(taichiFrames)+1)%len(taichiFrames) {
		t.Fatalf("绕了一圈之后帧是 %d，期望回到起点附近", m.spinFrame)
	}
}

// TestSpinStopsWhenWorkSettles: the tick that arrives after the run settled is
// the last one. Reachable in practice because a tick is always in flight when
// the run finishes.
func TestSpinStopsWhenWorkSettles(t *testing.T) {
	m := New(Options{})
	m.setStatus(statusTool)

	m.settle(runFinishedMsg{err: nil})
	if m.status != statusIdle {
		t.Fatalf("settle 之后状态是 %v，期望空闲", m.status)
	}
	if _, cmd := m.Update(spinMsg{}); cmd != nil {
		t.Fatal("settle 之后迟到的 spinMsg 又续了 tick")
	}
	if m.spinning {
		t.Fatal("settle 之后 spinning 仍为 true，下一次工作会以为链还在")
	}
	// And the row goes back to work cleanly: the flag being false is what
	// allows a new chain.
	if cmd := m.setStatus(statusThinking); cmd == nil {
		t.Fatal("新一轮工作没有重新排 tick")
	}
}

// TestStatusLineShowsFrameOnlyWhileWorking: the glyph leads the row during
// work and disappears when idle.
func TestStatusLineShowsFrameOnlyWhileWorking(t *testing.T) {
	m := New(Options{})
	m.SetHeader("test-model", 8000)

	if line := m.statusLine(); strings.Contains(line, taichiFrames[0]) {
		t.Fatalf("空闲状态行里出现了帧图标: %q", line)
	}

	m.setStatus(statusThinking)
	m.spinFrame = 2
	// The row is dim-styled, so compare on the visible text.
	line := ansi.Strip(m.statusLine())
	if !strings.HasPrefix(line, taichiFrames[2]+" ") {
		t.Fatalf("状态行 %q 没有以当前帧 %q 开头", line, taichiFrames[2])
	}
	for _, want := range []string{"test-model", "预算 8000 tok", "思考中"} {
		if !strings.Contains(line, want) {
			t.Fatalf("状态行 %q 缺少 %q", line, want)
		}
	}
}

// TestSpinCmdCarriesSpinMsg: the scheduled command really produces a spinMsg,
// after the interval. Without this the chain could be scheduling nothing.
func TestSpinCmdCarriesSpinMsg(t *testing.T) {
	m := New(Options{})
	m.setStatus(statusThinking)
	cmd := m.startSpin()
	if cmd != nil {
		t.Fatalf("已经在转时 startSpin 返回了命令: %v", cmd)
	}
	m.spinning = false
	cmd = m.startSpin()
	if cmd == nil {
		t.Fatal("没有排 tick")
	}
	if msg := cmd(); msg == nil {
		t.Fatal("tick 命令返回了 nil 消息")
	} else if _, ok := msg.(spinMsg); !ok {
		t.Fatalf("tick 命令返回 %T，期望 spinMsg", msg)
	}
	// The interval has to be short enough to read as motion.
	if spinInterval > 250*time.Millisecond || spinInterval < 50*time.Millisecond {
		t.Fatalf("帧间隔 %v 不在 50–250ms 之间，观感会像卡住或像闪烁", spinInterval)
	}
}
