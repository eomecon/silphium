package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	root "github.com/eomecon/silphium"
	"github.com/eomecon/silphium/internal/access"
	"github.com/eomecon/silphium/internal/cmdb"
	"github.com/eomecon/silphium/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

// --- real-store harness for the CMDB acceptance walk (T11 / A1–A9) ---

type gwFakeTargets struct {
	targets []cmdb.TargetInfo
}

func (f *gwFakeTargets) ListTargets(context.Context) ([]cmdb.TargetInfo, error) {
	return append([]cmdb.TargetInfo(nil), f.targets...), nil
}

type gwFakeDocs struct {
	infos map[string]cmdb.DocInfo
}

func (f *gwFakeDocs) DocTitles(_ context.Context, ids []string) (map[string]cmdb.DocInfo, error) {
	out := map[string]cmdb.DocInfo{}
	for _, id := range ids {
		if info, ok := f.infos[id]; ok {
			out[id] = info
		}
	}
	return out, nil
}

func gwApplySQL(ctx context.Context, db *store.Store, src string) error {
	for i, stmt := range store.SplitStatements(src) {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(stmt)), "USE ") {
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

func openGatewayCMDBIntegration(t *testing.T) (*store.Store, context.Context) {
	t.Helper()
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过 CMDB 网关集成测试（需要真库）")
	}
	ctx := context.Background()
	db, err := store.Open(ctx, store.Config{
		Endpoint:  endpoint,
		Username:  envOrTestGW("SILPHIUM_TEST_USER", "root"),
		Password:  envOrTestGW("SILPHIUM_TEST_PASS", "root"),
		Namespace: "silphium_cmdb_gw_test",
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
		if err := gwApplySQL(ctx, db, m.SQL); err != nil {
			t.Fatalf("应用迁移 %s 失败: %v", m.Name, err)
		}
	}
	wipe := func() {
		for _, table := range []string{"cmdb_event", "cmdb_link", "cmdb_rel", "cmdb_ci"} {
			qs := []surrealdb.QueryStmt{{SQL: "DELETE " + table + ";"}}
			if err := store.QueryRaw(ctx, db, &qs); err != nil {
				t.Fatalf("清理 %s 失败: %v", table, err)
			}
		}
	}
	wipe()
	t.Cleanup(func() {
		for _, table := range []string{"cmdb_event", "cmdb_link", "cmdb_rel", "cmdb_ci"} {
			qs := []surrealdb.QueryStmt{{SQL: "DELETE " + table + ";"}}
			_ = store.QueryRaw(context.Background(), db, &qs)
		}
	})
	return db, ctx
}

func envOrTestGW(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// TestCMDBGatewayAcceptance walks the HTTP API end to end on a real
// SurrealDB-backed cmdb.Service: seed (A1), CI lifecycle, relations,
// neighbours, context, events, access target binding and filtering.
func TestCMDBGatewayAcceptance(t *testing.T) {
	db, _ := openGatewayCMDBIntegration(t)

	targets := &gwFakeTargets{targets: []cmdb.TargetInfo{
		{Key: "web-01", Kind: "ssh", Name: "Web 01", Project: "pay", Env: "prod", Address: "10.0.0.1", Port: 22, Enabled: true},
		{Key: "pg-main", Kind: "db", Project: "pay", Env: "prod", Engine: "postgres", Database: "pay", Address: "10.0.0.2", Port: 5432, Enabled: true},
	}}
	docs := &gwFakeDocs{infos: map[string]cmdb.DocInfo{"doc:runbook": {Title: "支付 Runbook", Scope: "project:pay"}}}
	svc := cmdb.NewService(cmdb.NewStore(db), cmdb.Options{Targets: targets, Docs: docs})

	accessStub := &stubAccessService{targets: []access.Target{
		{Key: "web-01", Kind: access.TargetKindSSH, Name: "Web 01", Project: "pay", Env: "prod", Address: "10.0.0.1", Enabled: true},
		{Key: "pg-main", Kind: access.TargetKindDB, Name: "PG", Project: "pay", Env: "prod", Address: "10.0.0.2", Enabled: true},
		{Key: "cache-01", Kind: access.TargetKindSSH, Name: "Cache", Project: "pay", Env: "prod", Address: "10.0.0.3", Enabled: true},
	}}
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.SetCMDB(svc)
	srv.SetAccess(accessStub)
	h := srv.routes()

	as := func(actor string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("X-Silphium-Actor", actor) }
	}
	// --- A1: seed dry-run writes nothing; apply is idempotent ---
	w := doChatRequest(h, http.MethodPost, "/api/cmdb/seed", `{}`, as("ops"))
	if w.Code != http.StatusOK {
		t.Fatalf("seed dry-run status=%d body=%s", w.Code, w.Body.String())
	}
	res := decodeBody(t, w.Body.Bytes())
	if res["applied"] != false || len(res["proposed"].([]any)) != 2 || res["created_ci"] != float64(0) {
		t.Fatalf("seed dry-run body=%s", w.Body.String())
	}
	if w := doChatRequest(h, http.MethodGet, "/api/cmdb/cis?status=all", "", nil); len(decodeBody(t, w.Body.Bytes())["items"].([]any)) != 0 {
		t.Fatalf("dry-run must not write CIs")
	}
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/seed", `{"apply":true}`, as("ops"))
	res = decodeBody(t, w.Body.Bytes())
	if w.Code != http.StatusOK || res["created_ci"] != float64(2) || res["created_link"] != float64(2) {
		t.Fatalf("seed apply status=%d body=%s", w.Code, w.Body.String())
	}
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/seed", `{"apply":true}`, as("ops"))
	res = decodeBody(t, w.Body.Bytes())
	if res["created_ci"] != float64(0) || res["created_link"] != float64(0) {
		t.Fatalf("second seed apply not idempotent: %s", w.Body.String())
	}

	// --- A2: CI create / get / search ---
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/cis",
		`{"key":"service:payment-api","type":"service","name":"Payment API","project":"pay","env":"prod","owner":"team-pay","labels":{"tier":"core"},"attrs":{"port":8080}}`, as("alice"))
	if w.Code != http.StatusCreated {
		t.Fatalf("create CI status=%d body=%s", w.Code, w.Body.String())
	}
	ci := decodeBody(t, w.Body.Bytes())["ci"].(map[string]any)
	if ci["rev"] != float64(1) || ci["status"] != "active" || ci["source"] != "manual" || ci["created_by"] != "alice" {
		t.Fatalf("created CI = %v", ci)
	}
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/cis",
		`{"key":"service:payment-api","type":"service"}`, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("duplicate create status=%d, want 409", w.Code)
	}
	w = doChatRequest(h, http.MethodGet, "/api/cmdb/cis?q=payment", "", nil)
	items := decodeBody(t, w.Body.Bytes())["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["key"] != "service:payment-api" {
		t.Fatalf("search q=payment: %s", w.Body.String())
	}
	w = doChatRequest(h, http.MethodGet, "/api/cmdb/cis?type=host&status=active", "", nil)
	if len(decodeBody(t, w.Body.Bytes())["items"].([]any)) != 1 {
		t.Fatalf("seeded host search: %s", w.Body.String())
	}

	// --- A3: relations + optimistic lock ---
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/rels",
		`{"from":"service:payment-api","rel":"runs_on","to":"host:web-01","confidence":0.9}`, as("alice"))
	if w.Code != http.StatusCreated {
		t.Fatalf("add rel status=%d body=%s", w.Code, w.Body.String())
	}
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/rels",
		`{"from":"service:payment-api","rel":"runs_on","to":"host:web-01"}`, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("duplicate rel status=%d, want 409", w.Code)
	}
	// stale rev → 409 carrying current rev
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/cis/service:payment-api",
		`{"rev":99,"patch":{"owner":"team-other"}}`, as("bob"))
	if w.Code != http.StatusConflict {
		t.Fatalf("stale update status=%d body=%s", w.Code, w.Body.String())
	}
	if rev, ok := decodeBody(t, w.Body.Bytes())["rev"]; !ok || rev != float64(1) {
		t.Fatalf("rev conflict body missing current rev: %s", w.Body.String())
	}
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/cis/service:payment-api",
		`{"rev":1,"patch":{"owner":"team-other"}}`, as("bob"))
	if w.Code != http.StatusOK || decodeBody(t, w.Body.Bytes())["ci"].(map[string]any)["rev"] != float64(2) {
		t.Fatalf("update status=%d body=%s", w.Code, w.Body.String())
	}
	// no-op patch does not bump rev
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/cis/service:payment-api",
		`{"rev":2,"patch":{"owner":"team-other"}}`, as("bob"))
	if w.Code != http.StatusOK || decodeBody(t, w.Body.Bytes())["ci"].(map[string]any)["rev"] != float64(2) {
		t.Fatalf("no-op update bumped rev: %s", w.Body.String())
	}

	// --- A4: links (target from seed, doc without existence check) ---
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/links",
		`{"ci_key":"service:payment-api","ref_kind":"doc","ref_key":"doc:runbook","role":"runbook"}`, as("alice"))
	if w.Code != http.StatusCreated {
		t.Fatalf("doc link status=%d body=%s", w.Code, w.Body.String())
	}
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/links",
		`{"ci_key":"service:payment-api","ref_kind":"access_target","ref_key":"web-01"}`, as("alice"))
	if w.Code != http.StatusConflict {
		t.Fatalf("target already linked to host:web-01 status=%d, want 409 (body %s)", w.Code, w.Body.String())
	}
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/links",
		`{"ci_key":"service:payment-api","ref_kind":"access_target","ref_key":"ghost"}`, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown target link status=%d, want 404", w.Code)
	}

	// --- A5: neighbours ---
	w = doChatRequest(h, http.MethodGet, "/api/cmdb/cis/service:payment-api/neighbors?depth=2", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("neighbors status=%d body=%s", w.Code, w.Body.String())
	}
	g := decodeBody(t, w.Body.Bytes())
	if g["root"] != "service:payment-api" || len(g["edges"].([]any)) != 1 || len(g["nodes"].([]any)) != 2 || g["truncated"] != false {
		t.Fatalf("neighbors = %s", w.Body.String())
	}

	// --- A6: context pack ---
	w = doChatRequest(h, http.MethodGet, "/api/cmdb/cis/service:payment-api/context", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("context status=%d body=%s", w.Code, w.Body.String())
	}
	pack := decodeBody(t, w.Body.Bytes())
	docList := pack["docs"].([]any)
	if len(docList) != 1 || docList[0].(map[string]any)["title"] != "支付 Runbook" || docList[0].(map[string]any)["role"] != "runbook" {
		t.Fatalf("context docs = %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "gateway_key") {
		t.Fatalf("context leaked credential-like fields: %s", w.Body.String())
	}

	// --- A3 gateway layer: access targets filter + ci_key binding ---
	targets.targets = append(targets.targets, cmdb.TargetInfo{Key: "cache-01", Kind: "ssh", Name: "Cache", Project: "pay", Env: "prod", Address: "10.0.0.3", Port: 22, Enabled: true})
	accessStub.lastTarget = access.Target{}
	w = doChatRequest(h, http.MethodPost, "/api/access/targets",
		`{"key":"cache-01","kind":"ssh","address":"10.0.0.3","ci_key":"service:payment-api"}`, as("alice"))
	if w.Code != http.StatusOK {
		t.Fatalf("access target add --ci status=%d body=%s", w.Code, w.Body.String())
	}
	w = doChatRequest(h, http.MethodGet, "/api/access/targets?ci=service:payment-api", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("access targets ci filter status=%d", w.Code)
	}
	filtered := decodeBody(t, w.Body.Bytes())["items"].([]any)
	if len(filtered) != 1 || filtered[0].(map[string]any)["key"] != "cache-01" {
		t.Fatalf("access targets?ci = %s", w.Body.String())
	}
	// unknown CI → 404, target not written
	accessStub.lastTarget = access.Target{}
	w = doChatRequest(h, http.MethodPost, "/api/access/targets",
		`{"key":"nope-01","kind":"ssh","address":"10.0.0.4","ci_key":"service:nope"}`, nil)
	if w.Code != http.StatusNotFound || accessStub.lastTarget.Key != "" {
		t.Fatalf("unknown ci bind: status=%d target=%q", w.Code, accessStub.lastTarget.Key)
	}

	// --- A7: events + retire / restore ---
	w = doChatRequest(h, http.MethodGet, "/api/cmdb/cis/service:payment-api/events?limit=50", "", nil)
	events := decodeBody(t, w.Body.Bytes())["items"].([]any)
	kinds := map[string]int{}
	for _, ev := range events {
		kinds[ev.(map[string]any)["kind"].(string)]++
	}
	if kinds["ci_created"] != 1 || kinds["ci_updated"] != 1 || kinds["rel_added"] != 1 || kinds["link_added"] != 2 {
		t.Fatalf("payment events = %v (%s)", kinds, w.Body.String())
	}
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/cis/service:payment-api/retire", `{"rev":2}`, as("carol"))
	if w.Code != http.StatusOK || decodeBody(t, w.Body.Bytes())["ci"].(map[string]any)["status"] != "retired" {
		t.Fatalf("retire status=%d body=%s", w.Code, w.Body.String())
	}
	// R6: retired CI cannot gain relations or links
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/rels",
		`{"from":"service:payment-api","rel":"depends_on","to":"host:web-01"}`, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("rel on retired CI status=%d, want 409", w.Code)
	}
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/cis/service:payment-api/restore", `{"rev":3}`, as("carol"))
	if w.Code != http.StatusOK || decodeBody(t, w.Body.Bytes())["ci"].(map[string]any)["status"] != "active" {
		t.Fatalf("restore status=%d body=%s", w.Code, w.Body.String())
	}

	// --- cleanup endpoints: delete a link and a rel ---
	w = doChatRequest(h, http.MethodDelete, "/api/cmdb/links?ci_key=service:payment-api&ref_kind=doc&ref_key=doc:runbook", "", as("carol"))
	if w.Code != http.StatusOK || decodeBody(t, w.Body.Bytes())["ok"] != true {
		t.Fatalf("delete link status=%d body=%s", w.Code, w.Body.String())
	}
	w = doChatRequest(h, http.MethodDelete, "/api/cmdb/rels?from=service:payment-api&rel=runs_on&to=host:web-01", "", as("carol"))
	if w.Code != http.StatusOK || decodeBody(t, w.Body.Bytes())["ok"] != true {
		t.Fatalf("delete rel status=%d body=%s", w.Code, w.Body.String())
	}
	w = doChatRequest(h, http.MethodGet, "/api/cmdb/cis/service:payment-api/events?limit=50", "", nil)
	var raw struct {
		Items []cmdb.Event `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	removed := map[string]bool{}
	for _, ev := range raw.Items {
		if ev.Kind == cmdb.EventLinkRemoved || ev.Kind == cmdb.EventRelRemoved {
			if ev.Actor != "carol" {
				t.Errorf("%s actor = %q, want carol", ev.Kind, ev.Actor)
			}
			removed[ev.Kind] = true
		}
	}
	if !removed[cmdb.EventLinkRemoved] || !removed[cmdb.EventRelRemoved] {
		t.Errorf("removal events missing: %v", removed)
	}

	// --- F13: export dumps every CI (retired included), rel and link ---
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/cis/host:web-01/retire", `{"rev":1}`, as("carol"))
	if w.Code != http.StatusOK {
		t.Fatalf("retire host:web-01 status=%d body=%s", w.Code, w.Body.String())
	}
	w = doChatRequest(h, http.MethodGet, "/api/cmdb/export", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("export status=%d body=%s", w.Code, w.Body.String())
	}
	exp := decodeBody(t, w.Body.Bytes())
	exported := map[string]string{}
	for _, row := range exp["cis"].([]any) {
		m := row.(map[string]any)
		exported[m["key"].(string)] = m["status"].(string)
	}
	if len(exported) != 3 {
		t.Errorf("export CI set = %v, want 3 CIs", exported)
	}
	for _, key := range []string{"host:web-01", "db:pg-main", "service:payment-api"} {
		if _, ok := exported[key]; !ok {
			t.Errorf("export missing CI %q (got %v)", key, exported)
		}
	}
	if exported["host:web-01"] != "retired" {
		t.Errorf("export host:web-01 status = %q, want retired", exported["host:web-01"])
	}
	if len(exp["rels"].([]any)) != 0 {
		t.Errorf("export rels = %v, want empty after cleanup", exp["rels"])
	}
	if len(exp["links"].([]any)) != 3 {
		t.Errorf("export links = %v, want 3 (2 seeded + cache-01)", exp["links"])
	}
}
