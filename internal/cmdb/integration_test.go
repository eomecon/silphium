package cmdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	root "github.com/eomecon/silphium"
	"github.com/eomecon/silphium/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

const cmdbTestNamespace = "silphium_cmdb_test"

type fakeTargets struct {
	mu      sync.Mutex
	targets []TargetInfo
	err     error
	calls   int
}

func (f *fakeTargets) ListTargets(context.Context) ([]TargetInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return append([]TargetInfo(nil), f.targets...), nil
}

func (f *fakeTargets) set(ts ...TargetInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.targets = ts
}

type fakeDocs struct {
	infos map[string]DocInfo
	asked [][]string
}

func (f *fakeDocs) DocTitles(_ context.Context, ids []string) (map[string]DocInfo, error) {
	f.asked = append(f.asked, append([]string(nil), ids...))
	out := map[string]DocInfo{}
	for _, id := range ids {
		if info, ok := f.infos[id]; ok {
			out[id] = info
		}
	}
	return out, nil
}

type testClock struct {
	t time.Time
}

func (c *testClock) now() time.Time {
	c.t = c.t.Add(time.Millisecond)
	return c.t
}

type cmdbTestEnv struct {
	ctx     context.Context
	db      *store.Store
	store   *Store
	svc     *Service
	targets *fakeTargets
	docs    *fakeDocs
	clock   *testClock
}

