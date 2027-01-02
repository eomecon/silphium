package events

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestSummaryFromBody(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"html heading", `#### <font color="#FF0000">💔IDRAC 硬盘状态危急</font>`, "💔IDRAC 硬盘状态危急"},
		{"image media link", "[图片消息](mediaId=@lALPD04vVN2ZsilozQII)", "[图片]"},
		{"markdown image", "![image](https://gw.alicdn.com/x.jpg)", "[图片]"},
		{"file link", "[文件消息](mediaId=@abc)", "[文件]"},
		{"link keeps label", "[告警详情](https://example.com/a)", "告警详情"},
		{"skips blank and rule", "\n\n---\n\n第一行正文\n第二行", "第一行正文"},
		{"bold stripped", "**磁盘空间** 超过 80%", "磁盘空间 超过 80%"},
		{"empty is empty", "\n---\n", ""},
	}
	for _, tc := range cases {
		if got := summaryFromBody(tc.body); got != tc.want {
			t.Errorf("%s: summaryFromBody(%q) = %q, want %q", tc.name, tc.body, got, tc.want)
		}
	}
}

func TestComposeIMTitle(t *testing.T) {
	cases := []struct{ name, kind, conv, sender, body, want string }{
		{"group", KindIMGroup, "悦派对线下告警", "小普", `#### <font color="#FF0000">💔IDRAC 硬盘状态危急</font>`, "悦派对线下告警 · 小普：💔IDRAC 硬盘状态危急"},
		{"group at-me", KindIMGroupAt, "悦派对线下告警", "小普", "alive?", "悦派对线下告警 · 小普：alive?"},
		{"sender same as group", KindIMGroup, "告警", "告警", "[图片消息](mediaId=@x)", "告警：[图片]"},
		{"private", KindIMPrivate, "邮箱助手", "邮箱助手", "monitor", "邮箱助手：monitor"},
		{"blank body falls back to kind label", KindIMGroup, "运维群", "张三", " \n---\n", "运维群 · 张三：[群聊消息]"},
	}
	for _, tc := range cases {
		if got := composeIMTitle(tc.kind, tc.conv, tc.sender, tc.body); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	long := composeIMTitle(KindIMPrivate, "张三", "张三", strings.Repeat("长", 200))
	if r := []rune(long); len(r) != MaxTitleRunes+1 || !strings.HasSuffix(long, "…") {
		t.Errorf("long title should be clipped to %d runes + ellipsis, got %d runes", MaxTitleRunes, len(r))
	}
}

func TestFetchConversationListParsesNames(t *testing.T) {
	var gotArgs []string
	run := func(_ context.Context, _ string, args ...string) (string, error) {
		gotArgs = args
		return `{"complete":true,"conversations":[
			{"conversationName":"悦派对线下告警","openConversationId":"cid1=="},
			{"conversationName":"","openConversationId":"cid2=="},
			{"conversationName":"缺 id","openConversationId":""}]}`, nil
	}
	names, err := fetchConversationList(context.Background(), "dws", run)
	if err != nil {
		t.Fatalf("fetchConversationList: %v", err)
	}
	if len(names) != 1 || names["cid1=="] != "悦派对线下告警" {
		t.Fatalf("unexpected names: %#v", names)
	}
	if strings.Join(gotArgs, " ") != "chat +conversation-list --page-all --format json" {
		t.Fatalf("unexpected dws args: %v", gotArgs)
	}
}

func TestFetchGroupTitleParsesInfo(t *testing.T) {
	var gotArgs []string
	run := func(_ context.Context, _ string, args ...string) (string, error) {
		gotArgs = args
		return `{"success":true,"result":{"conversationInfo":{"openConversationId":"cid1==","memberCount":9,"title":"悦派对线下告警"}}}`, nil
	}
	title, err := fetchGroupTitle(context.Background(), "dws", run, "cid1==")
	if err != nil || title != "悦派对线下告警" {
		t.Fatalf("fetchGroupTitle = %q, %v", title, err)
	}
	if strings.Join(gotArgs, " ") != "chat +conversation-info --group cid1== --format json" {
		t.Fatalf("unexpected dws args: %v", gotArgs)
	}
}

// TestIngestIMDingTalkDisplayIntegration drives handleLine with a warmed
// conversation-name cache and checks the stored IM event carries the group
// name (not the raw cid) and the DingTalk-style composed title.
func TestIngestIMDingTalkDisplayIntegration(t *testing.T) {
	db, ctx := openEventsIntegration(t)
	st := NewStore(db)
	now := time.Date(2027, 1, 2, 1, 0, 0, 0, time.UTC)
	var got []Event
	svc := NewService(Options{
		Store:   st,
		Now:     func() time.Time { return now },
		OnEvent: func(ev Event) { got = append(got, ev) },
	})
	svc.started.Store(true)
	svc.convs.merge(map[string]string{"cid-group-display==": "悦派对线下告警"})
	im := svc.rt[SourceIM]
	allGroup := listenerSpec{source: SourceIM, kind: "all-group"}
	direct := listenerSpec{source: SourceIM, kind: "all-direct"}

	svc.handleLine(ctx, im, allGroup,
		`{"message_id":"msg-title-1","conversation_id":"cid-group-display==","sender":"小普","sender_open_dingtalk_id":"open-2","content":"#### <font color=\"#FF0000\">💔IDRAC 硬盘状态危急</font>","create_time":1798776001000}`)
	if len(got) != 1 {
		t.Fatalf("group message did not land: %+v", got)
	}
	stored, err := st.GetEvent(ctx, got[0].ID)
	if err != nil {
		t.Fatalf("GetEvent: %v", err)
	}
	if stored.ConversationName != "悦派对线下告警" {
		t.Errorf("group conversation_name = %q, want 群名", stored.ConversationName)
	}
	if stored.Title != "悦派对线下告警 · 小普：💔IDRAC 硬盘状态危急" {
		t.Errorf("group title = %q", stored.Title)
	}

	// Private chat: the peer name heads the title, no sender suffix twice.
	svc.handleLine(ctx, im, direct,
		`{"message_id":"msg-title-2","conversation_id":"cid-private-display==","sender":"邮箱助手","sender_open_dingtalk_id":"open-3","content":"[图片消息](mediaId=@x)","create_time":1798776002000}`)
	if len(got) != 2 {
		t.Fatalf("private message did not land: %+v", got)
	}
	stored, err = st.GetEvent(ctx, got[1].ID)
	if err != nil {
		t.Fatalf("GetEvent: %v", err)
	}
	if stored.ConversationName != "邮箱助手" {
		t.Errorf("private conversation_name = %q", stored.ConversationName)
	}
	if stored.Title != "邮箱助手：[图片]" {
		t.Errorf("private title = %q", stored.Title)
	}
}
