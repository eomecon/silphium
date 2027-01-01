package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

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
// openDingTalkId. The ID marks the user's own messages in the IM listeners so
// they stay out of the ledger; any failure returns "".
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
