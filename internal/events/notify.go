package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Notifier pushes one event to the user as a DingTalk direct message. It is the
// only outbound DingTalk message this package ever sends (R7: 只积累不回应).
type Notifier interface {
	Notify(ctx context.Context, ev Event) error
}

type dwsNotifier struct {
	bin       string
	getBin    func() string
	getSelfID func() string
	baseURL   string
	run       runFn
}

// notifyText renders the direct message for one event: kind label + who, a
// short excerpt of the body, and the WebUI entry.
func notifyText(ev Event, url string) string {
	label := KindLabels[ev.Kind]
	if label == "" {
		label = ev.Kind
	}
	who := ev.SenderName
	if ev.Kind == KindIMGroup || ev.Kind == KindIMGroupAt {
		switch {
		case ev.ConversationName != "" && ev.SenderName != "":
			who = ev.ConversationName + " · " + ev.SenderName
		case ev.ConversationName != "":
			who = ev.ConversationName
		}
	}
	if who == "" {
		who = ev.ConversationName
	}
	head := "【" + label + "】"
	if who != "" {
		head += who
	}
	body := strings.TrimSpace(ev.Body)
	if body == "" {
		body = ev.Title
	}
	if r := []rune(body); len(r) > 200 {
		body = string(r[:200]) + "…"
	}
	lines := []string{head}
	if body != "" {
		lines = append(lines, body)
	}
	if url != "" {
		lines = append(lines, "查看："+url)
	}
	return strings.Join(lines, "\n")
}

func (n *dwsNotifier) Notify(ctx context.Context, ev Event) error {
	self := ""
	if n.getSelfID != nil {
		self = strings.TrimSpace(n.getSelfID())
	}
	if self == "" {
		return errors.New("未配置通知对象：在 ~/.silphium/config.toml 的 [events] 写 self_open_dingtalk_id（或让 dws contact user get-self 返回 openDingTalkId）")
	}
	text := notifyText(ev, n.baseURL)
	bin := n.bin
	if n.getBin != nil {
		if b := strings.TrimSpace(n.getBin()); b != "" {
			bin = b
		}
	}
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// dws 把无终端的调用视为非交互环境，写命令必须带 --yes，否则 exit 3
	// 要求交互确认（2027-01-01 真实私聊事件触发通知时实测）。
	if _, err := n.run(callCtx, bin, "chat", "+messages-send", "--as", "user",
		"--open-dingtalk-id", self, "--text", text, "--yes"); err != nil {
		return fmt.Errorf("dws 发送通知失败: %w", err)
	}
	return nil
}

// findJSONString walks decoded JSON and returns the first non-empty string
// stored under one of keys.
func findJSONString(v any, keys ...string) string {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range keys {
			if s, ok := t[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		for _, child := range t {
			if s := findJSONString(child, keys...); s != "" {
				return s
			}
		}
	case []any:
		for _, child := range t {
			if s := findJSONString(child, keys...); s != "" {
				return s
			}
		}
	}
	return ""
}

// resolveSelfID asks dws who the logged-in user is and returns their
// openDingTalkId. Any failure returns "" (each notification then reports the
// missing target).
func resolveSelfID(ctx context.Context, bin string, run runFn) string {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := run(cctx, bin, "contact", "user", "get-self", "--format", "json")
	if err != nil {
		return ""
	}
	var doc any
	if json.Unmarshal([]byte(out), &doc) != nil {
		return ""
	}
	return findJSONString(doc, "openDingTalkId", "open_dingtalk_id", "openDingTalkID")
}

// resolveMailUID returns the mailbox account UID used by the new-mail event
// subscription (`--email-uid`).
func resolveMailUID(ctx context.Context, bin string, run runFn) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := run(cctx, bin, "mail", "mailbox", "list", "--format", "json")
	if err != nil {
		return "", err
	}
	var doc any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		return "", fmt.Errorf("解析 dws mail mailbox list 输出失败: %w", err)
	}
	uid := findJSONString(doc, "emailUid", "email_uid", "emailUID")
	if uid == "" {
		return "", errors.New("dws mail mailbox list 没有返回 emailUid")
	}
	return uid, nil
}
