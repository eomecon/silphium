package events

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// normalize.go turns raw dws NDJSON payloads (one JSON object per line,
// --flatten) into the normalized Event model.
//
// The dws payload field names below are written from the dingtalk-event skill
// references (message_id / conversation_id / sender / content / create_time /
// event_time …) with tolerant fallbacks; they are pinned against real samples
// once dws is installed and logged in (see docs/spec/events/events.md 调研与实测).

func lookupAny(raw map[string]any, keys ...string) (any, bool) {
	for _, k := range keys {
		if v, ok := raw[k]; ok && v != nil {
			return v, true
		}
	}
	for _, nk := range []string{"data", "result", "payload"} {
		if sub, ok := raw[nk].(map[string]any); ok {
			if v, ok := lookupAny(sub, keys...); ok {
				return v, true
			}
		}
	}
	return nil, false
}

func lookupStr(raw map[string]any, keys ...string) string {
	v, ok := lookupAny(raw, keys...)
	if !ok {
		return ""
	}
	return strings.TrimSpace(anyToString(v))
}

func anyToString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case bool:
		return strconv.FormatBool(t)
	case map[string]any:
		for _, k := range []string{"name", "displayName", "nick", "email", "address", "title", "id"} {
			if s := strings.TrimSpace(anyToString(t[k])); s != "" {
				return s
			}
		}
		if b, err := json.Marshal(t); err == nil {
			return string(b)
		}
	case []any:
		if b, err := json.Marshal(t); err == nil {
			return string(b)
		}
	}
	return ""
}

func epochTime(f float64) (time.Time, bool) {
	if f <= 0 {
		return time.Time{}, false
	}
	if f > 1e11 {
		return time.UnixMilli(int64(f)).UTC(), true
	}
	return time.Unix(int64(f), 0).UTC(), true
}

func parseTimeValue(v any) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t.UTC(), true
	case float64:
		return epochTime(t)
	case int:
		return epochTime(float64(t))
	case int64:
		return epochTime(float64(t))
	case json.Number:
		if f, err := t.Float64(); err == nil {
			return epochTime(f)
		}
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return time.Time{}, false
		}
		for _, layout := range []string{
			time.RFC3339Nano, time.RFC3339,
			"2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02 15:04:05.000",
		} {
			if ts, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
				return ts.UTC(), true
			}
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return epochTime(f)
		}
	}
	return time.Time{}, false
}

func eventTime(raw map[string]any, now time.Time) time.Time {
	if v, ok := lookupAny(raw, "event_time", "eventTime", "create_time", "createTime",
		"occurred_at", "occurredAt", "timestamp", "time"); ok {
		if t, ok := parseTimeValue(v); ok {
			return t
		}
	}
	return now.UTC()
}

func truncateBody(s string) (string, bool) {
	if len(s) <= MaxBodyBytes {
		return s, false
	}
	cut := MaxBodyBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimRight(s[:cut], " \t\r\n"), true
}

func titleFromBody(body string) string {
	line := strings.TrimSpace(body)
	if i := strings.IndexAny(line, "\r\n"); i >= 0 {
		line = line[:i]
	}
	line = strings.Join(strings.Fields(line), " ")
	if line == "" {
		return ""
	}
	if r := []rune(line); len(r) > MaxTitleRunes {
		return string(r[:MaxTitleRunes]) + "…"
	}
	return line
}

// normalizeIM maps one flattened IM message payload to an Event. hint is the
// listener kind: all-direct → im_private, all-group → im_group, at-me →
// im_group_at. ok=false when the payload carries no message_id.
func normalizeIM(raw map[string]any, hint string, now time.Time) (Event, bool) {
	kind := KindIMGroup
	switch hint {
	case "all-direct":
		kind = KindIMPrivate
	case "at-me":
		kind = KindIMGroupAt
	}
	msgID := lookupStr(raw, "message_id", "messageId", "msg_id", "msgId")
	if msgID == "" {
		return Event{}, false
	}
	body := lookupStr(raw, "content", "text", "body")
	sender := lookupStr(raw, "sender", "sender_name", "senderName", "sender_nick")
	senderID := lookupStr(raw, "sender_open_dingtalk_id", "senderOpenDingtalkId", "sender_id", "senderId")
	convID := lookupStr(raw, "conversation_id", "conversationId", "open_conversation_id", "cid")
	convName := lookupStr(raw, "conversation_title", "conversationTitle", "conversation_name",
		"conversationName", "group_name", "groupName", "chat_title", "title")
	if kind == KindIMPrivate {
		// 私聊的会话就是对方：优先用发送人姓名。
		if sender != "" {
			convName = sender
		}
	}
	if convName == "" {
		convName = convID
	}
	title := titleFromBody(body)
	if title == "" {
		title = "[" + KindLabels[kind] + "]"
	}
	truncatedBody, truncated := truncateBody(body)
	return Event{
		Source: SourceIM, Kind: kind, ExternalID: msgID, Title: title,
		Body: truncatedBody, BodyTruncated: truncated,
		SenderName: sender, SenderID: senderID,
		ConversationName: convName, ConversationID: convID,
		OccurredAt: eventTime(raw, now), ReceivedAt: now.UTC(),
	}, true
}

