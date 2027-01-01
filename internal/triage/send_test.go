package triage

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestDwsSenderPrivateAndGroupArgs(t *testing.T) {
	var gotName string
	var gotArgs []string
	s := &DwsSender{Bin: "/usr/local/bin/dws", Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		gotName, gotArgs = name, append([]string{}, args...)
		return []byte("ok"), nil
	}}

	ev := Event{ID: "event_item:evt_1", Kind: "im_private", SenderID: "open-u1", ConversationID: "cid-private"}
	if err := s.Send(context.Background(), ev, "生产库地址是 10.0.0.8:3306。"); err != nil {
		t.Fatalf("Send private: %v", err)
	}
	want := []string{"chat", "+messages-send", "--as", "user", "--open-dingtalk-id", "open-u1",
		"--text", "生产库地址是 10.0.0.8:3306。", "--idempotency-key", "event_item:evt_1", "--yes"}
	if gotName != "/usr/local/bin/dws" || !reflect.DeepEqual(gotArgs, want) {
		t.Errorf("private: name=%q args=%v\nwant %v", gotName, gotArgs, want)
	}

	ev = Event{ID: "event_item:evt_2", Kind: "im_group_at", SenderID: "open-u1", ConversationID: "cid-group-9"}
	if err := s.Send(context.Background(), ev, "答复"); err != nil {
		t.Fatalf("Send group: %v", err)
	}
	want = []string{"chat", "+messages-send", "--as", "user", "--group", "cid-group-9",
		"--text", "答复", "--idempotency-key", "event_item:evt_2", "--yes"}
	if !reflect.DeepEqual(gotArgs, want) {
		t.Errorf("group args=%v\nwant %v", gotArgs, want)
	}
}

func TestDwsSenderRefusesNonIMAndMissingTarget(t *testing.T) {
	called := false
	s := &DwsSender{Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		called = true
		return nil, nil
	}}
	if err := s.Send(context.Background(), Event{ID: "event_item:m", Kind: "mail"}, "答复"); !errors.Is(err, ErrNotSendable) {
		t.Errorf("mail send err = %v, want ErrNotSendable", err)
	}
	if err := s.Send(context.Background(), Event{ID: "event_item:o", Kind: "oa_approval"}, "答复"); !errors.Is(err, ErrNotSendable) {
		t.Errorf("oa send err = %v, want ErrNotSendable", err)
	}
	if err := s.Send(context.Background(), Event{ID: "event_item:p", Kind: "im_private"}, "答复"); err == nil {
		t.Errorf("private without sender_id should fail")
	}
	if err := s.Send(context.Background(), Event{ID: "event_item:g", Kind: "im_group_at"}, "答复"); err == nil {
		t.Errorf("group without conversation_id should fail")
	}
	if called {
		t.Errorf("dws must not be invoked for refused sends")
	}
}

func TestDwsSenderReportsFailureOutput(t *testing.T) {
	s := &DwsSender{Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return []byte("not logged in"), errors.New("exit status 4")
	}}
	err := s.Send(context.Background(), Event{ID: "event_item:evt_3", Kind: "im_private", SenderID: "u"}, "答复")
	if err == nil || !strings.Contains(err.Error(), "dws 发送失败") || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("err = %v", err)
	}
}
