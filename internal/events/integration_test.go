package events

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	root "github.com/eomecon/silphium"
	"github.com/eomecon/silphium/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

const eventsTestNamespace = "silphium_events_test"

func envOrTest(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func applyEventsTestSQL(ctx context.Context, db *store.Store, src string) error {
	for i, stmt := range store.SplitStatements(src) {
		upper := strings.ToUpper(strings.TrimSpace(stmt))
		if strings.HasPrefix(upper, "USE ") {
			continue
		}
		qs := []surrealdb.QueryStmt{{SQL: stmt}}
		if err := store.QueryRaw(ctx, db, &qs); err != nil {
			return fmt.Errorf("第 %d 条语句失败: %w", i+1, err)
		}
		if len(qs) > 0 && qs[0].Result.Status != "OK" {
			var msg any
			_ = qs[0].GetResult(&msg)
			return fmt.Errorf("第 %d 条语句状态 %s: %v", i+1, qs[0].Result.Status, msg)
		}
	}
	return nil
}

func wipeEventsTestTables(ctx context.Context, db *store.Store) error {
	for _, table := range []string{"event_item", "event_message", "event_maintenance", "event_source", "triage", "triage_case"} {
		qs := []surrealdb.QueryStmt{{SQL: "DELETE " + table + ";"}}
		if err := store.QueryRaw(ctx, db, &qs); err != nil {
			return fmt.Errorf("清理 %s: %w", table, err)
		}
	}
	return nil
}

// openEventsIntegration opens the test DB (SILPHIUM_TEST_ENDPOINT), applies the
// migrations into an isolated namespace and starts from empty event tables.
func openEventsIntegration(t *testing.T) (*store.Store, context.Context) {
	t.Helper()
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过 events 集成测试（需要真库）")
	}
	ctx := context.Background()
	db, err := store.Open(ctx, store.Config{
		Endpoint:  endpoint,
		Username:  envOrTest("SILPHIUM_TEST_USER", "root"),
		Password:  envOrTest("SILPHIUM_TEST_PASS", "root"),
		Namespace: eventsTestNamespace,
		Database:  "main",
	})
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(context.Background()) })

	migrations, err := root.Migrations()
	if err != nil {
		t.Fatalf("读取迁移失败: %v", err)
	}
	for _, m := range migrations {
		if err := applyEventsTestSQL(ctx, db, m.SQL); err != nil {
			t.Fatalf("应用迁移 %s 失败: %v", m.Name, err)
		}
	}
	// 0034 must be idempotent (startup applies it on every boot).
	for pass := 2; pass <= 3; pass++ {
		for _, m := range migrations {
			if strings.Contains(m.Name, "0034_events") {
				if err := applyEventsTestSQL(ctx, db, m.SQL); err != nil {
					t.Fatalf("第 %d 遍应用 %s 失败: %v", pass, m.Name, err)
				}
			}
		}
	}
	if err := wipeEventsTestTables(ctx, db); err != nil {
		t.Fatalf("清理 events 测试表失败: %v", err)
	}
	t.Cleanup(func() {
		if err := wipeEventsTestTables(context.Background(), db); err != nil {
			t.Logf("清理 events 测试表失败: %v", err)
		}
	})
	return db, ctx
}

