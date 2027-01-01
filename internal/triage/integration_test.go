package triage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	root "github.com/eomecon/silphium"
	"github.com/eomecon/silphium/internal/cmdb"
	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/events"
	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

const triageTestNamespace = "silphium_triage_test"

func envOrTest(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func applyTriageTestSQL(ctx context.Context, db *store.Store, src string) error {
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

// openTriageIntegration opens the test DB (SILPHIUM_TEST_ENDPOINT), applies
// every migration into an isolated namespace and starts from empty triage /
// event tables.
func openTriageIntegration(t *testing.T) (*store.Store, context.Context) {
	t.Helper()
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过 triage 集成测试（需要真库）")
	}
	ctx := context.Background()
	db, err := store.Open(ctx, store.Config{
		Endpoint:  endpoint,
		Username:  envOrTest("SILPHIUM_TEST_USER", "root"),
		Password:  envOrTest("SILPHIUM_TEST_PASS", "root"),
		Namespace: triageTestNamespace,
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
		if err := applyTriageTestSQL(ctx, db, m.SQL); err != nil {
			t.Fatalf("应用迁移 %s 失败: %v", m.Name, err)
		}
	}
	for _, table := range []string{"triage", "triage_case", "event_item", "event_message", "event_maintenance", "event_source"} {
		qs := []surrealdb.QueryStmt{{SQL: "DELETE " + table + ";"}}
		if err := store.QueryRaw(ctx, db, &qs); err != nil {
			t.Fatalf("清理 %s: %v", table, err)
		}
	}
	return db, ctx
}

func insertTestEvent(t *testing.T, ctx context.Context, db *store.Store, kind, ext string, at time.Time, mutate func(*events.Event)) events.Event {
	t.Helper()
	ev := events.Event{
		Source: events.SourceOf(kind), Kind: kind, ExternalID: ext,
		Title: "数据库连接地址是什么", Body: "生产库地址发我一下", SenderName: "张三",
		SenderID: "open-u1", ConversationName: "张三", ConversationID: "cid-1",
		OccurredAt: at.UTC(), ReceivedAt: at.UTC(),
	}
	if mutate != nil {
		mutate(&ev)
	}
	stored, created, err := events.NewStore(db).InsertEvent(ctx, ev)
	if err != nil || !created {
		t.Fatalf("insert event: created=%v err=%v", created, err)
	}
	return stored
}

func ptr[T any](v T) *T { return &v }

func triEvent(t *testing.T, ctx context.Context, st *Store, id string) Event {
	t.Helper()
	ev, err := st.GetEvent(ctx, id)
	if err != nil {
		t.Fatalf("GetEvent(%s): %v", id, err)
	}
	return ev
}

func TestStoreLifecycleIntegration(t *testing.T) {
	db, ctx := openTriageIntegration(t)
	st := NewStore(db)
	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)

	// --- event 1: private, done, adopted ------------------------------------
	e1 := insertTestEvent(t, ctx, db, events.KindIMPrivate, "priv-1", now.Add(-time.Hour), nil)

	run, err := st.BeginRun(ctx, e1.ID, e1.Kind, e1.MessageCount, now)
	if err != nil {
		t.Fatalf("BeginRun: %v", err)
	}
	if !strings.HasPrefix(run.ID, "triage:") || run.State != StateRunning || !run.Current || run.Decision != DecisionOpen {
		t.Fatalf("new run = %+v", run)
	}
	if _, err := st.BeginRun(ctx, e1.ID, e1.Kind, e1.MessageCount, now.Add(time.Second)); !errors.Is(err, ErrRunning) {
		t.Fatalf("second BeginRun while running = %v, want ErrRunning", err)
	}

	evidence := []Evidence{{
		Type: EvidenceCMDB, RefID: "ci:db_prod", Title: "prod mysql",
		Value: "address=10.0.0.8:3306", Version: "2027-01-01T03:00:00Z", Note: "主库地址",
	}}
	g := Generation{
		Category: "数据库连接地址", CategoryDef: "问某个环境数据库的地址或端口",
		Evidence: []GenerationEvidence{{Type: EvidenceCMDB, RefID: "ci:db_prod", Note: "主库地址"}},
		Draft:    "生产库地址是 10.0.0.8:3306。", Verdict: VerdictYes,
	}
	metrics := ComputeMetrics(nil, e1.OccurredAt, evidence)
	checks := EvaluateChecks(g, evidence, nil, metrics)
	res := Result{
		Category: g.Category, CategoryDef: g.CategoryDef, Evidence: evidence, Draft: g.Draft,
		Metrics: metrics, Checks: checks, Verdict: FinalVerdict(checks, g.Verdict), AIVerdict: g.Verdict,
		SendState: InitialSendState(e1.Kind),
	}
	done, err := st.FinishRun(ctx, run.ID, res, now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("FinishRun: %v", err)
	}
	if done.State != StateDone || done.Verdict != VerdictYes || done.AIVerdict != VerdictYes || done.SendState != SendNotSent {
		t.Fatalf("done = %+v", done)
	}

	cur, err := st.Current(ctx, e1.ID)
	if err != nil || cur == nil {
		t.Fatalf("Current: %v %v", cur, err)
	}
	if len(cur.Evidence) != 1 || cur.Evidence[0].Value != "address=10.0.0.8:3306" || cur.Evidence[0].Note != "主库地址" ||
		cur.Evidence[0].Version != "2027-01-01T03:00:00Z" || cur.Evidence[0].Title != "prod mysql" {
		t.Errorf("evidence roundtrip = %+v", cur.Evidence)
	}
	if len(cur.Checks) != 5 || !cur.Checks[0].Pass || cur.Checks[3].Detail != "首次" {
		t.Errorf("checks roundtrip = %+v", cur.Checks)
	}
	if cur.Metrics.SourceCompare != CompareFirst || cur.Metrics.ConsecutiveDays != 1 {
		t.Errorf("metrics roundtrip = %+v", cur.Metrics)
	}
	if cur.Category != "数据库连接地址" || cur.Draft != "生产库地址是 10.0.0.8:3306。" || cur.FinishedAt == nil {
		t.Errorf("fields roundtrip = %+v", cur)
	}

	adopted, err := st.Decide(ctx, triEvent(t, ctx, st, e1.ID), *cur, DecisionInput{Decision: DecisionAdopted}, now.Add(3*time.Second))
	if err != nil {
		t.Fatalf("Decide adopted: %v", err)
	}
	if adopted.Decision != DecisionAdopted || adopted.DecidedAt == nil {
		t.Fatalf("adopted = %+v", adopted)
	}
	cases, err := st.CasesSameCategory(ctx, "数据库连接地址", e1.OccurredAt.Add(time.Hour), "")
	if err != nil || len(cases) != 1 {
		t.Fatalf("cases = %v %v", cases, err)
	}
	c1 := cases[0]
	if c1.EventID != e1.ID || c1.Decision != DecisionAdopted || c1.Answer != g.Draft || c1.Verdict != VerdictYes ||
		c1.AIVerdict != VerdictYes || len(c1.EvidenceSnapshot) != 1 || c1.EvidenceSnapshot[0].Value != "address=10.0.0.8:3306" ||
		c1.EvidenceSnapshot[0].CapturedAt.IsZero() || c1.MetricsSnapshot.SourceCompare != CompareFirst ||
		!c1.EventOccurredAt.Equal(e1.OccurredAt) || c1.ClosedAt.IsZero() || len(c1.Checks) != 5 {
		t.Errorf("case roundtrip = %+v", c1)
	}

	// Closed: deciding again, or rerunning, is refused.
	if _, err := st.Decide(ctx, triEvent(t, ctx, st, e1.ID), *cur, DecisionInput{Decision: DecisionAdopted}, now); !errors.Is(err, ErrClosed) {
		t.Errorf("Decide after closed = %v, want ErrClosed", err)
	}
	if _, err := st.BeginRun(ctx, e1.ID, e1.Kind, e1.MessageCount, now); !errors.Is(err, ErrClosed) {
		t.Errorf("BeginRun after closed = %v, want ErrClosed", err)
	}
	// A stale triage id (decision computed against an older run) is refused with ErrChanged.
	e2pre := insertTestEvent(t, ctx, db, events.KindMail, "mail-pre", now, nil)
	r2pre, err := st.BeginRun(ctx, e2pre.ID, e2pre.Kind, e2pre.MessageCount, now)
	if err != nil {
		t.Fatalf("BeginRun e2pre: %v", err)
	}
	cur2pre, err := st.FinishRun(ctx, r2pre.ID, Result{Category: "别的", CategoryDef: "d", Draft: "答", Verdict: VerdictNo, AIVerdict: VerdictNo, SendState: SendNotApplicable}, now)
	if err != nil {
		t.Fatalf("FinishRun e2pre: %v", err)
	}
	stale := cur2pre
	stale.ID = "triage:stale_run"
	if _, err := st.Decide(ctx, triEvent(t, ctx, st, e2pre.ID), stale, DecisionInput{Decision: DecisionAdopted}, now); !errors.Is(err, ErrChanged) {
		t.Errorf("stale decide = %v, want ErrChanged", err)
	}

	// --- event 2: mail, next day, same category → metrics update + corrected
	e2 := insertTestEvent(t, ctx, db, events.KindMail, "mail-1", now.Add(24*time.Hour), nil)
	run2, err := st.BeginRun(ctx, e2.ID, e2.Kind, e2.MessageCount, now.Add(24*time.Hour))
	if err != nil {
		t.Fatalf("BeginRun e2: %v", err)
	}
	metrics2 := ComputeMetrics(cases, e2.OccurredAt, evidence)
	if metrics2.SameTotal != 1 || metrics2.Same7d != 1 || metrics2.Same30d != 1 || metrics2.ConsecutiveDays != 2 {
		t.Fatalf("metrics2 = %+v", metrics2)
	}
	if metrics2.LastCase == nil || metrics2.LastCase.Answer != g.Draft || metrics2.LastCase.Decision != DecisionAdopted {
		t.Fatalf("metrics2 last case = %+v", metrics2.LastCase)
	}
	if metrics2.SourceCompare != CompareUnchanged {
		t.Fatalf("metrics2 compare = %q, want unchanged", metrics2.SourceCompare)
	}
	checks2 := EvaluateChecks(g, evidence, nil, metrics2)
	res2 := Result{
		Category: g.Category, CategoryDef: g.CategoryDef, Evidence: evidence, Draft: g.Draft,
		Metrics: metrics2, Checks: checks2, Verdict: FinalVerdict(checks2, g.Verdict), AIVerdict: g.Verdict,
		SendState: InitialSendState(e2.Kind),
	}
	if res2.SendState != SendNotApplicable {
		t.Errorf("mail send state = %q, want not_applicable", res2.SendState)
	}
	done2, err := st.FinishRun(ctx, run2.ID, res2, now.Add(24*time.Hour+time.Second))
	if err != nil {
		t.Fatalf("FinishRun e2: %v", err)
	}
	corrected, err := st.Decide(ctx, triEvent(t, ctx, st, e2.ID), done2, DecisionInput{
		Decision: DecisionCorrected, Draft: ptr("纠正后的答复"), Verdict: ptr(VerdictUnknown),
	}, now.Add(24*time.Hour+2*time.Second))
	if err != nil {
		t.Fatalf("Decide corrected: %v", err)
	}
	if corrected.Decision != DecisionCorrected || corrected.Draft != "纠正后的答复" || corrected.Verdict != VerdictUnknown || corrected.AIVerdict != VerdictYes {
		t.Errorf("corrected = %+v", corrected)
	}
	if len(corrected.Corrections) != 2 {
		t.Fatalf("corrections = %+v, want draft + verdict", corrected.Corrections)
	}
	for _, c := range corrected.Corrections {
		switch c.Field {
		case "draft":
			if c.Before != g.Draft || c.After != "纠正后的答复" {
				t.Errorf("draft correction = %+v", c)
			}
		case "verdict":
			if c.Before != VerdictYes || c.After != VerdictUnknown {
				t.Errorf("verdict correction = %+v", c)
			}
		default:
			t.Errorf("unexpected correction %+v", c)
		}
	}
	cases, _ = st.CasesSameCategory(ctx, "数据库连接地址", e2.OccurredAt.Add(time.Hour), "")
	if len(cases) != 2 || cases[1].Decision != DecisionCorrected || cases[1].Answer != "纠正后的答复" || cases[1].Verdict != VerdictUnknown || cases[1].AIVerdict != VerdictYes {
		t.Errorf("second case = %+v", cases)
	}

	// --- event 3: OA approval, ignored → no case row ------------------------
	e3 := insertTestEvent(t, ctx, db, events.KindOAApproval, "oa-1", now.Add(48*time.Hour), func(ev *events.Event) {
		ev.OAState = events.OAStatePending
	})
	run3, err := st.BeginRun(ctx, e3.ID, e3.Kind, e3.MessageCount, now.Add(48*time.Hour))
	if err != nil {
		t.Fatalf("BeginRun e3: %v", err)
	}
	if _, err := st.FinishRun(ctx, run3.ID, Result{
		Category: "数据库连接地址", CategoryDef: "d", Draft: "建议同意：依据里已给出地址。",
		Metrics: ComputeMetrics(cases, e3.OccurredAt, nil), Checks: []Check{{Code: CheckC1, Pass: true}},
		Verdict: VerdictNo, AIVerdict: VerdictNo, SendState: InitialSendState(e3.Kind),
	}, now.Add(48*time.Hour+time.Second)); err != nil {
		t.Fatalf("FinishRun e3: %v", err)
	}
	cur3, _ := st.Current(ctx, e3.ID)
	if cur3.SendState != SendNotApplicable {
		t.Errorf("oa send state = %q, want not_applicable", cur3.SendState)
	}
	ignored, err := st.Decide(ctx, triEvent(t, ctx, st, e3.ID), *cur3, DecisionInput{Decision: DecisionIgnored}, now.Add(48*time.Hour+2*time.Second))
	if err != nil {
		t.Fatalf("Decide ignored: %v", err)
	}
	if ignored.Decision != DecisionIgnored {
		t.Errorf("ignored = %+v", ignored)
	}
	cases, _ = st.CasesSameCategory(ctx, "数据库连接地址", e3.OccurredAt.Add(time.Hour), e3.ID)
	if len(cases) != 2 {
		t.Errorf("ignored must not write a case, cases = %d, want 2", len(cases))
	}

	// --- rerun replaces the current triage, old row kept with current=false --
	e4 := insertTestEvent(t, ctx, db, events.KindIMGroupAt, "grp-1", now.Add(72*time.Hour), nil)
	run4, err := st.BeginRun(ctx, e4.ID, e4.Kind, e4.MessageCount, now.Add(72*time.Hour))
	if err != nil {
		t.Fatalf("BeginRun e4: %v", err)
	}
	if _, err := st.FinishRun(ctx, run4.ID, Result{Category: "旧归类", CategoryDef: "d", Draft: "旧草稿", Verdict: VerdictNo, AIVerdict: VerdictNo, SendState: SendNotSent}, now.Add(72*time.Hour+time.Second)); err != nil {
		t.Fatalf("FinishRun e4: %v", err)
	}
	run4b, err := st.BeginRun(ctx, e4.ID, e4.Kind, e4.MessageCount, now.Add(72*time.Hour+2*time.Second))
	if err != nil {
		t.Fatalf("rerun BeginRun: %v", err)
	}
	if run4b.ID == run4.ID {
		t.Fatalf("rerun reused the old record")
	}
	cur4, _ := st.Current(ctx, e4.ID)
	if cur4 == nil || cur4.ID != run4b.ID || cur4.State != StateRunning {
		t.Errorf("current after rerun = %+v, want new running row", cur4)
	}
	rows, err := store.QueryMany[triageRow](ctx, db, `SELECT id, current, state FROM triage WHERE event_id = $id;`, map[string]any{"id": e4.ID})
	if err != nil || len(rows) != 2 {
		t.Fatalf("rerun rows = %d %v, want 2 (old kept)", len(rows), err)
	}

	// --- startup reset: running → failed (retryable) ------------------------
	n, err := st.ResetRunning(ctx, now.Add(73*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("ResetRunning = %d %v, want 1", n, err)
	}
	cur4, _ = st.Current(ctx, e4.ID)
	if cur4.State != StateFailed || !strings.Contains(cur4.Error, "gateway 重启中断") || cur4.FinishedAt == nil {
		t.Errorf("after reset = %+v", cur4)
	}
	// Retry after failure: BeginRun is allowed again.
	if _, err := st.BeginRun(ctx, e4.ID, e4.Kind, e4.MessageCount, now.Add(73*time.Hour+time.Second)); err != nil {
		t.Errorf("BeginRun after failed = %v, want allowed (retry)", err)
	}
	// Deciding a failed triage is refused.
	// (the row just created is running; start a fresh failed one on a new event)
	e5 := insertTestEvent(t, ctx, db, events.KindIMPrivate, "priv-5", now.Add(96*time.Hour), nil)
	run5, _ := st.BeginRun(ctx, e5.ID, e5.Kind, e5.MessageCount, now.Add(96*time.Hour))
	if err := st.FailRun(ctx, run5.ID, "模型超时", now.Add(96*time.Hour+time.Second)); err != nil {
		t.Fatalf("FailRun: %v", err)
	}
	cur5, _ := st.Current(ctx, e5.ID)
	if cur5.State != StateFailed || cur5.Error != "模型超时" {
		t.Fatalf("failed row = %+v", cur5)
	}
	if _, err := st.Decide(ctx, triEvent(t, ctx, st, e5.ID), *cur5, DecisionInput{Decision: DecisionAdopted}, now); !errors.Is(err, ErrFailed) {
		t.Errorf("Decide failed triage = %v, want ErrFailed", err)
	}
}

// --- fakes for the service flow ---------------------------------------------

type fakeMemory struct{ items []core.Item }

func (f fakeMemory) Recall(ctx context.Context, q core.Query) ([]core.Item, error) {
	return f.items, nil
}

type fakeCMDB struct {
	hits []cmdb.CISummary
	cis  map[string]cmdb.CI
}

func (f fakeCMDB) Search(ctx context.Context, flt cmdb.Filter) ([]cmdb.CISummary, bool, error) {
	return f.hits, false, nil
}
func (f fakeCMDB) GetCI(ctx context.Context, key string) (cmdb.CI, error) {
	ci, ok := f.cis[key]
	if !ok {
		return cmdb.CI{}, errors.New("not found")
	}
	return ci, nil
}

type fakeKB struct{ hits []core.DocHit }

func (f fakeKB) SearchDocsLimit(ctx context.Context, query string, limit int) ([]core.DocHit, error) {
	return f.hits, nil
}

type fakeCompleter struct {
	replies []llm.Reply
	errs    []error
	calls   int
	lastReq llm.Request
}

func (f *fakeCompleter) Complete(ctx context.Context, req llm.Request) (llm.Reply, error) {
	f.lastReq = req
	i := f.calls
	f.calls++
	if i < len(f.errs) && f.errs[i] != nil {
		return llm.Reply{}, f.errs[i]
	}
	if i < len(f.replies) {
		return f.replies[i], nil
	}
	if len(f.replies) > 0 {
		return f.replies[len(f.replies)-1], nil
	}
	return llm.Reply{}, errors.New("no reply scripted")
}

type fakeSender struct {
	texts   []string
	events  []Event
	failErr error
}

func (f *fakeSender) Send(ctx context.Context, ev Event, text string) error {
	if f.failErr != nil {
		return f.failErr
	}
	f.events = append(f.events, ev)
	f.texts = append(f.texts, text)
	return nil
}

func newTestService(st *Store, client llm.Completer, src Sources, sender Sender, now time.Time) *Service {
	return NewService(Options{
		Store: st, Client: client, Sources: src, Sender: sender, Enabled: true,
		Quiet: 30 * time.Millisecond,
		Now:   func() time.Time { return now }, Logf: func(string, ...any) {}, Workers: 1, QueueSize: 4,
	})
}

// waitJob waits for the queue to receive a job (IM segments only enqueue after
// the quiet period, so OnEvent is asynchronous for them).
func waitJob(t *testing.T, svc *Service) job {
	t.Helper()
	select {
	case j := <-svc.queue:
		return j
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for a triage job")
		return job{}
	}
}

func TestServiceFlowIntegration(t *testing.T) {
	db, ctx := openTriageIntegration(t)
	st := NewStore(db)
	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)

	src := Sources{
		Memory: fakeMemory{items: []core.Item{{ID: "memory:m1", Scope: "person", Type: "fact", Content: "生产库地址 10.0.0.8:3306（主库）"}}},
		CMDB: fakeCMDB{
			hits: []cmdb.CISummary{{Key: "ci:db_prod", Type: "database", Name: "prod mysql", UpdatedAt: time.Date(2027, 1, 1, 3, 0, 0, 0, time.UTC)}},
			cis: map[string]cmdb.CI{"ci:db_prod": {
				Key: "ci:db_prod", Type: "database", Name: "prod mysql",
				Attrs: map[string]any{"address": "10.0.0.8:3306"}, UpdatedAt: time.Date(2027, 1, 1, 3, 0, 0, 0, time.UTC),
			}},
		},
		KB: fakeKB{hits: []core.DocHit{{ID: "doc:1", Title: "数据库手册", Content: "生产库只读账号申请走 CMDB 流程。"}}},
	}
	good := `{"category":"数据库连接地址","category_def":"问某个环境数据库的地址或端口","evidence":[{"type":"cmdb","ref_id":"ci:db_prod","note":"主库地址"},{"type":"memory","ref_id":"memory:m1","note":"记忆里有同样地址"}],"draft":"生产库地址是 10.0.0.8:3306。","verdict":"yes"}`
	client := &fakeCompleter{
		replies: []llm.Reply{{Text: good}, {Text: good}, {Text: "不是 JSON"}, {Text: good}},
		errs:    []error{nil, nil, nil, nil},
	}
	sender := &fakeSender{}
	svc := newTestService(st, client, src, sender, now)

	// out-of-scope kind is not queued
	svc.OnEvent("event_item:nope", events.KindIMGroup)
	if len(svc.queue) != 0 {
		t.Fatalf("im_group must not be queued, queue len = %d", len(svc.queue))
	}

	// --- auto triage: event lands → OnEvent → quiet timer → runJob -----------
	e1 := insertTestEvent(t, ctx, db, events.KindIMPrivate, "priv-a", now.Add(-time.Minute), nil)
	svc.OnEvent(e1.ID, e1.Kind)
	if len(svc.queue) != 0 {
		t.Fatalf("IM segment must wait for the quiet period before queueing")
	}
	svc.runJob(ctx, waitJob(t, svc))

	cur, err := st.Current(ctx, e1.ID)
	if err != nil || cur == nil {
		t.Fatalf("Current after auto triage: %v %v", cur, err)
	}
	if cur.State != StateDone {
		t.Fatalf("state = %q (%s), want done", cur.State, cur.Error)
	}
	if cur.Category != "数据库连接地址" || cur.Verdict != VerdictYes || cur.AIVerdict != VerdictYes || cur.SendState != SendNotSent {
		t.Errorf("triage = %+v", cur)
	}
	if len(cur.Evidence) != 2 {
		t.Fatalf("evidence = %+v, want 2", cur.Evidence)
	}
	// Values come from the store, never from the model reply.
	if cur.Evidence[0].Type != EvidenceCMDB || cur.Evidence[0].Value != "address=10.0.0.8:3306" ||
		cur.Evidence[0].Version != "2027-01-01T03:00:00Z" || cur.Evidence[0].Title != "prod mysql" {
		t.Errorf("cmdb evidence = %+v", cur.Evidence[0])
	}
	if cur.Evidence[1].Type != EvidenceMemory || cur.Evidence[1].Value == "" || !strings.HasPrefix(cur.Evidence[1].Version, "sha256:") {
		t.Errorf("memory evidence = %+v", cur.Evidence[1])
	}
	if !ChecksPass(cur.Checks) {
		t.Errorf("checks = %+v, want all pass", cur.Checks)
	}
	if cur.Metrics.SameTotal != 0 || cur.Metrics.ConsecutiveDays != 1 || cur.Metrics.SourceCompare != CompareFirst {
		t.Errorf("metrics = %+v", cur.Metrics)
	}
	// The prompt carried the event and the candidates.
	if !strings.Contains(client.lastReq.Messages[1].Content, "ref_id=ci:db_prod") {
		t.Errorf("prompt missing candidate")
	}

	// --- a second auto event for the same event id must not replace it ------
	svc.runJob(ctx, job{eventID: e1.ID})
	if cur2, _ := st.Current(ctx, e1.ID); cur2.ID != cur.ID {
		t.Errorf("auto triage replaced an existing triage")
	}

	// --- decide adopted → send ------------------------------------------------
	if _, err := svc.Decide(ctx, e1.ID, DecisionInput{Decision: DecisionAdopted}); err != nil {
		t.Fatalf("Decide adopted: %v", err)
	}
	sent, err := svc.Send(ctx, e1.ID)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if sent.SendState != SendSent || sent.SentAt == nil {
		t.Fatalf("sent = %+v", sent)
	}
	if len(sender.texts) != 1 || sender.texts[0] != "生产库地址是 10.0.0.8:3306。" {
		t.Errorf("sender texts = %v", sender.texts)
	}
	if sender.events[0].ID != e1.ID || sender.events[0].SenderID != "open-u1" {
		t.Errorf("send target must come from the event: %+v", sender.events[0])
	}
	// Sending twice is refused; nothing more goes out.
	if _, err := svc.Send(ctx, e1.ID); !errors.Is(err, ErrSendState) {
		t.Errorf("second Send = %v, want ErrSendState", err)
	}
	if len(sender.texts) != 1 {
		t.Errorf("second send delivered a message")
	}

	// --- not sendable (mail) --------------------------------------------------
	eMail := insertTestEvent(t, ctx, db, events.KindMail, "mail-b", now, func(ev *events.Event) { ev.Title = "周报" })
	run, err := st.BeginRun(ctx, eMail.ID, eMail.Kind, eMail.MessageCount, now)
	if err != nil {
		t.Fatalf("BeginRun mail: %v", err)
	}
	if _, err := st.FinishRun(ctx, run.ID, Result{Category: "周报", CategoryDef: "d", Draft: "草稿", Verdict: VerdictNo, AIVerdict: VerdictNo, SendState: SendNotApplicable}, now); err != nil {
		t.Fatalf("FinishRun mail: %v", err)
	}
	if _, err := svc.Decide(ctx, eMail.ID, DecisionInput{Decision: DecisionAdopted}); err != nil {
		t.Fatalf("Decide mail: %v", err)
	}
	if _, err := svc.Send(ctx, eMail.ID); !errors.Is(err, ErrNotSendable) {
		t.Errorf("Send mail = %v, want ErrNotSendable", err)
	}

	// --- send failure → failed + retry -----------------------------------------
	e2 := insertTestEvent(t, ctx, db, events.KindIMGroupAt, "grp-a", now.Add(time.Minute), nil)
	svc.OnEvent(e2.ID, e2.Kind)
	svc.runJob(ctx, waitJob(t, svc))
	if _, err := svc.Decide(ctx, e2.ID, DecisionInput{Decision: DecisionAdopted}); err != nil {
		t.Fatalf("Decide e2: %v", err)
	}
	sender.failErr = errors.New("dws 发送失败: exit status 4")
	failed, err := svc.Send(ctx, e2.ID)
	if err != nil {
		t.Fatalf("Send failure should return the item, got err %v", err)
	}
	if failed.SendState != SendFailed || !strings.Contains(failed.SendError, "dws 发送失败") || failed.SentAt != nil {
		t.Errorf("failed send = %+v", failed)
	}
	sender.failErr = nil
	retried, err := svc.Send(ctx, e2.ID)
	if err != nil || retried.SendState != SendSent || retried.SendError != "" {
		t.Errorf("retry send = %+v %v", retried, err)
	}

	// --- failed generation → retry (rerun) → done -------------------------------
	e3 := insertTestEvent(t, ctx, db, events.KindIMPrivate, "priv-f", now.Add(2*time.Minute), nil)
	svc.OnEvent(e3.ID, e3.Kind)
	svc.runJob(ctx, waitJob(t, svc)) // client call #2 returns "不是 JSON"
	cur3, _ := st.Current(ctx, e3.ID)
	if cur3 == nil || cur3.State != StateFailed || !strings.Contains(cur3.Error, "模型输出不合规") {
		t.Fatalf("failed generation = %+v", cur3)
	}
	// A failed triage cannot be decided; rerun is allowed and returns running.
	if _, err := svc.Decide(ctx, e3.ID, DecisionInput{Decision: DecisionAdopted}); !errors.Is(err, ErrFailed) {
		t.Errorf("Decide failed = %v, want ErrFailed", err)
	}
	rerun, err := svc.Rerun(ctx, e3.ID)
	if err != nil {
		t.Fatalf("Rerun: %v", err)
	}
	if rerun.State != StateRunning || !rerun.Current {
		t.Fatalf("rerun = %+v, want running current", rerun)
	}
	svc.runJob(ctx, <-svc.queue) // client call #3 succeeds
	cur3, _ = st.Current(ctx, e3.ID)
	if cur3.State != StateDone || cur3.ID != rerun.ID || cur3.Verdict != VerdictYes {
		t.Fatalf("after rerun = %+v", cur3)
	}
	// Rerun after closing is refused.
	if _, err := svc.Decide(ctx, e3.ID, DecisionInput{Decision: DecisionAdopted}); err != nil {
		t.Fatalf("Decide e3: %v", err)
	}
	if _, err := svc.Rerun(ctx, e3.ID); !errors.Is(err, ErrClosed) {
		t.Errorf("Rerun closed = %v, want ErrClosed", err)
	}

	// --- out-of-scope rerun refused ---------------------------------------------
	eGroup := insertTestEvent(t, ctx, db, events.KindIMGroup, "grp-plain", now.Add(3*time.Minute), nil)
	if _, err := svc.Rerun(ctx, eGroup.ID); !errors.Is(err, ErrNotInScope) {
		t.Errorf("Rerun im_group = %v, want ErrNotInScope", err)
	}
	if _, err := svc.Get(ctx, "event_item:missing"); !errors.Is(err, ErrEventNotFound) {
		t.Errorf("Get missing = %v, want ErrEventNotFound", err)
	}
}

func TestServiceModelErrorIntegration(t *testing.T) {
	db, ctx := openTriageIntegration(t)
	st := NewStore(db)
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	client := &fakeCompleter{errs: []error{errors.New("connection refused")}}
	svc := newTestService(st, client, Sources{}, &fakeSender{}, now)

	e := insertTestEvent(t, ctx, db, events.KindIMPrivate, "priv-err", now, nil)
	svc.runJob(ctx, job{eventID: e.ID})
	cur, _ := st.Current(ctx, e.ID)
	if cur == nil || cur.State != StateFailed || !strings.Contains(cur.Error, "模型请求失败") {
		t.Fatalf("model error triage = %+v", cur)
	}
}

func TestServiceNoModelScriptedEventStillQueuedIntegration(t *testing.T) {
	// Event with no candidates and a "no evidence" answer: C5 passes for "no",
	// C3 passes when the draft names no concrete value.
	db, ctx := openTriageIntegration(t)
	st := NewStore(db)
	now := time.Date(2027, 1, 3, 10, 0, 0, 0, time.UTC)
	client := &fakeCompleter{replies: []llm.Reply{{Text: `{"category":"其他","category_def":"其它问题","evidence":[],"draft":"目前没有找到可靠依据。","verdict":"no"}`}}}
	svc := newTestService(st, client, Sources{}, &fakeSender{}, now)

	e := insertTestEvent(t, ctx, db, events.KindMail, "mail-empty", now, nil)
	svc.runJob(ctx, job{eventID: e.ID})
	cur, _ := st.Current(ctx, e.ID)
	if cur == nil || cur.State != StateDone {
		t.Fatalf("triage = %+v", cur)
	}
	if cur.Verdict != VerdictNo || cur.AIVerdict != VerdictNo || !ChecksPass(cur.Checks) {
		t.Errorf("no-evidence triage = verdict %q checks %+v", cur.Verdict, cur.Checks)
	}
	if len(cur.Evidence) != 0 {
		t.Errorf("evidence = %+v, want empty", cur.Evidence)
	}
}

var _ = time.Now