type oaAction int

const (
	oaActionIgnore oaAction = iota
	oaActionNewApproval
	oaActionTaskFinished
	oaActionInstanceClosed
)

// normalizeOA classifies one OA approval payload. New approvals produce an
// event; task-finished / instance-closed only carry the ids used to mark the
// matching pending event done.
func normalizeOA(raw map[string]any, now time.Time) (oaAction, Event) {
	typ := strings.ToLower(lookupStr(raw, "type", "event_type", "eventType", "event_key", "eventKey"))
	taskID := lookupStr(raw, "taskId", "task_id", "taskID")
	instanceID := lookupStr(raw, "processInstanceId", "process_instance_id", "instanceId", "instance_id", "instanceID")
	switch {
	case strings.Contains(typ, "task_created"), strings.Contains(typ, "task_redirected"):
		ext := taskID
		if ext == "" {
			ext = instanceID
		}
		if ext == "" {
			return oaActionIgnore, Event{}
		}
		title := lookupStr(raw, "title", "processTitle", "process_title", "businessTitle", "business_title")
		if title == "" {
			title = "待我审批"
		}
		body := lookupStr(raw, "content", "remark", "summary")
		if body == "" {
			body = title
		}
		body, truncated := truncateBody(body)
		if r := []rune(title); len(r) > MaxTitleRunes {
			title = string(r[:MaxTitleRunes]) + "…"
		}
		return oaActionNewApproval, Event{
			Source: SourceOA, Kind: KindOAApproval, ExternalID: ext, OAInstanceID: instanceID,
			Title: title, Body: body, BodyTruncated: truncated,
			SenderName: lookupStr(raw, "originatorName", "originator_name", "originatorUserName",
				"originatorUserId", "originator_user_id", "originator", "sender"),
			SenderID:         lookupStr(raw, "originatorUserId", "originator_user_id", "originator"),
			ConversationName: lookupStr(raw, "processCode", "process_code"),
			OccurredAt:       eventTime(raw, now), ReceivedAt: now.UTC(), OAState: OAStatePending,
		}
	case strings.Contains(typ, "task_finished"):
		return oaActionTaskFinished, Event{ExternalID: taskID, OAInstanceID: instanceID}
	case strings.Contains(typ, "instance_terminated"), strings.Contains(typ, "instance_finished"):
		return oaActionInstanceClosed, Event{ExternalID: taskID, OAInstanceID: instanceID}
	}
	return oaActionIgnore, Event{}
}

// normalizeMail maps one new-mail payload to an Event. ok=false without a
// stable message_id.
func normalizeMail(raw map[string]any, now time.Time) (Event, bool) {
	msgID := lookupStr(raw, "message_id", "messageId", "stableMimeId", "stable_mime_id")
	if msgID == "" {
		return Event{}, false
	}
	subject := lookupStr(raw, "subject", "mail_subject", "mailSubject", "title")
	body := lookupStr(raw, "summary", "text", "content", "body", "preview", "snippet")
	sender := lookupStr(raw, "from", "sender", "sender_name", "senderName", "from_name", "fromAddress", "from_address")
	email := lookupStr(raw, "email", "to", "mailbox", "account")
	title := strings.TrimSpace(subject)
	if title == "" {
		title = titleFromBody(body)
	}
	if title == "" {
		title = mailFallbackTitle
	}
	if r := []rune(title); len(r) > MaxTitleRunes {
		title = string(r[:MaxTitleRunes]) + "…"
	}
	truncatedBody, truncated := truncateBody(body)
	return Event{
		Source: SourceMail, Kind: KindMail, ExternalID: msgID, Title: title,
		Body: truncatedBody, BodyTruncated: truncated,
		SenderName: sender, ConversationName: email,
		ConversationID: lookupStr(raw, "email_uid", "emailUid"),
		OccurredAt:     eventTime(raw, now), ReceivedAt: now.UTC(),
	}, true
}
