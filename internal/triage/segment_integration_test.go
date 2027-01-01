package triage

import (
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/cmdb"
	"github.com/eomecon/silphium/internal/events"
	"github.com/eomecon/silphium/internal/llm"
	tstore "github.com/eomecon/silphium/internal/store"
)

func TestServiceSegmentTriageIntegration(t *testing.T) {
	db, ctx := openTriageIntegration(t)
	st := NewStore(db)
	est := events.NewStore(db)
	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	t0 := now.Add(-10 * time.Minute)

	msg := func(ext, body string, at time.Time) events.Event {
		return events.Event{
			Source: events.SourceIM, Kind: events.KindIMPrivate, ExternalID: ext,
			Title: body, Body: body, SenderName: "张三", SenderID: "open-u1",
			ConversationName: "张三", ConversationID: "cid-seg",
			OccurredAt: at.UTC(), ReceivedAt: at.UTC(),
		}
	}
	// A private conversation segment of three messages (each gap ≤ 45 分钟).
	seg, change, err := est.IngestIMMessage(ctx, msg("s1", "在吗", t0), false, events.IMSegmentWindow)
	if err != nil || change != events.ChangeCreated {
		t.Fatalf("ingest s1: %v %v", change, err)
	}
	for i, body := range []string{"数据库连接地址是什么", "急"} {
		if _, change, err := est.IngestIMMessage(ctx, msg("s"+string(rune('1'+i+1)), body, t0.Add(time.Duration(i+1)*time.Minute)), false, events.IMSegmentWindow); err != nil || change != events.ChangeAppended {
			t.Fatalf("ingest follow-up: %v %v", change, err)
		}
	}

	good := `{"category":"数据库连接地址","category_def":"问某个环境数据库的地址或端口","evidence":[{"type":"cmdb","ref_id":"ci:db_prod","note":"主库地址"}],"draft":"生产库地址是 10.0.0.8:3306。","verdict":"yes"}`
	client := &fakeCompleter{replies: []llm.Reply{{Text: good}, {Text: good}, {Text: good}, {Text: good}, {Text: good}}}
	svc := newTestService(st, client, Sources{
		CMDB: fakeCMDB{
			hits: []cmdb.CISummary{{Key: "ci:db_prod", Type: "database", Name: "prod mysql", UpdatedAt: now}},
			cis:  map[string]cmdb.CI{"ci:db_prod": {Key: "ci:db_prod", Type: "database", Name: "prod mysql", Attrs: map[string]any{"address": "10.0.0.8:3306"}, UpdatedAt: now}},
		},
	}, &fakeSender{}, now)

	// 1) A segment waits for the quiet period, then triages the whole segment once.
	svc.OnEvent(seg.ID, seg.Kind)
	if len(svc.queue) != 0 {
		t.Fatalf("segment must wait for the quiet period")
	}
	svc.runJob(ctx, waitJob(t, svc))
	cur, err := st.Current(ctx, seg.ID)
	if err != nil || cur == nil || cur.State != StateDone {
		t.Fatalf("after quiet triage: %+v err=%v", cur, err)
	}
	if cur.MessageCount != 3 {
		t.Fatalf("triage message_count = %d, want 3", cur.MessageCount)
	}
	req := client.lastReq.Messages[1].Content
	for _, want := range []string{"在吗", "数据库连接地址是什么", "急"} {
		if !strings.Contains(req, want) {
			t.Errorf("prompt missing segment message %q", want)
		}
	}
	if strings.Index(req, "在吗") > strings.Index(req, "数据库连接地址是什么") {
		t.Errorf("segment messages should be in time order")
	}
	firstID := cur.ID

	// 2) New message in an undecided segment → 「有新消息」 → auto re-triage becomes current.
	upd, change, err := est.IngestIMMessage(ctx, msg("s4", "谢谢", t0.Add(4*time.Minute)), false, events.IMSegmentWindow)
	if err != nil || change != events.ChangeAppended || upd.MessageCount != 4 {
		t.Fatalf("append s4: %v %v %+v", change, err, upd)
	}
	svc.OnEvent(upd.ID, upd.Kind)
	svc.runJob(ctx, waitJob(t, svc))
	cur2, _ := st.Current(ctx, seg.ID)
	if cur2 == nil || cur2.ID == firstID || cur2.State != StateDone || cur2.MessageCount != 4 || cur2.Decision != DecisionOpen {
		t.Fatalf("after new-message retriage: %+v", cur2)
	}
	// The old triage row is kept as history (current=false).
	oldRows, err := tstore.QueryMany[triageRow](ctx, db,
		`SELECT * FROM triage WHERE event_id = $id AND id = type::record($tid);`,
		map[string]any{"id": seg.ID, "tid": firstID})
	if err != nil || len(oldRows) != 1 || oldRows[0].Current {
		t.Fatalf("old triage row should be kept and retired: %+v err=%v", oldRows, err)
	}

	// 3) Close the segment (adopted).
	if _, err := svc.Decide(ctx, seg.ID, DecisionInput{Decision: DecisionAdopted}); err != nil {
		t.Fatalf("Decide adopted: %v", err)
	}

	// 4) New message on a closed segment: appended, but auto triage is skipped.
	upd5, change, err := est.IngestIMMessage(ctx, msg("s5", "还有个问题", t0.Add(30*time.Minute)), false, events.IMSegmentWindow)
	if err != nil || change != events.ChangeAppended || upd5.MessageCount != 5 {
		t.Fatalf("append s5: %v %v %+v", change, err, upd5)
	}
	svc.OnEvent(upd5.ID, upd5.Kind)
	svc.runJob(ctx, waitJob(t, svc))
	after, _ := st.Current(ctx, seg.ID)
	if after == nil || after.ID != cur2.ID || after.Decision != DecisionAdopted {
		t.Fatalf("closed segment must not be re-triaged automatically: %+v", after)
	}

	// 5) A human 「重新研判」 reopens it (message_count 5 > 4), back to 待我决定.
	rerun, err := svc.Rerun(ctx, seg.ID)
	if err != nil {
		t.Fatalf("Rerun reopened segment: %v", err)
	}
	if rerun.MessageCount != 5 || rerun.Decision != DecisionOpen {
		t.Fatalf("rerun record = %+v", rerun)
	}
	svc.runJob(ctx, waitJob(t, svc))
	cur3, _ := st.Current(ctx, seg.ID)
	if cur3 == nil || cur3.ID != rerun.ID || cur3.State != StateDone || cur3.Decision != DecisionOpen {
		t.Fatalf("after reopen: %+v", cur3)
	}
	if _, err := svc.Decide(ctx, seg.ID, DecisionInput{Decision: DecisionAdopted}); err != nil {
		t.Fatalf("Decide after reopen: %v", err)
	}

	// 6) Same-category counts never double-count a segment that closed twice.
	cases, err := st.CasesSameCategory(ctx, "数据库连接地址", now.Add(time.Hour), "event_item:another")
	if err != nil {
		t.Fatalf("CasesSameCategory: %v", err)
	}
	if len(cases) != 1 {
		t.Fatalf("segment closed twice should count once, got %d cases", len(cases))
	}
	// …and the segment's own earlier case is excluded while triaging it.
	own, err := st.CasesSameCategory(ctx, "数据库连接地址", now.Add(time.Hour), seg.ID)
	if err != nil || len(own) != 0 {
		t.Fatalf("own cases should be excluded: %d %v", len(own), err)
	}
}
