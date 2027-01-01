package events

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

func decodeLine(t *testing.T, line string) map[string]any {
	t.Helper()
	var raw map[string]any
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		t.Fatalf("bad test line: %v", err)
	}
	return raw
}

func TestNormalizeIMKinds(t *testing.T) {
	now := time.Date(2027, 1, 1, 4, 0, 0, 0, time.UTC)
	line := `{"message_id":"msg-1","conversation_id":"cid-1","sender":"张三","sender_open_dingtalk_id":"open-1","content":"数据库连接地址是多少？","create_time":1798776000000,"conversation_title":"运维群"}`

	ev, ok := normalizeIM(decodeLine(t, line), "all-direct", now)
	if !ok {
		t.Fatal("all-direct should normalize")
	}
	if ev.Kind != KindIMPrivate || ev.Source != SourceIM || ev.ExternalID != "msg-1" {
		t.Fatalf("unexpected direct event: %+v", ev)
	}
	if ev.ConversationName != "张三" {
		t.Fatalf("direct conversation name should fall back to the sender, got %q", ev.ConversationName)
	}
	if ev.SenderName != "张三" || ev.SenderID != "open-1" || ev.ConversationID != "cid-1" {
		t.Fatalf("unexpected fields: %+v", ev)
	}
	if ev.Title != "数据库连接地址是多少？" || ev.Body != "数据库连接地址是多少？" {
		t.Fatalf("unexpected title/body: %q / %q", ev.Title, ev.Body)
	}
	want := time.UnixMilli(1798776000000).UTC()
	if !ev.OccurredAt.Equal(want) {
		t.Fatalf("occurred_at = %v, want %v", ev.OccurredAt, want)
	}
	if !ev.ReceivedAt.Equal(now) {
		t.Fatalf("received_at = %v, want %v", ev.ReceivedAt, now)
	}

	group, ok := normalizeIM(decodeLine(t, line), "all-group", now)
	if !ok || group.Kind != KindIMGroup {
		t.Fatalf("all-group kind = %q ok=%v", group.Kind, ok)
	}
	if group.ConversationName != "运维群" {
		t.Fatalf("group conversation name = %q", group.ConversationName)
	}

	at, ok := normalizeIM(decodeLine(t, line), "at-me", now)
	if !ok || at.Kind != KindIMGroupAt {
		t.Fatalf("at-me kind = %q ok=%v", at.Kind, ok)
	}
}

func TestNormalizeIMMissingMessageID(t *testing.T) {
	if _, ok := normalizeIM(map[string]any{"content": "hi"}, "all-direct", time.Now()); ok {
		t.Fatal("payload without message_id must not normalize")
	}
}

func TestNormalizeIMNestedDataAndStringTime(t *testing.T) {
	raw := map[string]any{
		"type": "user_im_message_receive_o2o",
		"data": map[string]any{
			"message_id": "msg-2",
			"sender":     "李四",
			"content":    "第一条\n第二条",
			"event_time": "2027-01-01T04:05:06Z",
			"title":      "ignored when direct sender exists",
			"chat_title": "单聊标题",
		},
	}
	ev, ok := normalizeIM(raw, "all-direct", time.Now())
	if !ok {
		t.Fatal("nested payload should normalize")
	}
	if ev.ExternalID != "msg-2" || ev.SenderName != "李四" {
		t.Fatalf("unexpected nested fields: %+v", ev)
	}
	if ev.Title != "第一条" || ev.Body != "第一条\n第二条" {
		t.Fatalf("title should be the first line, got %q", ev.Title)
	}
	want := time.Date(2027, 1, 1, 4, 5, 6, 0, time.UTC)
	if !ev.OccurredAt.Equal(want) {
		t.Fatalf("occurred_at = %v, want %v", ev.OccurredAt, want)
	}
}

func TestNormalizeIMTruncatesLongBody(t *testing.T) {
	body := strings.Repeat("库", MaxBodyBytes) // 3 bytes each, far over the cap
	ev, ok := normalizeIM(map[string]any{"message_id": "m-big", "content": body}, "all-group", time.Now())
	if !ok {
		t.Fatal("long body should still normalize")
	}
	if !ev.BodyTruncated {
		t.Fatal("body_truncated should be true")
	}
	if len(ev.Body) > MaxBodyBytes {
		t.Fatalf("body length %d exceeds %d", len(ev.Body), MaxBodyBytes)
	}
	if !strings.HasPrefix(ev.Body, "库") || strings.ContainsRune(ev.Body, '�') {
		t.Fatalf("body should be cut on a rune boundary")
	}
}