func envOrTest(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// applyTestSQL runs one migration statement by statement, skipping USE lines
// so the test namespace stays selected.
func applyTestSQL(ctx context.Context, db *store.Store, src string) error {
	for i, stmt := range store.SplitStatements(src) {
		upper := strings.ToUpper(strings.TrimSpace(stmt))
		if strings.HasPrefix(upper, "USE ") {
			continue
		}
		qs := []surrealdb.QueryStmt{{SQL: stmt}}
		if err := store.QueryRaw(ctx, db, &qs); err != nil {
			return fmt.Errorf("第 %d 条语句失败: %w", i+1, err)
		}
		if len(qs) == 0 {
			continue
		}
		if qs[0].Result.Status != "OK" {
			var msg any
			_ = qs[0].GetResult(&msg)
			return fmt.Errorf("第 %d 条语句状态 %s: %v", i+1, qs[0].Result.Status, msg)
		}
	}
	return nil
}

func wipeCMDBTestTables(ctx context.Context, db *store.Store) error {
	for _, table := range []string{"cmdb_event", "cmdb_link", "cmdb_rel", "cmdb_secret", "cmdb_ci"} {
		qs := []surrealdb.QueryStmt{{SQL: "DELETE " + table + ";"}}
		if err := store.QueryRaw(ctx, db, &qs); err != nil {
			return fmt.Errorf("清理 %s: %w", table, err)
		}
	}
	return nil
}

func openCMDBIntegration(t *testing.T) *cmdbTestEnv {
	t.Helper()
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过 cmdb 集成测试（需要真库）")
	}
	ctx := context.Background()
	db, err := store.Open(ctx, store.Config{
		Endpoint:  endpoint,
		Username:  envOrTest("SILPHIUM_TEST_USER", "root"),
		Password:  envOrTest("SILPHIUM_TEST_PASS", "root"),
		Namespace: cmdbTestNamespace,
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
		if err := applyTestSQL(ctx, db, m.SQL); err != nil {
			t.Fatalf("应用迁移 %s 失败: %v", m.Name, err)
		}
	}
	// T1: the cmdb migration must be idempotent (apply a second time).
	for _, m := range migrations {
		if strings.Contains(m.Name, "0031_cmdb") || strings.Contains(m.Name, "0032_cmdb_secret") {
			for pass := 2; pass <= 3; pass++ {
				if err := applyTestSQL(ctx, db, m.SQL); err != nil {
					t.Fatalf("第 %d 遍应用 %s 失败: %v", pass, m.Name, err)
				}
			}
		}
	}
	if err := wipeCMDBTestTables(ctx, db); err != nil {
		t.Fatalf("清理 cmdb 测试表失败: %v", err)
	}
	t.Cleanup(func() {
		if err := wipeCMDBTestTables(context.Background(), db); err != nil {
			t.Logf("清理 cmdb 测试表失败: %v", err)
		}
	})

	targets := &fakeTargets{}
	docs := &fakeDocs{infos: map[string]DocInfo{}}
	clock := &testClock{t: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}
	st := NewStore(db)
	svc := NewService(st, Options{Targets: targets, Docs: docs, SecretKey: testMasterKey(), Now: clock.now})
	return &cmdbTestEnv{ctx: ctx, db: db, store: st, svc: svc, targets: targets, docs: docs, clock: clock}
}

// execRaw runs one raw statement and returns the raw result value.
func execRaw(env *cmdbTestEnv, sql string, vars map[string]any) (any, error) {
	qs := []surrealdb.QueryStmt{{SQL: sql, Vars: vars}}
	if err := store.QueryRaw(env.ctx, env.db, &qs); err != nil {
		return nil, err
	}
	if len(qs) == 0 {
		return nil, nil
	}
	if qs[0].Result.Status != "OK" {
		var msg any
		_ = qs[0].GetResult(&msg)
		return nil, fmt.Errorf("语句状态 %s: %v", qs[0].Result.Status, msg)
	}
	var out any
	if err := qs[0].GetResult(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// TestSchemaIntegrationConstraints reproduces the design's §3.3 verification
// list in Go against a real SurrealDB.
func TestSchemaIntegrationConstraints(t *testing.T) {
	env := openCMDBIntegration(t)

	// type whitelist is enforced by the schema itself.
	if _, err := execRaw(env, `CREATE cmdb_ci CONTENT { key: 'x:rack', type: 'rack' };`, nil); err == nil {
		t.Fatal("schema should reject type 'rack'")
	}

	// retired CI is accepted; defaults: rev 1, source manual, status active.
	if _, err := execRaw(env, `CREATE cmdb_ci CONTENT { key: 'service:r', type: 'service', status: 'retired' };`, nil); err != nil {
		t.Fatalf("schema should accept retired CI: %v", err)
	}
	got, err := env.store.GetCI(env.ctx, "service:r")
	if err != nil {
		t.Fatalf("GetCI(service:r): %v", err)
	}
	if got.Status != StatusRetired || got.Rev != 1 || got.Source != SourceManual || got.CreatedBy != "" || len(got.Labels) != 0 || len(got.Attrs) != 0 {
		t.Errorf("schema defaults wrong: %+v", got)
	}

	// INSERT IGNORE: the second insert returns [] and does not overwrite.
	first, err := execRaw(env, `INSERT IGNORE INTO cmdb_ci { key: 'host:web-01', type: 'host', name: 'first', project: 'p1' };`, nil)
	if err != nil {
		t.Fatalf("first INSERT IGNORE: %v", err)
	}
	if rows, ok := first.([]any); !ok || len(rows) != 1 {
		t.Errorf("first INSERT IGNORE should return one row, got %#v", first)
	}
	second, err := execRaw(env, `INSERT IGNORE INTO cmdb_ci { key: 'host:web-01', type: 'host', name: 'second', project: 'p2' };`, nil)
	if err != nil {
		t.Fatalf("second INSERT IGNORE: %v", err)
	}
	if rows, ok := second.([]any); !ok || len(rows) != 0 {
		t.Errorf("second INSERT IGNORE should return [], got %#v", second)
	}
	got, err = env.store.GetCI(env.ctx, "host:web-01")
	if err != nil {
		t.Fatalf("GetCI(host:web-01): %v", err)
	}
	if got.Name != "first" || got.Project != "p1" {
		t.Errorf("INSERT IGNORE overwrote the row: name=%q project=%q", got.Name, got.Project)
	}

	// CAS: UPDATE ... WHERE rev = $rev RETURN AFTER succeeds once, then [].
	res, err := execRaw(env, `UPDATE cmdb_ci SET name = 'renamed', rev = rev + 1 WHERE key = 'host:web-01' AND rev = 1 RETURN AFTER;`, nil)
	if err != nil {
		t.Fatalf("CAS update: %v", err)
	}
	if rows, ok := res.([]any); !ok || len(rows) != 1 {
		t.Errorf("first CAS should return one row, got %#v", res)
	}
	res, err = execRaw(env, `UPDATE cmdb_ci SET name = 'stale', rev = rev + 1 WHERE key = 'host:web-01' AND rev = 1 RETURN AFTER;`, nil)
	if err != nil {
		t.Fatalf("stale CAS update: %v", err)
	}
	if rows, ok := res.([]any); !ok || len(rows) != 0 {
		t.Errorf("stale CAS should return [], got %#v", res)
	}

	// Link constraints: doc links may fan out; a non-doc ref binds at most one CI;
	// the same (ci, kind, ref) edge is unique.
	if _, err := env.store.CreateLink(env.ctx, Link{CIKey: "service:r", RefKind: RefDoc, RefKey: "doc:abc", Source: SourceManual}); err != nil {
		t.Fatalf("doc link 1: %v", err)
	}
	if _, err := env.store.CreateLink(env.ctx, Link{CIKey: "host:web-01", RefKind: RefDoc, RefKey: "doc:abc", Source: SourceManual}); err != nil {
		t.Fatalf("doc link 2 (same doc, other CI) should be allowed: %v", err)
	}
	if _, err := env.store.CreateLink(env.ctx, Link{CIKey: "service:r", RefKind: RefAccessTarget, RefKey: "web-01", Source: SourceManual}); err != nil {
		t.Fatalf("access_target link 1: %v", err)
	}
	_, err = env.store.CreateLink(env.ctx, Link{CIKey: "host:web-01", RefKind: RefAccessTarget, RefKey: "web-01", Source: SourceManual})
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "target_already_linked") {
		t.Errorf("second CI on same target: got %v, want target_already_linked conflict", err)
	}
	_, err = env.store.CreateLink(env.ctx, Link{CIKey: "service:r", RefKind: RefAccessTarget, RefKey: "web-01", Source: SourceManual})
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "link_exists") {
		t.Errorf("duplicate link: got %v, want link_exists conflict", err)
	}

	// Event defaults: actor unattributed, detail {}.
	if _, err := execRaw(env, `CREATE cmdb_event CONTENT { ci_key: 'service:r', kind: 'ci_created' };`, nil); err != nil {
		t.Fatalf("event insert: %v", err)
	}
	events, err := env.store.ListEvents(env.ctx, "service:r", 10)
	if err != nil || len(events) != 1 {
		t.Fatalf("ListEvents: %v, %d rows", err, len(events))
	}
	if events[0].Actor != ActorUnattributed || events[0].Detail == nil || len(events[0].Detail) != 0 {
		t.Errorf("event defaults wrong: %+v", events[0])
	}
}

func TestServiceIntegrationCI(t *testing.T) {
	env := openCMDBIntegration(t)
	ctx := env.ctx

	ci, err := env.svc.CreateCI(ctx, "alice", CI{
		Key: "service:payment-api", Type: TypeService, Name: "  Payment API ",
		Project: "pay", Env: "prod", Owner: "team-pay",
		Labels: map[string]string{"tier": "core"}, Attrs: map[string]any{"port": float64(8080)},
		Rev: 99, Status: StatusRetired, Source: SourceDiscovered,
	})
	if err != nil {
		t.Fatalf("CreateCI: %v", err)
	}
	if ci.Name != "Payment API" || ci.Rev != 1 || ci.Status != StatusActive || ci.Source != SourceManual {
		t.Errorf("CreateCI did not normalise: %+v", ci)
	}
	if ci.CreatedBy != "alice" || ci.UpdatedBy != "alice" || ci.CreatedAt.IsZero() {
		t.Errorf("CreateCI attribution/timestamps missing: %+v", ci)
	}

	// duplicate → ErrConflict
	if _, err := env.svc.CreateCI(ctx, "alice", CI{Key: "service:payment-api", Type: TypeService}); !errors.Is(err, ErrConflict) {
		t.Errorf("duplicate CreateCI: got %v, want ErrConflict", err)
	}
	// validation happens before the store
	if _, err := env.svc.CreateCI(ctx, "alice", CI{Key: "service:bad", Type: "rack"}); !errors.Is(err, ErrValidation) {
		t.Errorf("bad type: got %v, want ErrValidation", err)
	}

	events := func(key string) []Event {
		t.Helper()
		ev, err := env.svc.Events(ctx, key, 0)
		if err != nil {
			t.Fatalf("Events(%s): %v", key, err)
		}
		return ev
	}
	if ev := events("service:payment-api"); len(ev) != 1 || ev[0].Kind != EventCICreated || ev[0].Actor != "alice" {
		t.Errorf("after create events = %+v", ev)
	} else if ev[0].Detail["type"] != TypeService || ev[0].Detail["source"] != SourceManual {
		t.Errorf("ci_created detail = %v", ev[0].Detail)
	}

	// UpdateCI: no-op patch returns the same rev and writes no event.
	name := "Payment API"
	same, err := env.svc.UpdateCI(ctx, "bob", "service:payment-api", 1, CIPatch{Name: &name})
	if err != nil {
		t.Fatalf("no-op UpdateCI: %v", err)
	}
	if same.Rev != 1 {
		t.Errorf("no-op update bumped rev to %d", same.Rev)
	}
	if ev := events("service:payment-api"); len(ev) != 1 {
		t.Errorf("no-op update wrote an event: %d events", len(ev))
	}

	// real update bumps rev, replaces labels/attrs wholesale, writes ci_updated.
	owner := "team-payments"
	labels := map[string]string{"tier": "edge"}
	attrs := map[string]any{"port": float64(9090), "tls": true}
	up, err := env.svc.UpdateCI(ctx, "bob", "service:payment-api", 1, CIPatch{Owner: &owner, Labels: &labels, Attrs: &attrs})
	if err != nil {
		t.Fatalf("UpdateCI: %v", err)
	}
	if up.Rev != 2 || up.Owner != "team-payments" || up.Labels["tier"] != "edge" || len(up.Labels) != 1 {
		t.Errorf("updated CI wrong: %+v", up)
	}
	if up.UpdatedBy != "bob" || up.CreatedBy != "alice" {
		t.Errorf("update attribution wrong: %+v", up)
	}
	ev := events("service:payment-api")
	if len(ev) != 2 || ev[0].Kind != EventCIUpdated || ev[0].Actor != "bob" {
		t.Fatalf("after update events = %+v", ev)
	}
	fields, _ := ev[0].Detail["fields"].([]any)
	gotFields := make([]string, 0, len(fields))
	for _, f := range fields {
		gotFields = append(gotFields, fmt.Sprint(f))
	}
	slices.Sort(gotFields)
	if !slices.Equal(gotFields, []string{"attrs", "labels", "owner"}) {
		t.Errorf("ci_updated fields = %v", gotFields)
	}
	if fmt.Sprint(ev[0].Detail["rev"]) != "2" {
		t.Errorf("ci_updated rev = %v (%T)", ev[0].Detail["rev"], ev[0].Detail["rev"])
	}

	// stale rev → rev conflict carrying the current rev, matching ErrConflict too.
	envName := "staging"
	_, err = env.svc.UpdateCI(ctx, "bob", "service:payment-api", 1, CIPatch{Env: &envName})
	if !errors.Is(err, ErrRevConflict) || !errors.Is(err, ErrConflict) {
		t.Errorf("stale update: got %v, want ErrRevConflict/ErrConflict", err)
	}
	if cur := RevConflictCurrent(err); cur != 2 {
		t.Errorf("RevConflictCurrent = %d, want 2", cur)
	}
	// missing key
	if _, err := env.svc.UpdateCI(ctx, "bob", "service:nope", 1, CIPatch{Env: &envName}); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing CI: got %v, want ErrNotFound", err)
	}

	// SetStatus retire → restore; same status is a no-op.
	ret, err := env.svc.SetStatus(ctx, "carol", "service:payment-api", 2, StatusRetired)
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	if ret.Status != StatusRetired || ret.Rev != 3 {
		t.Errorf("retire result: %+v", ret)
	}
	again, err := env.svc.SetStatus(ctx, "carol", "service:payment-api", 3, StatusRetired)
	if err != nil || again.Rev != 3 {
		t.Errorf("retire no-op: rev=%d err=%v", again.Rev, err)
	}
	if _, err := env.svc.SetStatus(ctx, "carol", "service:payment-api", 2, StatusActive); !errors.Is(err, ErrRevConflict) {
		t.Errorf("restore with stale rev: got %v", err)
	}
	res, err := env.svc.SetStatus(ctx, "carol", "service:payment-api", 3, StatusActive)
	if err != nil || res.Status != StatusActive || res.Rev != 4 {
		t.Errorf("restore: %+v err=%v", res, err)
	}
	if _, err := env.svc.SetStatus(ctx, "carol", "service:payment-api", 4, "deleted"); !errors.Is(err, ErrValidation) {
		t.Errorf("bad status: got %v", err)
	}
	ev = events("service:payment-api")
	kinds := []string{}
	for _, e := range ev {
		kinds = append(kinds, e.Kind)
	}
	slices.Sort(kinds)
	want := []string{EventCICreated, EventCIRestored, EventCIRetired, EventCIUpdated}
	if !slices.Equal(kinds, want) {
		t.Errorf("event kinds = %v, want %v", kinds, want)
	}
}

