package events

import (
	"testing"
	"time"
)

// TestOnEventCallbackIntegration drives the same handleLine path a live dws
// listener stdout line takes and checks the OnEvent callback that feeds triage:
// every newly landed event fires it once (including an im_group row promoted to
// im_group_at), while duplicates and one's own messages do not.
func TestOnEventCallbackIntegration(t *testing.T) {
	db, ctx := openEventsIntegration(t)
	st := NewStore(db)
	now := time.Date(2027, 1, 1, 4, 0, 0, 0, time.UTC)
	var got []Event
	svc := NewService(Options{
		Store:   st,
		Now:     func() time.Time { return now },
		OnEvent: func(ev Event) { got = append(got, ev) },
	})
	im := svc.rt[SourceIM]
	direct := listenerSpec{source: SourceIM, kind: "all-direct"}
	allGroup := listenerSpec{source: SourceIM, kind: "all-group"}
	atMe := listenerSpec{source: SourceIM, kind: "at-me"}

	// 1. A private message lands → callback with im_private.
	svc.handleLine(ctx, im, direct,
		`{"message_id":"msg-p1","conversation_id":"cid-1","sender":"张三","sender_open_dingtalk_id":"open-1","content":"数据库连接地址是多少？","create_time":1798776000000}`)
	if len(got) != 1 || got[0].Kind != KindIMPrivate || got[0].ID == "" || got[0].ExternalID != "msg-p1" {
		t.Fatalf("after private line: %+v", got)
	}

	// 2. The same line again is a duplicate → no second callback.
	svc.handleLine(ctx, im, direct,
		`{"message_id":"msg-p1","conversation_id":"cid-1","sender":"张三","sender_open_dingtalk_id":"open-1","content":"数据库连接地址是多少？","create_time":1798776000000}`)
	if len(got) != 1 {
		t.Fatalf("duplicate must not fire OnEvent, got %d", len(got))
	}

	// 3. Group chatter without @me lands as im_group → callback fires (the
	// inbox reports every new event; triage decides scope itself).
	svc.handleLine(ctx, im, allGroup,
		`{"message_id":"msg-g1","conversation_id":"cid-group","sender":"李四","sender_open_dingtalk_id":"open-2","content":"大家好","create_time":1798776001000,"conversation_title":"运维群"}`)
	if len(got) != 2 || got[1].Kind != KindIMGroup {
		t.Fatalf("after group line: %+v", got)
	}

	// 4. The at-me listener then promotes that row → callback with the new kind.
	svc.handleLine(ctx, im, atMe,
		`{"message_id":"msg-g1","conversation_id":"cid-group","sender":"李四","sender_open_dingtalk_id":"open-2","content":"大家好","create_time":1798776001000,"conversation_title":"运维群"}`)
	if len(got) != 3 || got[2].Kind != KindIMGroupAt || got[2].ID != got[1].ID {
		t.Fatalf("after at-me promotion: %+v", got)
	}

	// 5. One's own message is ignored before it reaches the ledger.
	svc.selfID = "open-self"
	svc.handleLine(ctx, im, direct,
		`{"message_id":"msg-self","conversation_id":"cid-self","sender":"我","sender_open_dingtalk_id":"open-self","content":"我自己发的","create_time":1798776002000}`)
	if len(got) != 3 {
		t.Fatalf("self message must not fire OnEvent, got %d", len(got))
	}

	// 6. OA approval and new mail land too.
	oa := svc.rt[SourceOA]
	svc.handleLine(ctx, oa, listenerSpec{source: SourceOA, kind: "oa"},
		`{"type":"user_oa_approval_task_created","taskId":"t-1","processInstanceId":"p-1","title":"请假审批","originatorUserId":"u-1","originatorName":"王五"}`)
	mail := svc.rt[SourceMail]
	svc.handleLine(ctx, mail, listenerSpec{source: SourceMail, kind: "mail"},
		`{"message_id":"mail-1","subject":"发布通知","from":"ci@example.com","email":"me@example.com","email_uid":"box-1","summary":"今晚八点发布","create_time":"2027-01-01 03:59:00"}`)
	if len(got) != 5 || got[3].Kind != KindOAApproval || got[4].Kind != KindMail {
		t.Fatalf("after OA/mail lines: %+v", got)
	}
}