func TestNormalizeOA(t *testing.T) {
	now := time.Date(2027, 1, 1, 4, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		line   string
		action oaAction
	}{
		{"task created", `{"type":"user_oa_approval_task_created","taskId":"t-1","processInstanceId":"p-1","title":"请假审批","originatorUserId":"u-1","originatorName":"王五"}`, oaActionNewApproval},
		{"task redirected", `{"event_type":"user_oa_approval_task_redirected","taskId":"t-2","processInstanceId":"p-2","title":"转交给我"}`, oaActionNewApproval},
		{"task finished", `{"type":"user_oa_approval_task_finished","taskId":"t-1","processInstanceId":"p-1"}`, oaActionTaskFinished},
		{"instance closed", `{"type":"user_oa_approval_instance_terminated","processInstanceId":"p-1"}`, oaActionInstanceClosed},
		{"instance finished", `{"type":"user_oa_approval_instance_finished","processInstanceId":"p-2"}`, oaActionInstanceClosed},
		{"unknown", `{"type":"user_oa_approval_instance_cc","processInstanceId":"p-3"}`, oaActionIgnore},
		{"created without ids", `{"type":"user_oa_approval_task_created","title":"无 id"}`, oaActionIgnore},
	}
	for _, tc := range cases {
		action, ev := normalizeOA(decodeLine(t, tc.line), now)
		if action != tc.action {
			t.Fatalf("%s: action = %v, want %v", tc.name, action, tc.action)
		}
		if action == oaActionNewApproval {
			if ev.Kind != KindOAApproval || ev.Source != SourceOA || ev.OAState != OAStatePending {
				t.Fatalf("%s: unexpected event %+v", tc.name, ev)
			}
			if ev.ExternalID == "" || ev.OAInstanceID == "" {
				t.Fatalf("%s: ids missing: %+v", tc.name, ev)
			}
			if ev.Title == "" || ev.Body == "" {
				t.Fatalf("%s: title/body missing: %+v", tc.name, ev)
			}
		}
	}
	_, ev := normalizeOA(decodeLine(t, `{"type":"user_oa_approval_task_created","taskId":"t-1","processInstanceId":"p-1","title":"请假审批","originatorUserId":"u-1","originatorName":"王五"}`), now)
	if ev.ExternalID != "t-1" || ev.OAInstanceID != "p-1" || ev.SenderName != "王五" || ev.Title != "请假审批" {
		t.Fatalf("unexpected approval event: %+v", ev)
	}
}

func TestNormalizeMail(t *testing.T) {
	now := time.Date(2027, 1, 1, 4, 0, 0, 0, time.UTC)
	ev, ok := normalizeMail(decodeLine(t, `{"message_id":"mail-1","subject":"发布通知","from":"ci@example.com","email":"me@example.com","email_uid":"box-1","summary":"今晚八点发布","create_time":"2027-01-01 03:59:00"}`), now)
	if !ok {
		t.Fatal("mail should normalize")
	}
	if ev.Kind != KindMail || ev.Source != SourceMail || ev.ExternalID != "mail-1" {
		t.Fatalf("unexpected mail event: %+v", ev)
	}
	if ev.Title != "发布通知" || ev.SenderName != "ci@example.com" || ev.ConversationName != "me@example.com" || ev.ConversationID != "box-1" {
		t.Fatalf("unexpected mail fields: %+v", ev)
	}
	if ev.Body != "今晚八点发布" {
		t.Fatalf("mail body = %q", ev.Body)
	}
	if want := time.Date(2027, 1, 1, 3, 59, 0, 0, time.UTC); !ev.OccurredAt.Equal(want) {
		t.Fatalf("occurred_at = %v, want %v", ev.OccurredAt, want)
	}
	if _, ok := normalizeMail(map[string]any{"subject": "no id"}, now); ok {
		t.Fatal("mail without message_id must not normalize")
	}
}

func TestNotifyText(t *testing.T) {
	ev := Event{
		Kind: KindIMGroupAt, SenderName: "张三", ConversationName: "运维群",
		Body: "数据库连接地址是多少？",
	}
	text := notifyText(ev, "http://127.0.0.1:20188/ui/events")
	if !strings.HasPrefix(text, "【群聊 @我】运维群 · 张三") {
		t.Fatalf("unexpected head: %q", text)
	}
	if !strings.Contains(text, "数据库连接地址是多少？") || !strings.Contains(text, "查看：http://127.0.0.1:20188/ui/events") {
		t.Fatalf("unexpected notify text: %q", text)
	}
	long := Event{Kind: KindMail, SenderName: "ci", Body: strings.Repeat("长", 300)}
	got := notifyText(long, "")
	if !strings.Contains(got, "…") {
		t.Fatalf("long body should be shortened: %q", got)
	}
	if strings.Contains(got, "查看：") {
		t.Fatalf("empty url must not add 查看 line: %q", got)
	}
}

