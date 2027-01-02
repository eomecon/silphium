package events

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

// conversation.go gives IM events the 「谁发来的 / 说了什么」 display the
// DingTalk chat list uses:
//
//   - the raw dws IM payload carries only an opaque conversation_id (groups:
//     cid…==) and the sender's display name. Group names come from dws
//     itself: `chat +conversation-list --page-all --format json` once per
//     startup / reconnect (cid → conversationName), with
//     `chat +conversation-info --group <cid>` as a per-cid fallback;
//   - the inbox title is composed as 「群名 · 发送人：摘要」 for group chats and
//     「对方：摘要」 for private chats, with the summary cleaned to one plain
//     line (no markdown / HTML, media links become [图片] / [文件] …).

type conversationCache struct {
	mu     sync.RWMutex
	names  map[string]string
	miss   map[string]struct{}
	loaded bool
}

func newConversationCache() *conversationCache {
	return &conversationCache{names: map[string]string{}, miss: map[string]struct{}{}}
}

func (c *conversationCache) lookup(id string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.names[id]
}

func (c *conversationCache) missed(id string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	_, ok := c.miss[id]
	return ok
}

// store records a lookup result; an empty name marks the cid as a miss so a
// chatty group does not trigger one dws call per message.
func (c *conversationCache) store(id, name string) {
	if id == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if name == "" {
		c.miss[id] = struct{}{}
		return
	}
	delete(c.miss, id)
	c.names[id] = name
}

func (c *conversationCache) merge(names map[string]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, name := range names {
		if id != "" && name != "" {
			c.names[id] = name
			delete(c.miss, id)
		}
	}
	c.loaded = true
}

func (c *conversationCache) isLoaded() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.loaded
}

