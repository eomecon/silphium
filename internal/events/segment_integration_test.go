package events

import (
	"testing"
	"time"
)

// mkIM builds one normalized IM message event for a raw dws payload shape.
func mkIM(kind, ext, convID, convName, sender string, at time.Time) Event {
	body := "消息 " + ext
	return Event{
		Source: SourceIM, Kind: kind, ExternalID: ext, Title: body, Body: body,
		SenderName: sender, SenderID: "open-" + sender,
		ConversationName: convName, ConversationID: convID,
		OccurredAt: at.UTC(), ReceivedAt: at.UTC(),
	}
}

func TestIMSegmentAggregationIntegration(t *testing.T) {
	db, ctx := openEventsIntegration(t)
	st := NewStore(db)
	t0 := time.Date(2027, 1, 1, 6, 0, 0, 0, time.UTC)

	// 1) First private message opens a segment.
	first, change, err := st.IngestIMMessage(ctx, mkIM(KindIMPrivate, "p1", "cid-duan", "段海生", "段海生", t0), false, IMSegmentWindow)
	if err != nil || change != ChangeCreated {
		t.Fatalf("p1: change=%v err=%v", change, err)
	}
	if first.MessageCount != 1 || first.Kind != KindIMPrivate || first.OccurredAt.Sub(t0) != 0 {
		t.Fatalf("first segment = %+v", first)
	}

	// 2) A message 10 minutes later joins the same segment.
	seg2, change, err := st.IngestIMMessage(ctx, mkIM(KindIMPrivate, "p2", "cid-duan", "段海生", "段海生", t0.Add(10*time.Minute)), false, IMSegmentWindow)
	if err != nil || change != ChangeAppended {
		t.Fatalf("p2: change=%v err=%v", change, err)
	}
	if seg2.ID != first.ID || seg2.MessageCount != 2 || !seg2.OccurredAt.Equal(t0.Add(10*time.Minute)) || seg2.Status != StatusUnread {
		t.Fatalf("appended segment = %+v", seg2)
	}

	// 3) Another 40 minutes later (gap 40 ≤ 45) still joins.
	if _, change, err := st.IngestIMMessage(ctx, mkIM(KindIMPrivate, "p3", "cid-duan", "段海生", "段海生", t0.Add(50*time.Minute)), false, IMSegmentWindow); err != nil || change != ChangeAppended {
		t.Fatalf("p3: change=%v err=%v", change, err)
	}

	// 4) Detail returns every message of the first segment in time order.
	got, err := st.GetEvent(ctx, first.ID)
	if err != nil {
		t.Fatalf("GetEvent: %v", err)
	}
	if got.MessageCount != 3 || len(got.Messages) != 3 {
		t.Fatalf("first segment detail: count=%d messages=%d", got.MessageCount, len(got.Messages))
	}
	if got.Messages[0].Body != "消息 p1" || got.Messages[1].Body != "消息 p2" || got.Messages[2].Body != "消息 p3" {
		t.Fatalf("messages out of order: %+v", got.Messages)
	}
	if got.Title != "消息 p3" {
		t.Fatalf("segment title should be the latest message, got %q", got.Title)
	}

	// 5) Duplicate push of a message already in the segment is dropped.
	if _, change, err := st.IngestIMMessage(ctx, mkIM(KindIMPrivate, "p2", "cid-duan", "段海生", "段海生", t0.Add(10*time.Minute)), false, IMSegmentWindow); err != nil || change != ChangeDuplicate {
		t.Fatalf("duplicate p2: change=%v err=%v", change, err)
	}

	// 6) Marking read then taking a new message makes the segment unread again.
	if _, err := st.SetStatus(ctx, first.ID, StatusRead); err != nil {
		t.Fatalf("SetStatus read: %v", err)
	}
	seg, change, err := st.IngestIMMessage(ctx, mkIM(KindIMPrivate, "p5", "cid-duan", "段海生", "段海生", t0.Add(60*time.Minute)), false, IMSegmentWindow)
	if err != nil || change != ChangeAppended || seg.ID != first.ID {
		t.Fatalf("p5: change=%v err=%v seg=%+v", change, err, seg)
	}
	if seg.Status != StatusUnread || seg.MessageCount != 4 {
		t.Fatalf("segment after new message = %+v", seg)
	}

	// 7) A 50-minute gap (60 → 110) opens a new segment in the same conversation.
	p4, change, err := st.IngestIMMessage(ctx, mkIM(KindIMPrivate, "p4", "cid-duan", "段海生", "段海生", t0.Add(110*time.Minute)), false, IMSegmentWindow)
	if err != nil || change != ChangeCreated {
		t.Fatalf("p4: change=%v err=%v", change, err)
	}
	if p4.ID == first.ID || p4.MessageCount != 1 {
		t.Fatalf("p4 should open a new segment: %+v", p4)
	}

	// 8) Group messages aggregate by group; an @me arrival promotes the whole segment.
	g1, change, err := st.IngestIMMessage(ctx, mkIM(KindIMGroup, "g1", "cid-grp", "运维群", "李四", t0), false, IMSegmentWindow)
	if err != nil || change != ChangeCreated || g1.Kind != KindIMGroup {
		t.Fatalf("g1: change=%v err=%v seg=%+v", change, err, g1)
	}
	g2, change, err := st.IngestIMMessage(ctx, mkIM(KindIMGroup, "g2", "cid-grp", "运维群", "李四", t0.Add(5*time.Minute)), false, IMSegmentWindow)
	if err != nil || change != ChangeAppended || g2.ID != g1.ID || g2.MessageCount != 2 {
		t.Fatalf("g2: change=%v err=%v seg=%+v", change, err, g2)
	}
	up, change, err := st.IngestIMMessage(ctx, mkIM(KindIMGroupAt, "g2", "cid-grp", "运维群", "李四", t0.Add(5*time.Minute)), true, IMSegmentWindow)
	if err != nil || change != ChangeUpgraded {
		t.Fatalf("g2 @me: change=%v err=%v", change, err)
	}
	if up.ID != g1.ID || up.Kind != KindIMGroupAt || up.MessageCount != 2 {
		t.Fatalf("promoted segment = %+v", up)
	}
	gd, err := st.GetEvent(ctx, g1.ID)
	if err != nil {
		t.Fatalf("GetEvent group: %v", err)
	}
	if len(gd.Messages) != 2 || gd.Messages[1].Mentioned != true || gd.Messages[0].Mentioned != false {
		t.Fatalf("group messages = %+v", gd.Messages)
	}

	// 9) A new @me message in the same group joins the (already promoted) segment.
	g3, change, err := st.IngestIMMessage(ctx, mkIM(KindIMGroupAt, "g3", "cid-grp", "运维群", "王五", t0.Add(8*time.Minute)), true, IMSegmentWindow)
	if err != nil || change != ChangeAppended || g3.ID != g1.ID || g3.MessageCount != 3 || g3.Kind != KindIMGroupAt {
		t.Fatalf("g3: change=%v err=%v seg=%+v", change, err, g3)
	}

	// 10) Another group stays a separate segment.
	gOther, change, err := st.IngestIMMessage(ctx, mkIM(KindIMGroup, "go1", "cid-other", "发布群", "王五", t0.Add(8*time.Minute)), false, IMSegmentWindow)
	if err != nil || change != ChangeCreated || gOther.ID == g1.ID {
		t.Fatalf("other group: change=%v err=%v seg=%+v", change, err, gOther)
	}

	// 11) Search matches any message inside the segment, not only the latest.
	res, err := st.ListEvents(ctx, ListFilter{Q: "p1"})
	if err != nil {
		t.Fatalf("ListEvents q: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].ID != first.ID {
		t.Fatalf("search p1 = %+v, want the first segment", res.Items)
	}
}

func TestClearLegacyLedgerIntegration(t *testing.T) {
	db, ctx := openEventsIntegration(t)
	st := NewStore(db)
	t0 := time.Date(2027, 1, 1, 4, 0, 0, 0, time.UTC)

	old, created, err := st.InsertEvent(ctx, Event{
		Source: SourceMail, Kind: KindMail, ExternalID: "legacy-1", Title: "旧邮件", Body: "旧正文",
		SenderName: "old@example.com", ConversationName: "me@example.com",
		OccurredAt: t0, ReceivedAt: t0,
	})
	if err != nil || !created || old.ID == "" {
		t.Fatalf("insert legacy: %v %v", created, err)
	}

	// First boot: legacy ledger is wiped and the marker is written.
	if err := st.ClearLegacyLedger(ctx, t0.Add(time.Hour)); err != nil {
		t.Fatalf("ClearLegacyLedger first: %v", err)
	}
	res, err := st.ListEvents(ctx, ListFilter{})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(res.Items) != 0 {
		t.Fatalf("legacy ledger not wiped: %+v", res.Items)
	}

	// New events survive later boots (the marker makes the wipe one-off).
	if _, created, err := st.InsertEvent(ctx, Event{
		Source: SourceMail, Kind: KindMail, ExternalID: "new-1", Title: "新邮件", Body: "新正文",
		SenderName: "new@example.com", ConversationName: "me@example.com",
		OccurredAt: t0.Add(2 * time.Hour), ReceivedAt: t0.Add(2 * time.Hour),
	}); err != nil || !created {
		t.Fatalf("insert new: %v %v", created, err)
	}
	if err := st.ClearLegacyLedger(ctx, t0.Add(3*time.Hour)); err != nil {
		t.Fatalf("ClearLegacyLedger second: %v", err)
	}
	res, err = st.ListEvents(ctx, ListFilter{})
	if err != nil || len(res.Items) != 1 || res.Items[0].Title != "新邮件" {
		t.Fatalf("new event should survive second boot: %v %+v", err, res.Items)
	}
}