func TestStoreEventsIntegration(t *testing.T) {
	db, ctx := openEventsIntegration(t)
	st := NewStore(db)
	clock := time.Date(2027, 1, 1, 4, 0, 0, 0, time.UTC)

	if err := st.EnsureSources(ctx); err != nil {
		t.Fatalf("EnsureSources: %v", err)
	}
	if err := st.EnsureSources(ctx); err != nil {
		t.Fatalf("EnsureSources second call: %v", err)
	}
	rows, err := st.SourceRows(ctx)
	if err != nil {
		t.Fatalf("SourceRows: %v", err)
	}
	if len(rows) != 3 || rows[SourceIM].Paused || rows[SourceMail].Paused {
		t.Fatalf("unexpected source rows: %+v", rows)
	}

	mk := func(kind, ext string, at time.Time) Event {
		return Event{
			Source: SourceOf(kind), Kind: kind, ExternalID: ext, Title: "title " + ext,
			Body: "body " + ext, SenderName: "张三", ConversationName: "运维群",
			OccurredAt: at, ReceivedAt: at.Add(time.Second),
		}
	}

	ev1, change, err := st.IngestIMMessage(ctx, mk(KindIMGroup, "m-1", clock), false, IMSegmentWindow)
	if err != nil || change != ChangeCreated {
		t.Fatalf("IngestIMMessage m-1: change=%v err=%v", change, err)
	}
	if ev1.ID == "" || ev1.Status != StatusUnread || ev1.NotifyState != NotifyNotSent || ev1.MessageCount != 1 {
		t.Fatalf("unexpected inserted event: %+v", ev1)
	}

	// Duplicate push (reconnect replay) must not create a second row.
	if _, change, err := st.IngestIMMessage(ctx, mk(KindIMGroup, "m-1", clock), false, IMSegmentWindow); err != nil || change != ChangeDuplicate {
		t.Fatalf("duplicate ingest: change=%v err=%v", change, err)
	}

	// @me arrives after all-group for the same message → promote + notify.
	up, change, err := st.IngestIMMessage(ctx, mk(KindIMGroupAt, "m-1", clock), true, IMSegmentWindow)
	if err != nil || change != ChangeUpgraded {
		t.Fatalf("upgrade via @me: change=%v err=%v", change, err)
	}
	if up.Kind != KindIMGroupAt || up.ID != ev1.ID {
		t.Fatalf("upgrade result = %+v", up)
	}
	if _, change, err := st.IngestIMMessage(ctx, mk(KindIMGroupAt, "m-1", clock), true, IMSegmentWindow); err != nil || change != ChangeDuplicate {
		t.Fatalf("second upgrade should be a duplicate: change=%v err=%v", change, err)
	}

	// Private, OA approval, mail, and an ignored event for filters.
	if _, change, err := st.IngestIMMessage(ctx, mk(KindIMPrivate, "p-1", clock.Add(time.Minute)), false, IMSegmentWindow); err != nil || change != ChangeCreated {
		t.Fatalf("ingest private: %v %v", change, err)
	}
	oa := mk(KindOAApproval, "t-1", clock.Add(2*time.Minute))
	oa.OAState = OAStatePending
	oa.OAInstanceID = "inst-1"
	if _, created, err := st.InsertEvent(ctx, oa); err != nil || !created {
		t.Fatalf("insert oa: %v %v", created, err)
	}
	if _, created, err := st.InsertEvent(ctx, mk(KindMail, "mail-1", clock.Add(3*time.Minute))); err != nil || !created {
		t.Fatalf("insert mail: %v %v", created, err)
	}
	m2 := mk(KindIMGroup, "m-2", clock.Add(4*time.Minute))
	m2.ConversationID, m2.ConversationName = "cid-2", "运维二群"
	ignored, change, err := st.IngestIMMessage(ctx, m2, false, IMSegmentWindow)
	if err != nil || change != ChangeCreated {
		t.Fatalf("ingest m-2: %v %v", change, err)
	}
	if _, err := st.SetStatus(ctx, ignored.ID, StatusIgnored); err != nil {
		t.Fatalf("SetStatus ignored: %v", err)
	}
	if _, err := st.SetStatus(ctx, ignored.ID, "bogus"); err == nil {
		t.Fatal("SetStatus should reject an unknown status")
	}
	if _, err := st.SetStatus(ctx, "event_item:nope", StatusRead); err != ErrNotFound {
		t.Fatalf("SetStatus missing = %v, want ErrNotFound", err)
	}

	// Unread count: m-1(at), p-1, oa, mail = 4 (ignored m-2 excluded).
	if n, err := st.UnreadCount(ctx); err != nil || n != 4 {
		t.Fatalf("UnreadCount = %d, %v; want 4", n, err)
	}

	// Default list: active (unread + read), newest first, ignored hidden.
	res, err := st.ListEvents(ctx, ListFilter{})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(res.Items) != 4 || res.Unread != 4 || res.NextBefore != "" {
		t.Fatalf("default list: len=%d unread=%d next=%q", len(res.Items), res.Unread, res.NextBefore)
	}
	wantOrder := []string{"mail-1", "t-1", "p-1", "m-1"}
	for i, want := range wantOrder {
		if res.Items[i].ExternalID != want {
			t.Fatalf("order[%d] = %s, want %s", i, res.Items[i].ExternalID, want)
		}
	}

	// Paging: limit 2 → two pages covering all 4, no duplicates.
	page1, err := st.ListEvents(ctx, ListFilter{Limit: 2})
	if err != nil || len(page1.Items) != 2 || page1.NextBefore == "" {
		t.Fatalf("page1: len=%d next=%q err=%v", len(page1.Items), page1.NextBefore, err)
	}
	page2, err := st.ListEvents(ctx, ListFilter{Limit: 2, Before: page1.NextBefore})
	if err != nil || len(page2.Items) != 2 || page2.NextBefore != "" {
		t.Fatalf("page2: len=%d next=%q err=%v", len(page2.Items), page2.NextBefore, err)
	}
	if page1.Items[0].ID == page2.Items[0].ID || page1.Items[1].ID == page2.Items[0].ID {
		t.Fatalf("pages overlap: %v vs %v", page1.Items, page2.Items)
	}
	if _, err := st.ListEvents(ctx, ListFilter{Before: "garbage"}); err != ErrBadCursor {
		t.Fatalf("bad cursor err = %v", err)
	}

	// Filters: source, kind, status, keyword.
	if got, _ := st.ListEvents(ctx, ListFilter{Source: SourceOA}); len(got.Items) != 1 || got.Items[0].Kind != KindOAApproval {
		t.Fatalf("source filter: %+v", got.Items)
	}
	if got, _ := st.ListEvents(ctx, ListFilter{Kind: KindIMGroupAt}); len(got.Items) != 1 {
		t.Fatalf("kind filter: %+v", got.Items)
	}
	if got, _ := st.ListEvents(ctx, ListFilter{Status: StatusIgnored}); len(got.Items) != 1 || got.Items[0].ExternalID != "m-2" {
		t.Fatalf("ignored filter: %+v", got.Items)
	}
	if got, _ := st.ListEvents(ctx, ListFilter{Status: StatusUnread, Source: SourceIM}); len(got.Items) != 2 {
		t.Fatalf("unread+source filter: %+v", got.Items)
	}
	if got, _ := st.ListEvents(ctx, ListFilter{Q: "MAIL-1"}); len(got.Items) != 1 {
		t.Fatalf("keyword lower-case filter: %+v", got.Items)
	}
	if got, _ := st.ListEvents(ctx, ListFilter{Q: "张三"}); len(got.Items) != 4 {
		t.Fatalf("keyword on sender_name: %+v", got.Items)
	}
	if _, err := st.ListEvents(ctx, ListFilter{Status: "bogus"}); err == nil {
		t.Fatal("invalid status filter should error")
	}

	// Notable states + OA completion marks.
	if err := st.MarkNotified(ctx, ev1.ID, clock.Add(2*time.Second)); err != nil {
		t.Fatalf("MarkNotified: %v", err)
	}
	got1, err := st.GetEvent(ctx, ev1.ID)
	if err != nil || got1.NotifyState != NotifySent || got1.NotifiedAt == nil {
		t.Fatalf("notified event = %+v, %v", got1, err)
	}
	// MarkNotified is CAS on not_sent: a second call changes nothing.
	if err := st.MarkNotified(ctx, ev1.ID, clock.Add(3*time.Second)); err != nil {
		t.Fatalf("MarkNotified second: %v", err)
	}
	if again, _ := st.GetEvent(ctx, ev1.ID); again.NotifiedAt == nil || !again.NotifiedAt.Equal(*got1.NotifiedAt) {
		t.Fatalf("notified_at was overwritten: %v → %v", got1.NotifiedAt, again.NotifiedAt)
	}

	private, _ := st.ListEvents(ctx, ListFilter{Kind: KindIMPrivate})
	if err := st.MarkNotifyFailed(ctx, private.Items[0].ID, "dws 发送通知失败: boom"); err != nil {
		t.Fatalf("MarkNotifyFailed: %v", err)
	}
	failed, _ := st.GetEvent(ctx, private.Items[0].ID)
	if failed.NotifyState != NotifyFailed || !strings.Contains(failed.NotifyError, "boom") {
		t.Fatalf("failed event = %+v", failed)
	}

	if n, err := st.MarkOADoneByTask(ctx, "t-1"); err != nil || n != 1 {
		t.Fatalf("MarkOADoneByTask: n=%d err=%v", n, err)
	}
	if n, err := st.MarkOADoneByTask(ctx, "t-1"); err != nil || n != 0 {
		t.Fatalf("MarkOADoneByTask second: n=%d err=%v", n, err)
	}
	oaList, _ := st.ListEvents(ctx, ListFilter{Kind: KindOAApproval})
	if oaList.Items[0].OAState != OAStateDone {
		t.Fatalf("oa_state = %q, want done", oaList.Items[0].OAState)
	}

	// Instance-level completion marks every pending event of that instance.
	oa2 := mk(KindOAApproval, "t-2", clock.Add(5*time.Minute))
	oa2.OAState, oa2.OAInstanceID = OAStatePending, "inst-2"
	if _, created, err := st.InsertEvent(ctx, oa2); err != nil || !created {
		t.Fatalf("insert oa2: %v %v", created, err)
	}
	if n, err := st.MarkOADoneByInstance(ctx, "inst-2"); err != nil || n != 1 {
		t.Fatalf("MarkOADoneByInstance: n=%d err=%v", n, err)
	}

	// Source bookkeeping: pause, last event time, drop counter.
	if err := st.SetPaused(ctx, SourceMail, true); err != nil {
		t.Fatalf("SetPaused: %v", err)
	}
	if err := st.SetPaused(ctx, "twitter", true); err == nil {
		t.Fatal("SetPaused unknown source should error")
	}
	if err := st.TouchSourceEvent(ctx, SourceIM, clock.Add(10*time.Minute)); err != nil {
		t.Fatalf("TouchSourceEvent: %v", err)
	}
	// Older event must not move last_event_at backwards.
	if err := st.TouchSourceEvent(ctx, SourceIM, clock); err != nil {
		t.Fatalf("TouchSourceEvent older: %v", err)
	}
	if err := st.RecordDrop(ctx, SourceOA, "OA 办结事件未找到对应待审批事件", clock); err != nil {
		t.Fatalf("RecordDrop: %v", err)
	}
	rows, _ = st.SourceRows(ctx)
	if !rows[SourceMail].Paused || rows[SourceIM].LastEventAt == nil {
		t.Fatalf("source rows after updates: %+v", rows)
	}
	if rows[SourceOA].DroppedCount != 1 || !strings.Contains(rows[SourceOA].LastDrop, "OA 办结") {
		t.Fatalf("drop counter: %+v", rows[SourceOA])
	}

	// GetEvent on garbage ids must be ErrNotFound, not a SurrealQL error.
	if _, err := st.GetEvent(ctx, "not-an-id"); err != ErrNotFound {
		t.Fatalf("GetEvent garbage = %v", err)
	}
}

