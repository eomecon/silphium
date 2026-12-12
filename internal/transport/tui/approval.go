package tui

import (
	"context"
	"strings"
	"sync"

	"github.com/eomecon/silphium/internal/tools"

	tea "charm.land/bubbletea/v2"
)

// ApprovalRequest is one exec_task dispatch waiting for a human answer.
//
// It travels the other way round from most messages: the approve callback runs
// on the core's goroutine and cannot read a line from the terminal any more
// (the TUI owns the keys), so it sends this request to Update and waits on
// Reply. Update must never wait for Reply: it only queues the request and
// redraws, which is what keeps a pending dispatch from freezing the input box.
type ApprovalRequest struct {
	Approval tools.Approval
	// Reply is buffered with room for one decision, so answering after the run
	// was cancelled cannot block.
	Reply chan<- tools.Decision
}

// pendingApproval is one queued request plus the guarantee that its channel is
// written exactly once: a second write would block on a reader that is gone.
type pendingApproval struct {
	request ApprovalRequest
	once    sync.Once
}

// answer delivers the decision, at most once.
func (p *pendingApproval) answer(d tools.Decision) {
	p.once.Do(func() { p.request.Reply <- d })
}

// Approver returns the approve callback for the tool registry.
//
// The signature is the synchronous one tools.Registry expects; only the inside
// is a round trip. A cancelled run fails the wait immediately with the same
// "已取消" reason the CLI uses, and a refusal never aborts the conversation.
func (m *Model) Approver() func(context.Context, tools.Approval) (tools.Decision, error) {
	return func(ctx context.Context, ap tools.Approval) (tools.Decision, error) {
		reply := make(chan tools.Decision, 1)
		m.deliver(ApprovalRequest{Approval: ap, Reply: reply})
		select {
		case d := <-reply:
			return d, nil
		case <-ctx.Done():
			return tools.Decision{Reason: "已取消"}, nil
		}
	}
}

// deliver hands a message to the program, dropping it when no program is
// attached yet (only reachable before Run starts, when no tool can ask).
func (m *Model) deliver(msg tea.Msg) {
	m.mu.Lock()
	send := m.send
	m.mu.Unlock()
	if send != nil {
		send(msg)
	}
}

// Attach binds the program's Send. The approver needs it, because it runs off
// the Update goroutine.
func (m *Model) Attach(send func(tea.Msg)) {
	m.mu.Lock()
	m.send = send
	m.mu.Unlock()
}

// pushApproval queues one request and puts the status row into "等确认".
func (m *Model) pushApproval(req ApprovalRequest) {
	m.pending = append(m.pending, &pendingApproval{request: req})
	m.status = statusApproval
	m.reason.Reset()
}

// currentApproval is the request at the top of the stack, or nil.
func (m *Model) currentApproval() *pendingApproval {
	if len(m.pending) == 0 {
		return nil
	}
	return m.pending[len(m.pending)-1]
}

// resolveApproval answers the top request and pops it.
func (m *Model) resolveApproval(d tools.Decision) {
	top := m.currentApproval()
	if top == nil {
		return
	}
	top.answer(d)
	m.pending = m.pending[:len(m.pending)-1]
	m.reason.Reset()
	if len(m.pending) > 0 {
		m.status = statusApproval
		return
	}
	if m.running {
		m.status = statusThinking
		return
	}
	m.status = statusIdle
}

// handleApprovalKey consumes a keystroke while a dispatch is pending. It
// reports false when the key is not an answer, so the caller can route it
// elsewhere.
//
// y approves. n refuses with the default reason. Any other text is the reason,
// and Enter sends the refusal with it: the model receives that reason and can
// keep answering, which is the CLI behaviour this must not lose.
func (m *Model) handleApprovalKey(msg tea.KeyPressMsg) bool {
	if m.currentApproval() == nil {
		return false
	}
	switch key := msg.String(); {
	case key == keyApprove:
		m.resolveApproval(tools.Decision{Approved: true})
		return true
	case key == keyReject:
		m.resolveApproval(tools.Decision{Reason: "用户拒绝"})
		return true
	case key == keySend:
		reason := strings.TrimSpace(m.reason.String())
		if reason == "" {
			reason = "用户拒绝"
		}
		m.resolveApproval(tools.Decision{Reason: reason})
		return true
	case key == "backspace":
		text := []rune(m.reason.String())
		if len(text) > 0 {
			m.reason.Reset()
			m.reason.WriteString(string(text[:len(text)-1]))
		}
		return true
	case msg.Text != "":
		m.reason.WriteString(msg.Text)
		return true
	}
	return false
}