func TestServiceIntegrationCIConcurrentCAS(t *testing.T) {
	env := openCMDBIntegration(t)
	ctx := env.ctx
	if _, err := env.svc.CreateCI(ctx, "alice", CI{Key: "service:race", Type: TypeService}); err != nil {
		t.Fatal(err)
	}
	const workers = 2
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			owner := fmt.Sprintf("owner-%d", i)
			_, errs[i] = env.svc.UpdateCI(ctx, "racer", "service:race", 1, CIPatch{Owner: &owner})
		}(i)
	}
	wg.Wait()
	ok, conflicts := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrRevConflict):
			conflicts++
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 || conflicts != 1 {
		t.Errorf("CAS race: ok=%d conflicts=%d, want 1 and 1", ok, conflicts)
	}
	ci, err := env.svc.GetCI(ctx, "service:race")
	if err != nil {
		t.Fatal(err)
	}
	if ci.Rev != 2 {
		t.Errorf("final rev = %d, want 2", ci.Rev)
	}
	ev, _ := env.svc.Events(ctx, "service:race", 50)
	updated := 0
	for _, e := range ev {
		if e.Kind == EventCIUpdated {
			updated++
		}
	}
	if updated != 1 {
		t.Errorf("ci_updated events = %d, want 1", updated)
	}
}