// fakeProcess is an in-memory listener child: the test pushes stdout / stderr
// lines and Terminate closes the pipes so Wait returns.
type fakeProcess struct {
	stdoutR *io.PipeReader
	stdoutW *io.PipeWriter
	stderrR *io.PipeReader
	stderrW *io.PipeWriter
	done    chan struct{}
	once    sync.Once
}

func newFakeProcess() *fakeProcess {
	or, ow := io.Pipe()
	er, ew := io.Pipe()
	return &fakeProcess{stdoutR: or, stdoutW: ow, stderrR: er, stderrW: ew, done: make(chan struct{})}
}

func (p *fakeProcess) Stdout() io.ReadCloser { return p.stdoutR }
func (p *fakeProcess) Stderr() io.ReadCloser { return p.stderrR }
func (p *fakeProcess) Terminate() error      { p.finish(); return nil }
func (p *fakeProcess) Kill() error           { p.finish(); return nil }
func (p *fakeProcess) Wait() error           { <-p.done; return nil }

func (p *fakeProcess) finish() {
	p.once.Do(func() {
		_ = p.stdoutW.Close()
		_ = p.stderrW.Close()
		close(p.done)
	})
}

func (p *fakeProcess) emit(line string) {
	_, _ = fmt.Fprintln(p.stdoutW, line)
}

