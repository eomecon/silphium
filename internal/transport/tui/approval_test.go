package tui

import (
	"context"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/tools"

	tea "charm.land/bubbletea/v2"
)

// key builds a printable key press, the way the program delivers typing.
func press(text string) tea.KeyPressMsg {
	return tea.KeyPressMsg{Text: text, Code: []rune(text)[0]}
}

// enterKey is the send key.
func enterKey() tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: tea.KeyEnter}
}

// TestApprovalDoesNotBlockUpdate is the rule that makes the round trip work:
// Update queues the request and returns while the core's goroutine is still
// waiting, and the answer then reaches that goroutine.
func TestApprovalDoesNotBlockUpdate(t *testing.T) {
	m := New(Options{})
	sent := make(chan tea.Msg, 4)
	m.Attach(func(msg tea.Msg) { sent <- msg })

	decisions := make(chan tools.Decision, 1)
	ap := tools.Approval{Instruction: "改 README", Workdir: "/tmp", MaxSteps: 5}
	go func() {
		d, err := m.Approver()(context.Background(), ap)
		if err != nil {
			t.Errorf("approve 返回错误: %v", err)
			return
		}
		decisions <- d
	}()

	var req ApprovalRequest
	select {
	case msg := <-sent:
		var ok bool
		req, ok = msg.(ApprovalRequest)
		if !ok {
			t.Fatalf("approve 投递的消息类型是 %T，期望 ApprovalRequest", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("approve 没有把请求投递给程序")
	}

	// Update must return with the request still unanswered.
	done := make(chan struct{})
	go func() {
		_, _ = m.Update(req)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Update 在等审批答复，阻塞了")
	}
	if m.status != statusApproval {
		t.Fatalf("状态是 %v，期望等确认", m.status)
	}
	select {
	case d := <-decisions:
		t.Fatalf("答复之前 approve 就返回了: %+v", d)
	default:
	}

	// y approves.
	m.Update(press("y"))
	select {
	case d := <-decisions:
		if !d.Approved {
			t.Fatalf("按 y 后得到 %+v，期望 Approved", d)
		}
	case <-time.After(time.Second):
		t.Fatal("按 y 后 approve 没有被唤醒")
	}
	if m.currentApproval() != nil {
		t.Fatal("答复之后请求没有出栈")
	}
}

// TestApprovalRejectWithReason covers the refusal path: the reason typed is what
// the model receives, and nothing errors, so the conversation continues.
func TestApprovalRejectWithReason(t *testing.T) {
	m := New(Options{})
	sent := make(chan tea.Msg, 4)
	m.Attach(func(msg tea.Msg) { sent <- msg })

	decisions := make(chan tools.Decision, 1)
	go func() {
		d, err := m.Approver()(context.Background(), tools.Approval{Instruction: "删除文件"})
		if err != nil {
			t.Errorf("approve 返回错误: %v", err)
			return
		}
		decisions <- d
	}()

	req := (<-sent).(ApprovalRequest)
	m.Update(req)

	for _, r := range []string{"太", "危", "险"} {
		m.Update(press(r))
	}
	m.Update(enterKey())

	select {
	case d := <-decisions:
		if d.Approved {
			t.Fatal("输入理由后回车却批准了任务")
		}
		if d.Reason != "太危险" {
			t.Fatalf("拒绝理由 %q，期望 %q", d.Reason, "太危险")
		}
	case <-time.After(time.Second):
		t.Fatal("输入理由后回车没有唤醒 approve")
	}
}

// TestApprovalPlainReject covers n: refusal with the default reason, no typing.
func TestApprovalPlainReject(t *testing.T) {
	m := New(Options{})
	sent := make(chan tea.Msg, 4)
	m.Attach(func(msg tea.Msg) { sent <- msg })

	decisions := make(chan tools.Decision, 1)
	go func() {
		d, _ := m.Approver()(context.Background(), tools.Approval{Instruction: "执行"})
		decisions <- d
	}()
	m.Update((<-sent).(ApprovalRequest))
	m.Update(press("n"))

	select {
	case d := <-decisions:
		if d.Approved || d.Reason != "用户拒绝" {
			t.Fatalf("按 n 后得到 %+v，期望拒绝且理由为 用户拒绝", d)
		}
	case <-time.After(time.Second):
		t.Fatal("按 n 后 approve 没有被唤醒")
	}
}

// TestApprovalCancelledRun proves a cancelled run does not leave the tool
// waiting forever: the wait ends with the CLI's own "已取消" reason.
func TestApprovalCancelledRun(t *testing.T) {
	m := New(Options{})
	ctx, cancel := context.WithCancel(context.Background())
	sent := make(chan tea.Msg, 4)
	m.Attach(func(msg tea.Msg) { sent <- msg })

	type result struct {
		d   tools.Decision
		err error
	}
	out := make(chan result, 1)
	go func() {
		d, err := m.Approver()(ctx, tools.Approval{Instruction: "执行"})
		out <- result{d, err}
	}()
	<-sent // the request reaches the program and is deliberately never answered
	cancel()

	select {
	case got := <-out:
		if got.err != nil {
			t.Fatalf("取消后 approve 返回错误: %v", got.err)
		}
		if got.d.Approved || got.d.Reason != "已取消" {
			t.Fatalf("取消后得到 %+v，期望 已取消", got.d)
		}
	case <-time.After(time.Second):
		t.Fatal("取消之后 approve 还在等")
	}
}
