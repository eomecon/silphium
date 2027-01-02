package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// mail.go fills in the subject / sender / body of a new-mail event.
//
// Real user_mail_message_created payloads (dws --flatten) carry only email,
// email_uid and message_id (stableMimeId) — no subject, sender or body — so
// normalizeMail on its own lands every mail as 「新邮件」 with empty fields.
// The content comes from `dws mail message get --email <email> --id <message_id>
// --format json`, whose reply is:
//
//	{"success":"true","message":{"id":"…","subject":"…",
//	  "from":{"email":"…","name":"…"},"markdownBody":"…","body":"…",
//	  "receivedDateTime":"2027-01-01T23:41:00Z","bodyHasMore":false,…}}
//
// The lookup is best effort: when dws cannot answer the event is still
// recorded as 「新邮件」 and the next start's backfill tries again.

// mailFallbackTitle is the title normalizeMail uses when nothing about the
// mail's content is known yet.
const mailFallbackTitle = "新邮件"

// mailDetailTimeout bounds one `dws mail message get` lookup.
const mailDetailTimeout = 10 * time.Second

// mailDetail is the subset of a mail message the inbox shows.
type mailDetail struct {
	Subject string
	From    string
	Body    string
}

// parseMailDetail reads the JSON printed by `dws mail message get`.
func parseMailDetail(out string) (mailDetail, error) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		return mailDetail{}, fmt.Errorf("解析 dws mail message get 输出失败: %w", err)
	}
	if ok, has := doc["success"]; has && !truthy(ok) {
		return mailDetail{}, errors.New("dws mail message get 返回 success=false")
	}
	msg, _ := doc["message"].(map[string]any)
	if msg == nil {
		if res, ok := doc["result"].(map[string]any); ok {
			msg, _ = res["message"].(map[string]any)
		}
	}
	if msg == nil && doc["subject"] != nil {
		msg = doc
	}
	if msg == nil {
		return mailDetail{}, errors.New("dws mail message get 输出缺少 message")
	}
	body := strings.TrimSpace(anyToString(msg["body"]))
	if body == "" {
		body = strings.TrimSpace(anyToString(msg["markdownBody"]))
	}
	return mailDetail{
		Subject: strings.TrimSpace(anyToString(msg["subject"])),
		From:    strings.TrimSpace(anyToString(msg["from"])),
		Body:    body,
	}, nil
}

// truthy accepts the shapes dws uses for success: bool true or the string
// "true" (the real mail reply prints "success":"true").
func truthy(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	s := strings.TrimSpace(anyToString(v))
	return strings.EqualFold(s, "true") || s == "1"
}

// fetchMailDetail reads one message's content through dws.
func fetchMailDetail(ctx context.Context, bin string, run runFn, email, msgID string) (mailDetail, error) {
	out, err := run(ctx, bin, "mail", "message", "get", "--email", email, "--id", msgID, "--format", "json")
	if err != nil {
		return mailDetail{}, err
	}
	return parseMailDetail(out)
}

// mailNeedsDetail reports whether a normalized mail event still lacks what
// the new-mail payload never carries.
func mailNeedsDetail(ev Event) bool {
	return ev.Title == mailFallbackTitle || ev.SenderName == "" || ev.Body == ""
}

// applyMailDetail rewrites the content fields of ev from detail. Empty detail
// fields leave ev as is; the title falls back to the body's first line like
// normalizeMail does.
func applyMailDetail(ev Event, detail mailDetail) Event {
	if detail.Subject != "" || detail.Body != "" {
		title := strings.TrimSpace(detail.Subject)
		if title == "" {
			title = titleFromBody(detail.Body)
		}
		if title != "" {
			ev.Title = clipRunes(title, MaxTitleRunes)
		}
	}
	if detail.From != "" {
		ev.SenderName = detail.From
	}
	if detail.Body != "" {
		ev.Body, ev.BodyTruncated = truncateBody(detail.Body)
	}
	return ev
}

// decorateMail enriches a freshly normalized mail event whose payload carried
// only ids. Only active services shell out to dws (unit tests drive handleLine
// directly); on any failure ev is returned unchanged.
func (s *Service) decorateMail(ctx context.Context, raw map[string]any, ev Event) Event {
	if !mailNeedsDetail(ev) || !s.started.Load() {
		return ev
	}
	email := lookupStr(raw, "email", "to", "mailbox", "account")
	if email == "" {
		return ev
	}
	cctx, cancel := context.WithTimeout(ctx, mailDetailTimeout)
	defer cancel()
	detail, err := fetchMailDetail(cctx, s.binPath(), s.run, email, ev.ExternalID)
	if err != nil {
		fmt.Printf("events: 获取邮件详情失败（%s）: %v\n", ev.ExternalID, err)
		return ev
	}
	return applyMailDetail(ev, detail)
}

// backfillMailDetails enriches mail events recorded before the detail lookup
// existed (title 「新邮件」 / empty sender or body). Idempotent: rows that
// already carry the content are not selected again.
func (s *Service) backfillMailDetails(ctx context.Context) {
	if s.st == nil {
		return
	}
	events, err := s.st.MailEventsForBackfill(ctx)
	if err != nil {
		fmt.Printf("events: 读取邮件事件（内容回填）失败: %v\n", err)
		return
	}
	for _, ev := range events {
		if ev.ConversationName == "" || ev.ExternalID == "" {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, mailDetailTimeout)
		detail, err := fetchMailDetail(cctx, s.binPath(), s.run, ev.ConversationName, ev.ExternalID)
		cancel()
		if err != nil {
			fmt.Printf("events: 回填邮件 %s 详情失败: %v\n", ev.ExternalID, err)
			continue
		}
		updated := applyMailDetail(ev, detail)
		if updated.Title == ev.Title && updated.Body == ev.Body && updated.SenderName == ev.SenderName {
			continue
		}
		if err := s.st.UpdateEventMailDetail(ctx, ev.ID, updated.Title, updated.Body, updated.BodyTruncated, updated.SenderName); err != nil {
			fmt.Printf("events: 回填邮件 %s 内容失败: %v\n", ev.ID, err)
		}
	}
}