func (p *fakeProcess) ready() {
	_, _ = fmt.Fprintln(p.stderrW, "[event] ready event_key=test")
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func listenerID(args []string) string {
	joined := strings.Join(args, " ")
	switch {
	case joined == "":
		return ""
	case strings.Contains(joined, "+listen-im") && strings.Contains(joined, "all-direct"):
		return "direct"
	case strings.Contains(joined, "+listen-im") && strings.Contains(joined, "all-group"):
		return "group"
	case strings.Contains(joined, "+listen-im") && strings.Contains(joined, "at-me"):
		return "atme"
	case strings.Contains(joined, "user_oa_approval_task_created"):
		return "oa"
	case strings.Contains(joined, "user_mail_message_created"):
		return "mail"
	}
	return joined
}

func TestServiceDwsFlowIntegration(t *testing.T) {
	db, _ := openEventsIntegration(t)
	st := NewStore(db)

	var mu sync.Mutex
	procs := map[string]*fakeProcess{}
	started := make(chan string, 16)
	start := func(_ string, args ...string) (process, error) {
		p := newFakeProcess()
		id := listenerID(args)
		mu.Lock()
		procs[id] = p
		mu.Unlock()
		started <- id
		return p, nil
	}
	proc := func(id string) *fakeProcess {
		mu.Lock()
		defer mu.Unlock()
		return procs[id]
	}
	svc := NewService(Options{
		Store: st, Bin: "dws",
		MailEmailUID: "box-1", SelfOpenID: "open-self",
		Start: start,
		Run:   func(context.Context, string, ...string) (string, error) { return "{}", nil },
	})

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan struct{})
	go func() { defer close(runDone); svc.Run(ctx) }()
	defer func() { cancel(); <-runDone }()

	// 5 listeners: im×3 (all-direct, all-group, at-me), oa×1, mail×1.
	want := map[string]bool{"direct": true, "group": true, "atme": true, "oa": true, "mail": true}
	for i := 0; i < 5; i++ {
		select {
		case id := <-started:
			if !want[id] {
				t.Fatalf("unexpected listener %q", id)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("only %d listeners started", i)
		}
	}

	// One ready line per listener → sources become connected.
	for _, id := range []string{"direct", "group", "atme", "oa", "mail"} {
		proc(id).ready()
	}
	waitFor(t, "im connected", func() bool { return svc.Source(SourceIM).State == StateConnected })
	waitFor(t, "oa connected", func() bool { return svc.Source(SourceOA).State == StateConnected })
	waitFor(t, "mail connected", func() bool { return svc.Source(SourceMail).State == StateConnected })

	const base = `"conversation_id":"g-1","conversation_title":"运维群","sender":"张三","sender_open_dingtalk_id":"open-1","create_time":1798776000000`
	const base2 = `"conversation_id":"g-2","conversation_title":"发布群","sender":"张三","sender_open_dingtalk_id":"open-1","create_time":1798776000000`

	// 1) all-group first: im_group lands in the ledger, nothing is pushed.
	proc("group").emit(`{"type":"user_im_message_receive_group_all","message_id":"m-1",` + base + `,"content":"数据库连接地址？"}`)
	waitFor(t, "im_group m-1", func() bool {
		res, _ := st.ListEvents(context.Background(), ListFilter{Kind: KindIMGroup})
		return len(res.Items) == 1 && res.Items[0].ExternalID == "m-1" && res.Items[0].NotifyState == NotifyNotSent
	})

	// 2) at-me for the same message: promote to im_group_at (R4), still only stored.
	proc("atme").emit(`{"type":"user_im_message_receive_at","message_id":"m-1",` + base + `,"content":"数据库连接地址？"}`)
	waitFor(t, "im_group_at m-1", func() bool {
		res, _ := st.ListEvents(context.Background(), ListFilter{Kind: KindIMGroupAt})
		return len(res.Items) == 1 && res.Items[0].ExternalID == "m-1" && res.Items[0].NotifyState == NotifyNotSent
	})
	// The duplicate all-group line must not create a second row.
	proc("group").emit(`{"type":"user_im_message_receive_group_all","message_id":"m-1",` + base + `,"content":"数据库连接地址？"}`)
	time.Sleep(80 * time.Millisecond)
	if n, _ := st.UnreadCount(context.Background()); n != 1 {
		t.Fatalf("unread after duplicate = %d, want 1", n)
	}

	// 3) at-me first, then all-group for a new message: one event, stays im_group_at.
	proc("atme").emit(`{"type":"user_im_message_receive_at","message_id":"m-2",` + base2 + `,"content":"发布怎么走？"}`)
	waitFor(t, "m-2 stored", func() bool {
		res, _ := st.ListEvents(context.Background(), ListFilter{Kind: KindIMGroupAt})
		for _, it := range res.Items {
			if it.ExternalID == "m-2" && it.NotifyState == NotifyNotSent {
				return true
			}
		}
		return false
	})
	proc("group").emit(`{"type":"user_im_message_receive_group_all","message_id":"m-2",` + base2 + `,"content":"发布怎么走？"}`)
	time.Sleep(80 * time.Millisecond)
	if res, _ := st.ListEvents(context.Background(), ListFilter{Kind: KindIMGroupAt}); len(res.Items) != 2 {
		t.Fatalf("im_group_at after m-2 group dup = %d, want 2", len(res.Items))
	}

	// 4) private message → im_private, ledger only (no DingTalk push).
	proc("direct").emit(`{"type":"user_im_message_receive_o2o_all","message_id":"p-1","conversation_id":"d-1","sender":"李四","content":"在吗","create_time":1798776060000}`)
	waitFor(t, "im_private p-1", func() bool {
		res, _ := st.ListEvents(context.Background(), ListFilter{Kind: KindIMPrivate})
		return len(res.Items) == 1 && res.Items[0].NotifyState == NotifyNotSent
	})

	// 4b) A message sent by the logged-in user themselves (self openDingTalkId)
	// is ignored: keeping it would echo our own sends back as new events.
	proc("direct").emit(`{"type":"user_im_message_receive_o2o_all","message_id":"p-self","conversation_id":"d-self","sender":"我自己","sender_open_dingtalk_id":"open-self","content":"【私聊消息】李四","create_time":1798776061000}`)
	time.Sleep(120 * time.Millisecond)
	if res, _ := st.ListEvents(context.Background(), ListFilter{Kind: KindIMPrivate}); len(res.Items) != 1 {
		t.Fatalf("self-sent message must be ignored, got %d im_private rows", len(res.Items))
	}

	// 5) OA task created → oa_approval pending; task finished → done.
	proc("oa").emit(`{"type":"user_oa_approval_task_created","taskId":"t-1","processInstanceId":"inst-1","title":"请假审批","originatorUserId":"u-9","originatorName":"王五"}`)
	waitFor(t, "oa approval", func() bool {
		res, _ := st.ListEvents(context.Background(), ListFilter{Kind: KindOAApproval})
		return len(res.Items) == 1 && res.Items[0].NotifyState == NotifyNotSent
	})
	proc("oa").emit(`{"type":"user_oa_approval_task_finished","taskId":"t-1","processInstanceId":"inst-1"}`)
	waitFor(t, "oa done", func() bool {
		res, _ := st.ListEvents(context.Background(), ListFilter{Kind: KindOAApproval})
		return len(res.Items) == 1 && res.Items[0].OAState == OAStateDone
	})

	// 6) New mail → mail event, ledger only.
	proc("mail").emit(`{"type":"user_mail_message_created","message_id":"mail-1","subject":"发布通知","from":"ci@example.com","email":"me@example.com","summary":"今晚八点发布","create_time":"2027-01-01T04:00:00Z"}`)
	waitFor(t, "mail stored", func() bool {
		res, _ := st.ListEvents(context.Background(), ListFilter{Kind: KindMail})
		return len(res.Items) == 1 && res.Items[0].NotifyState == NotifyNotSent
	})

	// 7) A payload without ids is dropped and counted, not stored.
	before, _ := st.UnreadCount(context.Background())
	proc("group").emit(`{"type":"user_im_message_receive_group_all","content":"no id"}`)
	waitFor(t, "drop counted", func() bool { return svc.Source(SourceIM).Dropped >= 1 })
	if after, _ := st.UnreadCount(context.Background()); after != before {
		t.Fatalf("dropped payload changed unread %d → %d", before, after)
	}

	// 8) Pause persists and turns the source state paused; resume reconnects.
	if _, err := svc.SetPaused(context.Background(), SourceIM, true); err != nil {
		t.Fatalf("SetPaused im: %v", err)
	}
	if got := svc.Source(SourceIM); got.State != StatePaused || !got.Paused {
		t.Fatalf("paused source = %+v", got)
	}
	if _, err := svc.SetPaused(context.Background(), "twitter", true); err == nil {
		t.Fatal("SetPaused unknown source should error")
	}
	if _, err := svc.SetPaused(context.Background(), SourceIM, false); err != nil {
		t.Fatalf("resume im: %v", err)
	}
	// Resuming starts 3 fresh IM listeners.
	for i := 0; i < 3; i++ {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatalf("resume started only %d IM listeners", i)
		}
	}
}