func TestNotifyRequiresSelfID(t *testing.T) {
	n := &dwsNotifier{bin: "dws", getSelfID: func() string { return "" }, run: func(context.Context, string, ...string) (string, error) {
		t.Fatal("run must not be called without a target")
		return "", nil
	}}
	err := n.Notify(context.Background(), Event{Kind: KindMail})
	if err == nil || !strings.Contains(err.Error(), "self_open_dingtalk_id") {
		t.Fatalf("expected missing target error, got %v", err)
	}
}

func TestDwsNotifierSendsToSelf(t *testing.T) {
	var got []string
	n := &dwsNotifier{
		bin: "dws", getSelfID: func() string { return "open-self" }, baseURL: "http://127.0.0.1:20188/ui/events",
		run: func(_ context.Context, name string, args ...string) (string, error) {
			got = append([]string{name}, args...)
			return "{}", nil
		},
	}
	err := n.Notify(context.Background(), Event{Kind: KindOAApproval, Title: "请假审批", Body: "张三提交了请假审批"})
	if err != nil {
		t.Fatalf("Notify: %v", err)
	}
	joined := strings.Join(got, " ")
	for _, want := range []string{"dws chat +messages-send --as user --open-dingtalk-id open-self --text", "--yes", "【待我审批】"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("command %q missing %q", joined, want)
		}
	}
}

func TestFindJSONString(t *testing.T) {
	var doc any
	if err := json.Unmarshal([]byte(`{"result":{"orgEmployeeModel":{"orgUserName":"张三","openDingTalkId":"open-9"}}}`), &doc); err != nil {
		t.Fatal(err)
	}
	if got := findJSONString(doc, "openDingTalkId"); got != "open-9" {
		t.Fatalf("findJSONString = %q", got)
	}
	if got := findJSONString(doc, "missing"); got != "" {
		t.Fatalf("missing key should be empty, got %q", got)
	}
}

func TestResolveSelfIDAndMailUID(t *testing.T) {
	run := func(_ context.Context, _ string, args ...string) (string, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "get-self"):
			return `{"orgEmployeeModel":{"userId":"u-1","openDingTalkId":"open-self"}}`, nil
		case strings.Contains(joined, "mailbox list"):
			return `{"mailboxes":[{"emailUid":"box-9","email":"me@example.com"}]}`, nil
		}
		return "", errors.New("unexpected command " + joined)
	}
	if got := resolveSelfID(context.Background(), "dws", run); got != "open-self" {
		t.Fatalf("resolveSelfID = %q", got)
	}
	uid, err := resolveMailUID(context.Background(), "dws", run)
	if err != nil || uid != "box-9" {
		t.Fatalf("resolveMailUID = %q, %v", uid, err)
	}
	failing := func(context.Context, string, ...string) (string, error) { return "", errors.New("boom") }
	if got := resolveSelfID(context.Background(), "dws", failing); got != "" {
		t.Fatalf("failing resolveSelfID should be empty, got %q", got)
	}
	if _, err := resolveMailUID(context.Background(), "dws", failing); err == nil {
		t.Fatal("failing resolveMailUID should error")
	}
}

func TestCursorRoundTripAndValidation(t *testing.T) {
	row := eventRow{OccurredAt: time.Date(2027, 1, 1, 4, 0, 0, 123456789, time.UTC)}
	row.ID = &models.RecordID{Table: "event_item", ID: "evt_abc"}
	cursor := formatCursor(row)
	at, id, err := parseCursor(cursor)
	if err != nil {
		t.Fatalf("parseCursor: %v", err)
	}
	if !at.Equal(row.OccurredAt) || id != "event_item:evt_abc" {
		t.Fatalf("round trip mismatch: %v %q", at, id)
	}
	for _, bad := range []string{"", "nope", "2027-01-01T04:00:00Z|bad_table:x", "not-a-time|event_item:evt_x"} {
		if _, _, err := parseCursor(bad); !errors.Is(err, ErrBadCursor) {
			t.Fatalf("cursor %q: err = %v, want ErrBadCursor", bad, err)
		}
	}
}

func TestNormalizeLimit(t *testing.T) {
	if got := NormalizeLimit(0); got != DefaultListLimit {
		t.Fatalf("default limit = %d", got)
	}
	if got := NormalizeLimit(9999); got != MaxListLimit {
		t.Fatalf("max limit = %d", got)
	}
	if got := NormalizeLimit(10); got != 10 {
		t.Fatalf("limit = %d", got)
	}
}
