package triage

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Sender delivers the final answer (after the user adopted or corrected the
// triage) back to the event's own conversation. It is the only outbound
// DingTalk message path in triage, and it is only called from Service.Send —
// which runs when the user explicitly clicks 「发送答复」.
type Sender interface {
	Send(ctx context.Context, ev Event, text string) error
}

// DwsSender sends through the dws CLI (`dws chat +messages-send --as user`).
// The target is taken from the event itself and nowhere else: im_private goes
// back to the event's sender_id, im_group_at goes back to the event's
// conversation_id. The event id is the dws idempotency key, so retrying a
// failed send never delivers two messages.
type DwsSender struct {
	// Bin is the dws executable (PATH name or absolute path); empty → "dws".
	Bin string
	// Run is a test seam: it replaces the exec call and returns combined output.
	Run func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// Send implements Sender.
func (d *DwsSender) Send(ctx context.Context, ev Event, text string) error {
	bin := strings.TrimSpace(d.Bin)
	if bin == "" {
		bin = "dws"
	}
	args := []string{"chat", "+messages-send", "--as", "user"}
	switch ev.Kind {
	case "im_private":
		if strings.TrimSpace(ev.SenderID) == "" {
			return errors.New("缺少私聊发送目标（事件没有 sender_id）")
		}
		args = append(args, "--open-dingtalk-id", ev.SenderID)
	case "im_group_at":
		if strings.TrimSpace(ev.ConversationID) == "" {
			return errors.New("缺少群聊发送目标（事件没有 conversation_id）")
		}
		args = append(args, "--group", ev.ConversationID)
	default:
		return ErrNotSendable
	}
	// dws treats a call without a terminal as non-interactive and requires
	// --yes on write commands (verified against a real private event, 0.13.6).
	args = append(args, "--text", text, "--idempotency-key", ev.ID, "--yes")

	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	run := d.Run
	if run == nil {
		run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).CombinedOutput()
		}
	}
	out, err := run(cctx, bin, args...)
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if r := []rune(msg); len(r) > 200 {
			msg = string(r[:200]) + "…"
		}
		if msg != "" {
			return fmt.Errorf("dws 发送失败: %v: %s", err, msg)
		}
		return fmt.Errorf("dws 发送失败: %v", err)
	}
	return nil
}
