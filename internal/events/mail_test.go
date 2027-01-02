package events

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// realMailDetailSample is the shape kube's dws v1.0.73 prints for
// `dws mail message get --email … --id … --format json` (trimmed body).
const realMailDetailSample = `{"message":{"bodyHasMore":false,"bodyTotalLength":1610,` +
	`"from":{"email":"monitor@monitor.aliyun.com","name":"阿里云计算"},"id":"DzzzzzzMtF7",` +
	`"markdownBody":"阿里云监控通知\n\n第一行正文","receivedDateTime":"2027-01-01T23:41:00Z",` +
	`"subject":"[报警恢复] 应用分组<all-monitor><DiskUsage> 报警恢复","toRecipients":[{"email":"huyi@enjoypartytime.com","name":""}]},` +
	`"success":"true"}`

func TestParseMailDetailRealShape(t *testing.T) {
	d, err := parseMailDetail(realMailDetailSample)
	if err != nil {
		t.Fatalf("parseMailDetail: %v", err)
	}
	if d.Subject != "[报警恢复] 应用分组<all-monitor><DiskUsage> 报警恢复" {
		t.Fatalf("subject = %q", d.Subject)
	}
	if d.From != "阿里云计算" {
		t.Fatalf("from = %q, want the display name", d.From)
	}
	if d.Body != "阿里云监控通知\n\n第一行正文" {
		t.Fatalf("body = %q, want markdownBody fallback", d.Body)
	}
}

func TestParseMailDetailVariants(t *testing.T) {
	// Plain body wins over markdownBody; empty name falls back to the address.
	d, err := parseMailDetail(`{"success":true,"message":{"subject":"周报","from":{"email":"ci@example.com","name":""},"body":"纯文本正文","markdownBody":"**md**"}}`)
	if err != nil {
		t.Fatalf("parseMailDetail: %v", err)
	}
	if d.Subject != "周报" || d.From != "ci@example.com" || d.Body != "纯文本正文" {
		t.Fatalf("unexpected detail: %+v", d)
	}
	// A bare message object is tolerated too.
	if d, err := parseMailDetail(`{"subject":"直接","from":"x@y.z","markdownBody":"md"}`); err != nil || d.Subject != "直接" || d.From != "x@y.z" {
		t.Fatalf("bare object: %+v, %v", d, err)
	}
	if _, err := parseMailDetail(`{"success":"false","message":{"subject":"x"}}`); err == nil {
		t.Fatal("success=false should error")
	}
	if _, err := parseMailDetail(`{"success":"true"}`); err == nil {
		t.Fatal("missing message should error")
	}
	if _, err := parseMailDetail(`not json`); err == nil {
		t.Fatal("garbage should error")
	}
}

func TestFetchMailDetailArgs(t *testing.T) {
	var gotArgs []string
	run := func(_ context.Context, _ string, args ...string) (string, error) {
		gotArgs = append([]string(nil), args...)
		return realMailDetailSample, nil
	}
	d, err := fetchMailDetail(context.Background(), "dws", run, "huyi@enjoypartytime.com", "DzzzzzzMtF7")
	if err != nil {
		t.Fatalf("fetchMailDetail: %v", err)
	}
	want := "mail message get --email huyi@enjoypartytime.com --id DzzzzzzMtF7 --format json"
	if got := strings.Join(gotArgs, " "); got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
	if d.From != "阿里云计算" {
		t.Fatalf("detail = %+v", d)
	}
}