func TestServiceIntegrationSearch(t *testing.T) {
	env := openCMDBIntegration(t)
	ctx := env.ctx
	mk := func(key, typ, name, project, envName, owner string, labels map[string]string) CI {
		t.Helper()
		ci, err := env.svc.CreateCI(ctx, "alice", CI{Key: key, Type: typ, Name: name, Project: project, Env: envName, Owner: owner, Labels: labels})
		if err != nil {
			t.Fatalf("CreateCI(%s): %v", key, err)
		}
		return ci
	}
	mk("service:payment-api", TypeService, "Payment API", "pay", "prod", "team-pay", map[string]string{"tier": "core"})
	mk("service:ledger", TypeService, "Ledger", "pay", "prod", "team-pay", map[string]string{"tier": "core"})
	mk("host:web-01", TypeHost, "web-01", "pay", "prod", "team-infra", map[string]string{"tier": "edge"})
	mk("db:pay-main", TypeDatabase, "pay-main", "pay", "staging", "team-pay", nil)
	old := mk("service:legacy", TypeService, "Legacy", "pay", "prod", "team-pay", nil)
	if _, err := env.svc.SetStatus(ctx, "alice", "service:legacy", old.Rev, StatusRetired); err != nil {
		t.Fatal(err)
	}

	keys := func(rows []CISummary) []string {
		out := make([]string, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.Key)
		}
		return out
	}

	rows, truncated, err := env.svc.Search(ctx, Filter{})
	if err != nil || truncated {
		t.Fatalf("search all active: %v truncated=%v", err, truncated)
	}
	if got := keys(rows); !slices.Equal(got, []string{"db:pay-main", "host:web-01", "service:ledger", "service:payment-api"}) {
		t.Errorf("active search = %v", got)
	}

	rows, _, _ = env.svc.Search(ctx, Filter{Status: "all", Limit: 100})
	if len(rows) != 5 || !slices.Contains(keys(rows), "service:legacy") {
		t.Errorf("status=all = %v", keys(rows))
	}
	rows, _, _ = env.svc.Search(ctx, Filter{Status: "retired"})
	if got := keys(rows); !slices.Equal(got, []string{"service:legacy"}) {
		t.Errorf("status=retired = %v", got)
	}

	rows, _, _ = env.svc.Search(ctx, Filter{Q: "PAYMENT"})
	if got := keys(rows); !slices.Equal(got, []string{"service:payment-api"}) {
		t.Errorf("q=PAYMENT = %v", got)
	}
	// q matches owner and project too.
	rows, _, _ = env.svc.Search(ctx, Filter{Q: "team-infra"})
	if got := keys(rows); !slices.Equal(got, []string{"host:web-01"}) {
		t.Errorf("q=team-infra = %v", got)
	}
	// exact key hit sorts first even if others sort earlier lexically.
	rows, _, _ = env.svc.Search(ctx, Filter{Q: "service:payment-api", Status: "all", Type: TypeService})
	if len(rows) != 1 || rows[0].Key != "service:payment-api" {
		t.Errorf("q exact = %v", keys(rows))
	}

	rows, _, _ = env.svc.Search(ctx, Filter{Type: TypeService, Env: "prod", LabelKey: "tier", LabelValue: "core"})
	if got := keys(rows); !slices.Equal(got, []string{"service:ledger", "service:payment-api"}) {
		t.Errorf("type+env+label = %v", got)
	}
	rows, _, _ = env.svc.Search(ctx, Filter{Owner: "team-infra"})
	if got := keys(rows); !slices.Equal(got, []string{"host:web-01"}) {
		t.Errorf("owner = %v", got)
	}

	// limit: truncated flag and cap.
	rows, truncated, err = env.svc.Search(ctx, Filter{Limit: 2})
	if err != nil || !truncated || len(rows) != 2 {
		t.Errorf("limit 2: len=%d truncated=%v err=%v", len(rows), truncated, err)
	}
	if b, _ := json.Marshal(rows[0]); strings.Contains(string(b), "attrs") {
		t.Errorf("summary JSON must not carry attrs: %s", b)
	}

	// validation errors
	for _, f := range []Filter{
		{Type: "rack"},
		{Status: "bogus"},
		{LabelKey: "tier"},
		{LabelKey: "Bad Key", LabelValue: "x"},
	} {
		if _, _, err := env.svc.Search(ctx, f); !errors.Is(err, ErrValidation) {
			t.Errorf("filter %+v: got %v, want ErrValidation", f, err)
		}
	}
}