// fetchConversationList runs `dws chat +conversation-list --page-all` and maps
// openConversationId → conversationName.
func fetchConversationList(ctx context.Context, bin string, run runFn) (map[string]string, error) {
	out, err := run(ctx, bin, "chat", "+conversation-list", "--page-all", "--format", "json")
	if err != nil {
		return nil, err
	}
	var doc struct {
		Conversations []struct {
			Name string `json:"conversationName"`
			ID   string `json:"openConversationId"`
		} `json:"conversations"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		return nil, fmt.Errorf("解析 dws chat +conversation-list 输出失败: %w", err)
	}
	names := make(map[string]string, len(doc.Conversations))
	for _, c := range doc.Conversations {
		id, name := strings.TrimSpace(c.ID), strings.TrimSpace(c.Name)
		if id != "" && name != "" {
			names[id] = name
		}
	}
	return names, nil
}

// fetchGroupTitle runs `dws chat +conversation-info --group <cid>` for one
// group the conversation list did not cover.
func fetchGroupTitle(ctx context.Context, bin string, run runFn, convID string) (string, error) {
	out, err := run(ctx, bin, "chat", "+conversation-info", "--group", convID, "--format", "json")
	if err != nil {
		return "", err
	}
	var doc any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		return "", fmt.Errorf("解析 dws chat +conversation-info 输出失败: %w", err)
	}
	return findJSONString(doc, "title"), nil
}

// loadConversationNames pulls the whole conversation list once. Best effort:
// returns false when dws cannot answer (missing / waiting login), and the next
// reconnect tries again.
func (s *Service) loadConversationNames(ctx context.Context) bool {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	names, err := fetchConversationList(cctx, s.binPath(), s.run)
	if err != nil || len(names) == 0 {
		return false
	}
	s.convs.merge(names)
	return true
}

// groupFallbackName is shown when dws cannot tell us the group's name (not
// logged in yet, or an unknown cid).
const groupFallbackName = "群聊"

// lookupConversationName resolves one group cid: cache → startup list → a
// single +conversation-info --group call. The single lookup only runs on a
// live service whose conversation list loaded (dws answered), so tests that
// drive handleLine directly and an offline machine never shell out to dws.
func (s *Service) lookupConversationName(ctx context.Context, convID string) string {
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return ""
	}
	if name := s.convs.lookup(convID); name != "" {
		return name
	}
	if !s.started.Load() || !s.convs.isLoaded() || s.convs.missed(convID) {
		return ""
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	name, err := fetchGroupTitle(cctx, s.binPath(), s.run, convID)
	if err != nil {
		name = ""
	}
	name = strings.TrimSpace(name)
	s.convs.store(convID, name)
	return name
}

func looksLikeConversationID(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "cid") || strings.Contains(s, "==")
}

// conversationDisplayName returns the human name of an IM conversation:
//   - private chat: the other person (payload sender name);
//   - group chat: the resolved group name, or 「群聊」 when dws cannot tell us.
func (s *Service) conversationDisplayName(ctx context.Context, kind, convID, current, sender string) string {
	current = strings.TrimSpace(current)
	sender = strings.TrimSpace(sender)
	if kind == KindIMPrivate {
		if current != "" && !looksLikeConversationID(current) {
			return current
		}
		if sender != "" {
			return sender
		}
		return "私聊"
	}
	if current != "" && !looksLikeConversationID(current) && current != groupFallbackName {
		return current
	}
	if name := s.lookupConversationName(ctx, convID); name != "" {
		return name
	}
	return groupFallbackName
}

// decorateIM fills the display fields (conversation name + 钉钉式标题) before
// the message is folded into the ledger.
func (s *Service) decorateIM(ctx context.Context, ev Event) Event {
	ev.ConversationName = s.conversationDisplayName(ctx, ev.Kind, ev.ConversationID, ev.ConversationName, ev.SenderName)
	ev.Title = composeIMTitle(ev.Kind, ev.ConversationName, ev.SenderName, ev.Body)
	return ev
}

// backfillIMDisplay recomputes conversation_name and title for every IM event
// from its latest message, so events recorded before group-name resolution and
// the 钉钉式标题 landed read the same as new ones. Idempotent: rows that are
// already up to date are left untouched.
func (s *Service) backfillIMDisplay(ctx context.Context) {
	events, err := s.st.IMEventsForBackfill(ctx)
	if err != nil {
		fmt.Printf("events: 读取 IM 事件（标题回填）失败: %v\n", err)
		return
	}
	for _, ev := range events {
		sender, body := ev.SenderName, ev.Body
		if msg, ok, err := s.st.LatestIMMessage(ctx, ev.ID); err == nil && ok {
			sender, body = msg.SenderName, msg.Body
		}
		convName := s.conversationDisplayName(ctx, ev.Kind, ev.ConversationID, ev.ConversationName, sender)
		title := composeIMTitle(ev.Kind, convName, sender, body)
		if convName == ev.ConversationName && title == ev.Title {
			continue
		}
		if err := s.st.UpdateEventDisplay(ctx, ev.ID, convName, title); err != nil {
			fmt.Printf("events: 回填事件 %s 标题失败: %v\n", ev.ID, err)
		}
	}
}

// composeIMTitle builds the inbox title the way DingTalk names a chat:
// group → 「群名 · 发送人：摘要」, private → 「对方：摘要」.
func composeIMTitle(kind, convName, sender, body string) string {
	summary := summaryFromBody(body)
	if summary == "" {
		label := KindLabels[kind]
		if label == "" {
			label = "消息"
		}
		summary = "[" + label + "]"
	}
	convName = strings.TrimSpace(convName)
	sender = strings.TrimSpace(sender)
	head := convName
	if kind != KindIMPrivate && sender != "" && sender != convName {
		if head == "" {
			head = sender
		} else {
			head += " · " + sender
		}
	}
	title := summary
	if head != "" {
		title = head + "：" + summary
	}
	return clipRunes(title, MaxTitleRunes)
}

func clipRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

var (
	mdImageRE = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	mdLinkRE  = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	htmlTagRE = regexp.MustCompile(`<[^>]+>`)
	mdHeadRE  = regexp.MustCompile(`^#{1,6}\s*`)
	mdQuoteRE = regexp.MustCompile(`^>\s*`)
	mdListRE  = regexp.MustCompile(`^[-*+]\s+`)
)

// summaryFromBody turns a message body into a one-line inbox snippet the way
// DingTalk shows a chat preview: skip blank / horizontal-rule lines, strip
// markdown & HTML decoration, turn media links into [图片] / [文件] / … and
// take the first meaningful line.
func summaryFromBody(body string) string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	for _, raw := range strings.Split(body, "\n") {
		line := summarizeLine(raw)
		if line == "" || isRuleLine(line) {
			continue
		}
		return clipRunes(line, MaxTitleRunes)
	}
	return ""
}

func summarizeLine(raw string) string {
	line := strings.TrimSpace(raw)
	line = mdImageRE.ReplaceAllString(line, "[图片]")
	line = mdLinkRE.ReplaceAllStringFunc(line, func(m string) string {
		label := strings.TrimSpace(mdLinkRE.FindStringSubmatch(m)[1])
		return mediaLabel(label)
	})
	line = htmlTagRE.ReplaceAllString(line, "")
	for {
		next := strings.TrimSpace(mdHeadRE.ReplaceAllString(line, ""))
		next = strings.TrimSpace(mdQuoteRE.ReplaceAllString(next, ""))
		next = strings.TrimSpace(mdListRE.ReplaceAllString(next, ""))
		if next == line {
			break
		}
		line = next
	}
	for _, token := range []string{"**", "__", "~~", "`"} {
		line = strings.ReplaceAll(line, token, "")
	}
	return strings.Join(strings.Fields(line), " ")
}

func mediaLabel(label string) string {
	switch {
	case label == "" || strings.EqualFold(label, "image") || strings.EqualFold(label, "img"):
		return "[图片]"
	case strings.Contains(label, "图片"):
		return "[图片]"
	case strings.Contains(label, "文件"):
		return "[文件]"
	case strings.Contains(label, "语音"):
		return "[语音]"
	case strings.Contains(label, "视频"):
		return "[视频]"
	case strings.Contains(label, "表情"):
		return "[表情]"
	}
	return label
}

func isRuleLine(line string) bool {
	if len(line) < 3 {
		return false
	}
	for _, r := range line {
		if r != '-' && r != '*' && r != '_' && r != ' ' {
			return false
		}
	}
	return true
}