func TestDecorateMailEnrichesNewMailEvent(t *testing.T) {
	now := time.Date(2027, 1, 1, 23, 41, 2, 0, time.UTC)
	// The real new-mail payload only carries ids, email and email_uid.
	raw := decodeLine(t, `{"message_id":"DzzzzzzMtF7","email":"huyi@enjoypartytime.com","email_uid":"-----l----.Lg8ujT:0:----94-----GNIHf4"}`)
	ev, ok := normalizeMail(raw, now)
	if !ok {
		t.Fatal("mail should normalize")
	}
	if ev.Title != mailFallbackTitle || ev.SenderName != "" || ev.Body != "" {
		t.Fatalf("precondition: raw payload alone should lack content, got %+v", ev)
	}
	svc := NewService(Options{Bin: "/fake/dws", Run: func(_ context.Context, _ string, args ...string) (string, error) {
		return realMailDetailSample, nil
	}})
	svc.started.Store(true)
	got := svc.decorateMail(context.Background(), raw, ev)
	if got.Title != "[报警恢复] 应用分组<all-monitor><DiskUsage> 报警恢复" {
		t.Fatalf("title = %q", got.Title)
	}
	if got.SenderName != "阿里云计算" {
		t.Fatalf("sender = %q", got.SenderName)
	}
	if !strings.HasPrefix(got.Body, "阿里云监控通知") {
		t.Fatalf("body = %q", got.Body)
	}
	if got.ConversationName != "huyi@enjoypartytime.com" || got.ConversationID != "-----l----.Lg8ujT:0:----94-----GNIHf4" {
		t.Fatalf("mailbox fields changed: %+v", got)
	}
	if !got.OccurredAt.Equal(ev.OccurredAt) || !got.ReceivedAt.Equal(ev.ReceivedAt) {
		t.Fatalf("times changed: %+v", got)
	}
}

func TestDecorateMailFallsBackOnFailure(t *testing.T) {
	now := time.Date(2027, 1, 1, 23, 41, 2, 0, time.UTC)
	raw := decodeLine(t, `{"message_id":"mail-1","email":"me@example.com","email_uid":"box-1"}`)
	ev, _ := normalizeMail(raw, now)
	svc := NewService(Options{Bin: "/fake/dws", Run: func(_ context.Context, _ string, _ ...string) (string, error) {
		return "", errors.New("not logged in")
	}})
	svc.started.Store(true)
	if got := svc.decorateMail(context.Background(), raw, ev); got.Title != mailFallbackTitle || got.Body != "" || got.SenderName != "" {
		t.Fatalf("failure should keep the event unchanged, got %+v", got)
	}
	// Not started (unit tests calling handleLine directly) never shells out.
	svc2 := NewService(Options{Bin: "/fake/dws", Run: func(_ context.Context, _ string, _ ...string) (string, error) {
		t.Fatal("dws must not be called before Run")
		return "", nil
	}})
	if got := svc2.decorateMail(context.Background(), raw, ev); got.Title != mailFallbackTitle {
		t.Fatalf("unstarted service should keep the event unchanged, got %+v", got)
	}
	// A payload that already carries content skips the lookup.
	svc3 := NewService(Options{Bin: "/fake/dws", Run: func(_ context.Context, _ string, _ ...string) (string, error) {
		t.Fatal("dws must not be called when payload already has content")
		return "", nil
	}})
	svc3.started.Store(true)
	full := decodeLine(t, `{"message_id":"mail-2","subject":"发布通知","from":"ci@example.com","summary":"今晚八点发布","email":"me@example.com"}`)
	fev, _ := normalizeMail(full, now)
	if got := svc3.decorateMail(context.Background(), full, fev); got.Title != "发布通知" {
		t.Fatalf("full payload changed: %+v", got)
	}
}

func TestApplyMailDetailTitleFallbackAndTruncation(t *testing.T) {
	ev := Event{Title: mailFallbackTitle}
	got := applyMailDetail(ev, mailDetail{Body: "邮件正文第一行\n第二行"})
	if got.Title != "邮件正文第一行" {
		t.Fatalf("title without subject = %q, want first body line", got.Title)
	}
	long := strings.Repeat("主", 300)
	got = applyMailDetail(ev, mailDetail{Subject: long})
	if r := []rune(got.Title); len(r) != MaxTitleRunes+1 || !strings.HasSuffix(got.Title, "…") {
		t.Fatalf("long subject should clip to %d runes + ellipsis, got %d", MaxTitleRunes, len(r))
	}
}