func TestServiceIntegrationRelsAndLinks(t *testing.T) {
	env := openCMDBIntegration(t)
	ctx := env.ctx
	env.targets.set(
		TargetInfo{Key: "web-01", Kind: "ssh", Address: "10.0.0.1", Port: 22, Enabled: true},
		TargetInfo{Key: "pg-main", Kind: "db", Engine: "postgres", Database: "pay", Address: "10.0.0.2", Port: 5432, Enabled: true},
	)
	for _, c := range []CI{
		{Key: "service:payment-api", Type: TypeService},
		{Key: "service:ledger", Type: TypeService},
		{Key: "host:web-01", Type: TypeHost},
		{Key: "db:pay-main", Type: TypeDatabase},
		{Key: "service:old", Type: TypeService},
	} {
		if _, err := env.svc.CreateCI(ctx, "alice", c); err != nil {
			t.Fatalf("CreateCI(%s): %v", c.Key, err)
		}
	}
	old, _ := env.svc.GetCI(ctx, "service:old")
	if _, err := env.svc.SetStatus(ctx, "alice", "service:old", old.Rev, StatusRetired); err != nil {
		t.Fatal(err)
	}

	conf := 0.9
	if _, err := env.svc.AddRel(ctx, "alice", RelInput{From: "service:payment-api", Rel: RelRunsOn, To: "host:web-01", Confidence: &conf}); err != nil {
		t.Fatalf("AddRel: %v", err)
	}
	if _, err := env.svc.AddRel(ctx, "alice", RelInput{From: "service:payment-api", Rel: RelRunsOn, To: "host:web-01"}); !errors.Is(err, ErrConflict) {
		t.Errorf("duplicate rel: got %v", err)
	}
	if _, err := env.svc.AddRel(ctx, "alice", RelInput{From: "service:payment-api", Rel: RelRunsOn, To: "service:payment-api"}); !errors.Is(err, ErrValidation) {
		t.Errorf("self loop: got %v", err)
	}
	if _, err := env.svc.AddRel(ctx, "alice", RelInput{From: "service:payment-api", Rel: RelRunsOn, To: "host:nope"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing endpoint: got %v", err)
	}
	if _, err := env.svc.AddRel(ctx, "alice", RelInput{From: "service:old", Rel: RelDependsOn, To: "service:ledger"}); !errors.Is(err, ErrRetired) {
		t.Errorf("retired endpoint: got %v", err)
	}
	if _, err := env.svc.AddRel(ctx, "alice", RelInput{From: "service:payment-api", Rel: RelDependsOn, To: "service:ledger"}); err != nil {
		t.Fatalf("AddRel 2: %v", err)
	}
	if _, err := env.svc.AddRel(ctx, "alice", RelInput{From: "host:web-01", Rel: RelMemberOf, To: "db:pay-main"}); err != nil {
		t.Fatalf("AddRel 3: %v", err)
	}

	// rel_added is written on both endpoints with other / confidence.
	ev, _ := env.svc.Events(ctx, "host:web-01", 10)
	var runsOn *Event
	for i := range ev {
		if ev[i].Kind == EventRelAdded && ev[i].Detail["rel"] == RelRunsOn {
			runsOn = &ev[i]
		}
	}
	if runsOn == nil {
		t.Fatalf("host:web-01 has no runs_on rel_added event: %+v", ev)
	}
	if runsOn.Detail["other"] != "service:payment-api" || runsOn.Detail["from"] != "service:payment-api" || runsOn.Detail["to"] != "host:web-01" {
		t.Errorf("rel_added detail = %+v", runsOn.Detail)
	}
	if fmt.Sprint(runsOn.Detail["confidence"]) != "0.9" {
		t.Errorf("rel_added confidence = %v (%T)", runsOn.Detail["confidence"], runsOn.Detail["confidence"])
	}

	rels, err := env.svc.ListRels(ctx, "service:payment-api", "", 0)
	if err != nil || len(rels) != 2 {
		t.Fatalf("ListRels(ci): %v len=%d", err, len(rels))
	}
	rels, err = env.svc.ListRels(ctx, "", RelRunsOn, 0)
	if err != nil || len(rels) != 1 {
		t.Fatalf("ListRels(rel=runs_on): %v len=%d", err, len(rels))
	}

	// BFS: depth 1 from payment-api reaches ledger and web-01; depth 2 adds pay-main.
	g1, err := env.svc.Neighbors(ctx, "service:payment-api", NeighborOpts{Depth: 1})
	if err != nil {
		t.Fatalf("Neighbors depth1: %v", err)
	}
	if g1.Root != "service:payment-api" || len(g1.Edges) != 2 || len(g1.Nodes) != 3 || g1.Truncated {
		t.Errorf("depth1 graph: nodes=%d edges=%d truncated=%v", len(g1.Nodes), len(g1.Edges), g1.Truncated)
	}
	var nodeKeys []string
	for _, n := range g1.Nodes {
		nodeKeys = append(nodeKeys, n.Key)
	}
	if !slices.Equal(nodeKeys, []string{"host:web-01", "service:ledger", "service:payment-api"}) {
		t.Errorf("depth1 nodes = %v", nodeKeys)
	}
	g2, err := env.svc.Neighbors(ctx, "service:payment-api", NeighborOpts{Depth: 2})
	if err != nil {
		t.Fatalf("Neighbors depth2: %v", err)
	}
	if len(g2.Edges) != 3 || len(g2.Nodes) != 4 {
		t.Errorf("depth2 graph: nodes=%d edges=%d", len(g2.Nodes), len(g2.Edges))
	}
	// depth is clamped to 2 and 1.
	g9, err := env.svc.Neighbors(ctx, "service:payment-api", NeighborOpts{Depth: 9})
	if err != nil || len(g9.Edges) != 3 {
		t.Errorf("depth clamp: edges=%d err=%v", len(g9.Edges), err)
	}
	gr, err := env.svc.Neighbors(ctx, "service:payment-api", NeighborOpts{Depth: 1, Rel: RelDependsOn})
	if err != nil || len(gr.Edges) != 1 || gr.Edges[0].ToKey != "service:ledger" {
		t.Errorf("rel-filtered neighbours: %+v err=%v", gr.Edges, err)
	}
	if _, err := env.svc.Neighbors(ctx, "service:nope", NeighborOpts{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing root: got %v", err)
	}
	if _, err := env.svc.Neighbors(ctx, "service:payment-api", NeighborOpts{Rel: "bogus"}); !errors.Is(err, ErrValidation) {
		t.Errorf("bad rel: got %v", err)
	}

	// RemoveRel: allowed on a retired endpoint, writes rel_removed on both ends.
	if err := env.svc.RemoveRel(ctx, "bob", "service:payment-api", RelRunsOn, "host:web-01"); err != nil {
		t.Fatalf("RemoveRel: %v", err)
	}
	if err := env.svc.RemoveRel(ctx, "bob", "service:payment-api", RelRunsOn, "host:web-01"); !errors.Is(err, ErrNotFound) {
		t.Errorf("second RemoveRel: got %v", err)
	}
	ev, _ = env.svc.Events(ctx, "host:web-01", 10)
	if ev[0].Kind != EventRelRemoved || ev[0].Actor != "bob" {
		t.Errorf("latest host event = %+v", ev[0])
	}

	// Links.
	if _, err := env.svc.AddLink(ctx, "alice", LinkInput{CIKey: "service:payment-api", RefKind: RefAccessTarget, RefKey: "web-01", Role: "shell"}); err != nil {
		t.Fatalf("AddLink target: %v", err)
	}
	if _, err := env.svc.AddLink(ctx, "alice", LinkInput{CIKey: "service:payment-api", RefKind: RefAccessTarget, RefKey: "web-01"}); !errors.Is(err, ErrConflict) {
		t.Errorf("duplicate link: got %v", err)
	}
	_, err = env.svc.AddLink(ctx, "alice", LinkInput{CIKey: "service:ledger", RefKind: RefAccessTarget, RefKey: "web-01"})
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "target_already_linked") {
		t.Errorf("target bound to another CI: got %v", err)
	}
	if _, err := env.svc.AddLink(ctx, "alice", LinkInput{CIKey: "service:payment-api", RefKind: RefAccessTarget, RefKey: "ghost"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown target: got %v", err)
	}
	if _, err := env.svc.AddLink(ctx, "alice", LinkInput{CIKey: "service:old", RefKind: RefAccessTarget, RefKey: "pg-main"}); !errors.Is(err, ErrRetired) {
		t.Errorf("retired CI link: got %v", err)
	}
	if _, err := env.svc.AddLink(ctx, "alice", LinkInput{CIKey: "service:payment-api", RefKind: RefOpsProfile, RefKey: "p1"}); !errors.Is(err, ErrValidation) {
		t.Errorf("ops_profile in M1: got %v", err)
	}
	// doc links: no existence check against kb (Q5) and many CIs may share a doc.
	if _, err := env.svc.AddLink(ctx, "alice", LinkInput{CIKey: "service:payment-api", RefKind: RefDoc, RefKey: "doc:runbook", Role: "runbook"}); err != nil {
		t.Fatalf("doc link: %v", err)
	}
	if _, err := env.svc.AddLink(ctx, "alice", LinkInput{CIKey: "service:ledger", RefKind: RefDoc, RefKey: "doc:runbook", Role: "runbook"}); err != nil {
		t.Fatalf("shared doc link: %v", err)
	}

	links, err := env.svc.ListLinks(ctx, "", "", "web-01")
	if err != nil || len(links) != 1 || links[0].CIKey != "service:payment-api" {
		t.Errorf("ListLinks(ref): %v %+v", err, links)
	}
	links, err = env.svc.ListLinks(ctx, "service:payment-api", "", "")
	if err != nil || len(links) != 2 {
		t.Errorf("ListLinks(ci): %v len=%d", err, len(links))
	}
	tkeys, err := env.svc.LinkedTargetKeys(ctx, "service:payment-api")
	if err != nil || !slices.Equal(tkeys, []string{"web-01"}) {
		t.Errorf("LinkedTargetKeys = %v err=%v", tkeys, err)
	}
	ev, _ = env.svc.Events(ctx, "service:payment-api", 50)
	if ev[0].Kind != EventLinkAdded || ev[0].Detail["ref_key"] != "doc:runbook" || ev[0].Detail["role"] != "runbook" {
		t.Errorf("latest payment event = %+v", ev[0])
	}

	// RemoveLink then re-link a different CI to the freed target.
	if err := env.svc.RemoveLink(ctx, "bob", "service:payment-api", RefAccessTarget, "web-01"); err != nil {
		t.Fatalf("RemoveLink: %v", err)
	}
	if err := env.svc.RemoveLink(ctx, "bob", "service:payment-api", RefAccessTarget, "web-01"); !errors.Is(err, ErrNotFound) {
		t.Errorf("second RemoveLink: got %v", err)
	}
	if _, err := env.svc.AddLink(ctx, "alice", LinkInput{CIKey: "service:ledger", RefKind: RefAccessTarget, RefKey: "web-01"}); err != nil {
		t.Errorf("re-link after removal: %v", err)
	}

	// Shared credential links (role=credential) coexist with the owner link on
	// one access_target: single_ref is NONE for them, so the single-target
	// index ignores the credential link while non-credential links still clash.
	if _, err := env.svc.AddLink(ctx, "alice", LinkInput{CIKey: "host:web-01", RefKind: RefAccessTarget, RefKey: "web-01", Role: "credential"}); err != nil {
		t.Fatalf("credential link on owned target: %v", err)
	}
	tkeys, err = env.svc.LinkedTargetKeys(ctx, "host:web-01")
	if err != nil || !slices.Equal(tkeys, []string{"web-01"}) {
		t.Errorf("credential LinkedTargetKeys = %v err=%v", tkeys, err)
	}
	_, err = env.svc.AddLink(ctx, "alice", LinkInput{CIKey: "service:payment-api", RefKind: RefAccessTarget, RefKey: "web-01"})
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "target_already_linked") {
		t.Errorf("second owner link beside credential link: got %v", err)
	}
}

func TestServiceIntegrationContext(t *testing.T) {
	env := openCMDBIntegration(t)
	ctx := env.ctx
	env.targets.set(
		TargetInfo{Key: "web-01", Kind: "ssh", Address: "10.0.0.1", Port: 22, Enabled: true},
		TargetInfo{Key: "pg-main", Kind: "db", Engine: "postgres", Database: "pay", Address: "10.0.0.2", Port: 5432, Enabled: true},
		// ghost-target exists while the link is created and disappears before Context,
		// simulating a target removed from access afterwards.
		TargetInfo{Key: "ghost-target", Kind: "ssh", Address: "10.0.0.9", Port: 22, Enabled: true},
	)
	env.docs.infos = map[string]DocInfo{
		"doc:runbook": {Title: "支付服务 Runbook", Scope: "project:pay"},
	}
	for _, c := range []CI{
		{Key: "service:payment-api", Type: TypeService, Owner: "team-pay", Attrs: map[string]any{"secret_hint": "should-not-leak"}},
		{Key: "host:web-01", Type: TypeHost},
	} {
		if _, err := env.svc.CreateCI(ctx, "alice", c); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := env.svc.AddRel(ctx, "alice", RelInput{From: "service:payment-api", Rel: RelRunsOn, To: "host:web-01"}); err != nil {
		t.Fatal(err)
	}
	for _, in := range []LinkInput{
		{CIKey: "service:payment-api", RefKind: RefAccessTarget, RefKey: "web-01", Role: "shell"},
		{CIKey: "service:payment-api", RefKind: RefAccessTarget, RefKey: "ghost-target"},
		{CIKey: "service:payment-api", RefKind: RefDoc, RefKey: "doc:runbook", Role: "runbook"},
		{CIKey: "service:payment-api", RefKind: RefDoc, RefKey: "doc:missing", Role: "postmortem"},
	} {
		if _, err := env.svc.AddLink(ctx, "alice", in); err != nil {
			t.Fatalf("AddLink(%+v): %v", in, err)
		}
	}
	env.targets.set(
		TargetInfo{Key: "web-01", Kind: "ssh", Address: "10.0.0.1", Port: 22, Enabled: true},
		TargetInfo{Key: "pg-main", Kind: "db", Engine: "postgres", Database: "pay", Address: "10.0.0.2", Port: 5432, Enabled: true},
	)
	// push the event count over the context cap of 10
	for i := 0; i < 12; i++ {
		owner := fmt.Sprintf("owner-%d", i)
		cur, _ := env.svc.GetCI(ctx, "service:payment-api")
		if _, err := env.svc.UpdateCI(ctx, "alice", "service:payment-api", cur.Rev, CIPatch{Owner: &owner}); err != nil {
			t.Fatal(err)
		}
	}

	pack, err := env.svc.Context(ctx, "service:payment-api")
	if err != nil {
		t.Fatalf("Context: %v", err)
	}
	if pack.CI.Key != "service:payment-api" || pack.CI.Status != StatusActive {
		t.Errorf("pack CI = %+v", pack.CI)
	}
	if pack.Neighbors.Root != "service:payment-api" || len(pack.Neighbors.Edges) != 1 || len(pack.Neighbors.Nodes) != 2 {
		t.Errorf("pack neighbours: %+v", pack.Neighbors)
	}
	if len(pack.Targets) != 2 {
		t.Fatalf("pack targets = %+v", pack.Targets)
	}
	byKey := map[string]TargetRef{}
	for _, tr := range pack.Targets {
		byKey[tr.Key] = tr
	}
	web := byKey["web-01"]
	if web.Missing || web.Kind != "ssh" || web.Address != "10.0.0.1" || web.Port != 22 || !web.Enabled {
		t.Errorf("web-01 target ref = %+v", web)
	}
	ghost := byKey["ghost-target"]
	if !ghost.Missing || ghost.Kind != "" {
		t.Errorf("ghost target ref = %+v", ghost)
	}
	if len(pack.Docs) != 2 {
		t.Fatalf("pack docs = %+v", pack.Docs)
	}
	for _, d := range pack.Docs {
		switch d.DocID {
		case "doc:runbook":
			if d.Missing || d.Title != "支付服务 Runbook" || d.Scope != "project:pay" || d.Role != "runbook" {
				t.Errorf("runbook doc ref = %+v", d)
			}
		case "doc:missing":
			if !d.Missing || d.Role != "postmortem" {
				t.Errorf("missing doc ref = %+v", d)
			}
		default:
			t.Errorf("unexpected doc ref %+v", d)
		}
	}
	if len(pack.RecentEvents) != ContextEventLimit {
		t.Errorf("recent events = %d, want %d", len(pack.RecentEvents), ContextEventLimit)
	}

	// nil adapters degrade every target / doc to Missing instead of failing.
	bare := NewService(env.store, Options{Now: env.clock.now})
	barePack, err := bare.Context(ctx, "service:payment-api")
	if err != nil {
		t.Fatalf("bare Context: %v", err)
	}
	for _, tr := range barePack.Targets {
		if !tr.Missing || tr.Kind != "" {
			t.Errorf("nil Targets should mark %s missing: %+v", tr.Key, tr)
		}
	}
	for _, d := range barePack.Docs {
		if !d.Missing || d.Title != "" {
			t.Errorf("nil Docs should mark %s missing: %+v", d.DocID, d)
		}
	}

	// unknown CI → ErrNotFound; retired CI is allowed.
	if _, err := env.svc.Context(ctx, "service:nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing CI context: got %v", err)
	}
	cur, _ := env.svc.GetCI(ctx, "host:web-01")
	if _, err := env.svc.SetStatus(ctx, "alice", "host:web-01", cur.Rev, StatusRetired); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.Context(ctx, "host:web-01"); err != nil {
		t.Errorf("retired CI context should work: %v", err)
	}
}

func TestSeedIntegration(t *testing.T) {
	env := openCMDBIntegration(t)
	ctx := env.ctx
	env.targets.set(
		TargetInfo{Key: "web-01", Kind: "ssh", Name: "Web 01", Project: "pay", Env: "prod", Address: "10.0.0.1", Port: 22, Enabled: true},
		TargetInfo{Key: "pg-main", Kind: "db", Project: "pay", Env: "prod", Engine: "postgres", Database: "pay", Address: "10.0.0.2", Port: 5432, Enabled: true},
		TargetInfo{Key: "cluster-a", Kind: "k8s", Project: "pay", Env: "prod", KubeContext: "prod-a", Enabled: true},
		TargetInfo{Key: "odd", Kind: "serial", Enabled: true},
	)
	// a manually registered CI whose key collides with a derived seed key
	if _, err := env.svc.CreateCI(ctx, "alice", CI{Key: "host:web-01", Type: TypeHost, Name: "手工登记"}); err != nil {
		t.Fatal(err)
	}

	dry, err := env.svc.Seed(ctx, "alice", false)
	if err != nil {
		t.Fatalf("Seed dry-run: %v", err)
	}
	if dry.Applied || dry.CreatedCIs != 0 || dry.CreatedLinks != 0 || len(dry.Proposed) != 3 {
		t.Errorf("dry-run result = %+v", dry)
	}
	if len(dry.Skipped) != 1 || !strings.Contains(dry.Skipped[0], "unknown target kind") {
		t.Errorf("dry-run skipped = %v", dry.Skipped)
	}
	for _, p := range dry.Proposed {
		if p.CIKey == "host:web-01" && !p.ExistingCI {
			t.Errorf("collision with manual CI must be reported: %+v", p)
		}
		if p.CIKey != "host:web-01" && p.ExistingCI {
			t.Errorf("unexpected ExistingCI: %+v", p)
		}
	}
	if _, err := env.store.GetCI(ctx, "db:pg-main"); !errors.Is(err, ErrNotFound) {
		t.Errorf("dry-run wrote a CI: %v", err)
	}

	app, err := env.svc.Seed(ctx, "alice", true)
	if err != nil {
		t.Fatalf("Seed apply: %v", err)
	}
	if !app.Applied || app.CreatedCIs != 2 || app.CreatedLinks != 3 {
		t.Errorf("apply result = %+v", app)
	}
	// the colliding CI keeps its manual fields (R5: source never overwrites).
	web, err := env.svc.GetCI(ctx, "host:web-01")
	if err != nil || web.Name != "手工登记" || web.Source != SourceManual {
		t.Errorf("collision CI was modified: %+v err=%v", web, err)
	}
	pg, err := env.svc.GetCI(ctx, "db:pg-main")
	if err != nil || pg.Source != SourceImported || pg.Type != TypeDatabase || pg.Project != "pay" || pg.Name != "pg-main" {
		t.Errorf("seeded db CI = %+v err=%v", pg, err)
	}
	if pg.Attrs["engine"] != "postgres" || pg.Attrs["database"] != "pay" || pg.Attrs["address"] != "10.0.0.2" {
		t.Errorf("seeded db attrs = %v", pg.Attrs)
	}
	k8s, err := env.svc.GetCI(ctx, "k8s:cluster-a")
	if err != nil || k8s.Type != TypeKubeCluster || k8s.Attrs["kube_context"] != "prod-a" {
		t.Errorf("seeded k8s CI = %+v err=%v", k8s, err)
	}
	for _, key := range []string{"host:web-01", "db:pg-main", "k8s:cluster-a"} {
		links, err := env.svc.ListLinks(ctx, key, RefAccessTarget, "")
		if err != nil || len(links) != 1 || links[0].Role != "access" || links[0].Source != SourceImported {
			t.Errorf("seeded link for %s = %+v err=%v", key, links, err)
		}
	}
	ev, _ := env.svc.Events(ctx, "db:pg-main", 10)
	kinds := []string{}
	for _, e := range ev {
		kinds = append(kinds, e.Kind)
	}
	slices.Sort(kinds)
	if !slices.Equal(kinds, []string{EventCICreated, EventLinkAdded}) {
		t.Errorf("seeded db events = %v", kinds)
	}

	// idempotent second apply: nothing created, everything reported existing.
	again, err := env.svc.Seed(ctx, "alice", true)
	if err != nil {
		t.Fatalf("second Seed apply: %v", err)
	}
	if again.CreatedCIs != 0 || again.CreatedLinks != 0 {
		t.Errorf("second apply not idempotent: %+v", again)
	}
	for _, p := range again.Proposed {
		if !p.ExistingCI || !p.ExistingLink {
			t.Errorf("second apply proposal = %+v, want both existing", p)
		}
	}

	// no TargetSource → validation error
	if _, err := bareService(env).Seed(ctx, "alice", false); !errors.Is(err, ErrValidation) {
		t.Errorf("seed without targets: got %v", err)
	}
}

// TestServiceIntegrationExport covers F13: the dump holds every CI (retired
// included), rel and link in a stable order, with no limit applied.
func TestServiceIntegrationExport(t *testing.T) {
	env := openCMDBIntegration(t)
	ctx := env.ctx
	env.targets.set(TargetInfo{Key: "web-01", Kind: "ssh", Address: "10.0.0.1", Port: 22, Enabled: true})
	for _, c := range []CI{
		{Key: "service:payment-api", Type: TypeService},
		{Key: "service:ledger", Type: TypeService},
		{Key: "host:web-01", Type: TypeHost},
		{Key: "service:old", Type: TypeService, Labels: map[string]string{"tier": "legacy"}, Attrs: map[string]any{"port": float64(8080)}},
	} {
		if _, err := env.svc.CreateCI(ctx, "alice", c); err != nil {
			t.Fatalf("CreateCI(%s): %v", c.Key, err)
		}
	}
	old, err := env.svc.GetCI(ctx, "service:old")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.SetStatus(ctx, "alice", "service:old", old.Rev, StatusRetired); err != nil {
		t.Fatalf("retire: %v", err)
	}
	if _, err := env.svc.AddRel(ctx, "alice", RelInput{From: "service:payment-api", Rel: RelDependsOn, To: "service:ledger"}); err != nil {
		t.Fatalf("AddRel: %v", err)
	}
	if _, err := env.svc.AddLink(ctx, "alice", LinkInput{CIKey: "service:payment-api", RefKind: RefAccessTarget, RefKey: "web-01", Role: "access"}); err != nil {
		t.Fatalf("AddLink: %v", err)
	}

	exp, err := env.svc.Export(ctx)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	keys := make([]string, 0, len(exp.CIs))
	for _, ci := range exp.CIs {
		keys = append(keys, ci.Key)
	}
	want := []string{"host:web-01", "service:ledger", "service:old", "service:payment-api"}
	if !slices.Equal(keys, want) {
		t.Errorf("export CI keys = %v, want %v", keys, want)
	}
	foundOld := false
	for _, ci := range exp.CIs {
		if ci.Key != "service:old" {
			continue
		}
		foundOld = true
		if ci.Status != StatusRetired || ci.Rev != 2 || ci.Labels["tier"] != "legacy" || ci.Attrs["port"] != float64(8080) {
			t.Errorf("exported retired CI = %+v", ci)
		}
	}
	if !foundOld {
		t.Error("export omitted retired CI")
	}
	if len(exp.Rels) != 1 || exp.Rels[0].FromKey != "service:payment-api" || exp.Rels[0].Rel != RelDependsOn || exp.Rels[0].ToKey != "service:ledger" {
		t.Errorf("export rels = %+v", exp.Rels)
	}
	if len(exp.Links) != 1 || exp.Links[0].CIKey != "service:payment-api" || exp.Links[0].RefKind != RefAccessTarget || exp.Links[0].RefKey != "web-01" || exp.Links[0].Role != "access" {
		t.Errorf("export links = %+v", exp.Links)
	}
}

func bareService(env *cmdbTestEnv) *Service {
	return NewService(env.store, Options{Now: env.clock.now})
}
