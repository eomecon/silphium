package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type cliCall struct {
	Method, Path, Query, Body string
}

// setupCMDBFakeGateway points the CLI config (via HOME) at an httptest server
// that records every request and answers with canned JSON.
func setupCMDBFakeGateway(t *testing.T, respond func(r *http.Request) (int, string)) (*[]cliCall, *httptest.Server) {
	t.Helper()
	var calls []cliCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		calls = append(calls, cliCall{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: string(raw)})
		status, body := respond(r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	home := t.TempDir()
	dir := filepath.Join(home, ".silphium")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "[gateway]\nurl = \"" + srv.URL + "\"\n"
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	return &calls, srv
}

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	runErr := fn()
	_ = w.Close()
	os.Stdout = old
	out, _ := io.ReadAll(r)
	return string(out), runErr
}

func decodeCLIBody(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("bad JSON body %q: %v", raw, err)
	}
	return out
}

func TestCMDBCLIWriteCommands(t *testing.T) {
	calls, _ := setupCMDBFakeGateway(t, func(r *http.Request) (int, string) {
		switch {
		case r.URL.Path == "/api/cmdb/cis" && r.Method == http.MethodPost:
			return 201, `{"ci":{"key":"service:pay","type":"service","rev":1,"status":"active"}}`
		case strings.HasSuffix(r.URL.Path, "/retire"):
			return 200, `{"ci":{"key":"service:pay","rev":3,"status":"retired"}}`
		case strings.HasSuffix(r.URL.Path, "/restore"):
			return 200, `{"ci":{"key":"service:pay","rev":4,"status":"active"}}`
		case r.URL.Path == "/api/cmdb/cis/service:pay" && r.Method == http.MethodPost:
			return 200, `{"ci":{"key":"service:pay","rev":2,"status":"active"}}`
		case r.URL.Path == "/api/cmdb/rels" && r.Method == http.MethodPost:
			return 201, `{"rel":{"from_key":"service:pay","rel":"runs_on","to_key":"host:h1","confidence":0.8}}`
		case r.URL.Path == "/api/cmdb/links" && r.Method == http.MethodPost:
			return 201, `{"link":{"ci_key":"service:pay","ref_kind":"doc","ref_key":"doc:rb","role":"runbook"}}`
		case r.Method == http.MethodDelete:
			return 200, `{"ok":true}`
		default:
			return 500, `{"error":"unexpected ` + r.Method + ` ` + r.URL.Path + `"}`
		}
	})

	// ci add with repeated --label and JSON-scalar --attr
	out, err := captureStdout(t, func() error {
		return runCMDB([]string{"ci", "add", "--key", "service:pay", "--type", "service", "--name", "Pay",
			"--project", "pay", "--env", "prod", "--owner", "team-a",
			"--label", "tier=core", "--label", "team=pay", "--attr", "port=8080", "--attr", "tls=true", "--attr", "address=10.0.0.1"})
	})
	if err != nil {
		t.Fatalf("ci add: %v", err)
	}
	if !strings.Contains(out, "ci: service:pay type=service rev=1 status=active") {
		t.Errorf("ci add output = %q", out)
	}
	last := (*calls)[len(*calls)-1]
	if last.Method != http.MethodPost || last.Path != "/api/cmdb/cis" {
		t.Errorf("ci add request = %+v", last)
	}
	body := decodeCLIBody(t, last.Body)
	if body["key"] != "service:pay" || body["type"] != "service" || body["name"] != "Pay" {
		t.Errorf("ci add body = %v", body)
	}
	labels := body["labels"].(map[string]any)
	if labels["tier"] != "core" || labels["team"] != "pay" {
		t.Errorf("labels = %v", labels)
	}
	attrs := body["attrs"].(map[string]any)
	if attrs["port"] != float64(8080) || attrs["tls"] != true || attrs["address"] != "10.0.0.1" {
		t.Errorf("attrs = %v", attrs)
	}

	// ci set: only provided fields go into the patch; labels replace wholesale
	if _, err := captureStdout(t, func() error {
		return runCMDB([]string{"ci", "set", "service:pay", "--rev", "1", "--owner", "team-b", "--label", "tier=edge"})
	}); err != nil {
		t.Fatalf("ci set: %v", err)
	}
	last = (*calls)[len(*calls)-1]
	if last.Path != "/api/cmdb/cis/service:pay" || last.Method != http.MethodPost {
		t.Errorf("ci set request = %+v", last)
	}
	body = decodeCLIBody(t, last.Body)
	if body["rev"] != float64(1) {
		t.Errorf("ci set rev = %v", body["rev"])
	}
	patch := body["patch"].(map[string]any)
	if patch["owner"] != "team-b" || len(patch) != 2 {
		t.Errorf("ci set patch = %v", patch)
	}
	if l, _ := patch["labels"].(map[string]any); l["tier"] != "edge" || len(l) != 1 {
		t.Errorf("ci set labels (replace semantics) = %v", patch["labels"])
	}
	// ci set requires --rev and at least one field
	if err := runCMDB([]string{"ci", "set", "service:pay", "--owner", "x"}); err == nil {
		t.Errorf("ci set without --rev should fail")
	}
	if err := runCMDB([]string{"ci", "set", "service:pay", "--rev", "1"}); err == nil {
		t.Errorf("ci set without fields should fail")
	}

	// retire / restore
	out, err = captureStdout(t, func() error { return runCMDB([]string{"ci", "retire", "service:pay", "--rev", "2"}) })
	if err != nil || !strings.Contains(out, "status=retired") {
		t.Errorf("ci retire: out=%q err=%v", out, err)
	}
	last = (*calls)[len(*calls)-1]
	if last.Path != "/api/cmdb/cis/service:pay/retire" || decodeCLIBody(t, last.Body)["rev"] != float64(2) {
		t.Errorf("retire request = %+v", last)
	}
	out, err = captureStdout(t, func() error { return runCMDB([]string{"ci", "restore", "service:pay", "--rev", "3"}) })
	if err != nil || !strings.Contains(out, "status=active") {
		t.Errorf("ci restore: out=%q err=%v", out, err)
	}

	// rel add / rm
	out, err = captureStdout(t, func() error {
		return runCMDB([]string{"rel", "add", "service:pay", "runs_on", "host:h1", "--confidence", "0.8"})
	})
	if err != nil || !strings.Contains(out, "rel: service:pay -runs_on-> host:h1 confidence=0.8") {
		t.Errorf("rel add: out=%q err=%v", out, err)
	}
	last = (*calls)[len(*calls)-1]
	body = decodeCLIBody(t, last.Body)
	if body["from"] != "service:pay" || body["rel"] != "runs_on" || body["to"] != "host:h1" || body["confidence"] != 0.8 {
		t.Errorf("rel add body = %v", body)
	}
	out, err = captureStdout(t, func() error { return runCMDB([]string{"rel", "rm", "service:pay", "runs_on", "host:h1"}) })
	if err != nil || !strings.Contains(out, "removed: service:pay -runs_on-> host:h1") {
		t.Errorf("rel rm: out=%q err=%v", out, err)
	}
	last = (*calls)[len(*calls)-1]
	if last.Method != http.MethodDelete || last.Path != "/api/cmdb/rels" || !strings.Contains(last.Query, "from=service%3Apay") || !strings.Contains(last.Query, "to=host%3Ah1") || !strings.Contains(last.Query, "rel=runs_on") {
		t.Errorf("rel rm request = %+v", last)
	}

	// link add / rm
	out, err = captureStdout(t, func() error {
		return runCMDB([]string{"link", "add", "service:pay", "doc", "doc:rb", "--role", "runbook"})
	})
	if err != nil || !strings.Contains(out, "link: service:pay -> doc:doc:rb role=runbook") {
		t.Errorf("link add: out=%q err=%v", out, err)
	}
	last = (*calls)[len(*calls)-1]
	body = decodeCLIBody(t, last.Body)
	if body["ci_key"] != "service:pay" || body["ref_kind"] != "doc" || body["ref_key"] != "doc:rb" || body["role"] != "runbook" {
		t.Errorf("link add body = %v", body)
	}
	out, err = captureStdout(t, func() error {
		return runCMDB([]string{"link", "rm", "service:pay", "doc", "doc:rb"})
	})
	if err != nil || !strings.Contains(out, "removed: service:pay -> doc:doc:rb") {
		t.Errorf("link rm: out=%q err=%v", out, err)
	}
	last = (*calls)[len(*calls)-1]
	if last.Method != http.MethodDelete || !strings.Contains(last.Query, "ci_key=service%3Apay") || !strings.Contains(last.Query, "ref_kind=doc") || !strings.Contains(last.Query, "ref_key=doc%3Arb") {
		t.Errorf("link rm request = %+v", last)
	}
}

func TestCMDBCLIReadCommands(t *testing.T) {
	calls, _ := setupCMDBFakeGateway(t, func(r *http.Request) (int, string) {
		switch {
		case r.URL.Path == "/api/cmdb/cis" && r.Method == http.MethodGet:
			return 200, `{"items":[{"key":"service:pay","type":"service","name":"Pay","project":"pay","env":"prod","owner":"team-a","status":"active"}],"truncated":false}`
		case r.URL.Path == "/api/cmdb/cis/service:pay":
			return 200, `{"ci":{"key":"service:pay","type":"service","name":"Pay","project":"pay","env":"prod","owner":"team-a","status":"active","source":"manual","rev":2,"labels":{"tier":"core"},"created_at":"2027-01-01T00:00:00Z","updated_at":"2027-01-01T00:00:00Z"},"links":[{"ci_key":"service:pay","ref_kind":"access_target","ref_key":"web-01","role":"access","source":"manual"}]}`
		case r.URL.Path == "/api/cmdb/rels":
			return 200, `{"items":[{"from_key":"service:pay","rel":"runs_on","to_key":"host:h1","confidence":0.9,"source":"manual","updated_at":"2027-01-01T00:00:00Z"}]}`
		case r.URL.Path == "/api/cmdb/links":
			return 200, `{"items":[{"ci_key":"service:pay","ref_kind":"access_target","ref_key":"web-01","role":"access","source":"manual"}]}`
		case strings.HasSuffix(r.URL.Path, "/neighbors"):
			return 200, `{"root":"service:pay","nodes":[{"key":"service:pay","type":"service","status":"active"},{"key":"host:h1","type":"host","status":"active"}],"edges":[{"from_key":"service:pay","rel":"runs_on","to_key":"host:h1","confidence":0.9}],"truncated":false}`
		case strings.HasSuffix(r.URL.Path, "/context"):
			return 200, `{"ci":{"key":"service:pay","type":"service","name":"Pay","status":"active","rev":2},"neighbors":{"root":"service:pay","nodes":[],"edges":[{"from_key":"service:pay","rel":"runs_on","to_key":"host:h1","confidence":0.9}],"truncated":false},"targets":[{"key":"web-01","kind":"ssh","address":"10.0.0.1","port":22,"enabled":true}],"docs":[{"doc_id":"doc:rb","title":"Runbook","role":"runbook"}],"recent_events":[{"ci_key":"service:pay","kind":"ci_created","actor":"alice","detail":{"rev":1},"at":"2027-01-01T00:00:00Z"}]}`
		case strings.HasSuffix(r.URL.Path, "/events"):
			return 200, `{"items":[{"ci_key":"service:pay","kind":"ci_updated","actor":"bob","detail":{"rev":2},"at":"2027-01-01T00:00:00Z"}]}`
		case r.URL.Path == "/api/cmdb/seed":
			if strings.Contains(mustReadBody(r), `"apply":true`) {
				return 200, `{"applied":true,"proposed":[{"target_key":"web-01","ci_key":"host:web-01","type":"host"},{"target_key":"odd","ci_key":"","type":"","reason":"unknown target kind"}],"skipped":["odd: unknown target kind"],"skipped_count":0,"created_ci":1,"created_link":1}`
			}
			return 200, `{"applied":false,"proposed":[{"target_key":"web-01","ci_key":"host:web-01","type":"host","existing_ci":true},{"target_key":"pg-main","ci_key":"db:pg-main","type":"database"}],"skipped":["odd: unknown target kind"],"skipped_count":0,"created_ci":0,"created_link":0}`
		default:
			return 500, `{"error":"unexpected ` + r.Method + ` ` + r.URL.Path + `"}`
		}
	})

	// ci list
	out, err := captureStdout(t, func() error { return runCMDB([]string{"ci", "list", "--type", "service", "--status", "all"}) })
	if err != nil || !strings.Contains(out, "service:pay") || !strings.Contains(out, "KEY") {
		t.Errorf("ci list: out=%q err=%v", out, err)
	}
	last := (*calls)[len(*calls)-1]
	if last.Path != "/api/cmdb/cis" || !strings.Contains(last.Query, "type=service") || !strings.Contains(last.Query, "status=all") {
		t.Errorf("ci list request = %+v", last)
	}

	// ci show
	out, err = captureStdout(t, func() error { return runCMDB([]string{"ci", "show", "service:pay"}) })
	if err != nil || !strings.Contains(out, "key:       service:pay") || !strings.Contains(out, "rev:       2") || !strings.Contains(out, "LINKS") || !strings.Contains(out, "web-01") {
		t.Errorf("ci show: out=%q err=%v", out, err)
	}

	// ci show --json prints raw JSON
	out, err = captureStdout(t, func() error { return runCMDB([]string{"ci", "show", "service:pay", "--json"}) })
	if err != nil || !strings.Contains(out, `"key": "service:pay"`) {
		t.Errorf("ci show --json: out=%q err=%v", out, err)
	}

	// search
	out, err = captureStdout(t, func() error {
		return runCMDB([]string{"search", "pay", "--label", "tier:core", "--limit", "5"})
	})
	if err != nil || !strings.Contains(out, "service:pay") {
		t.Errorf("search: out=%q err=%v", out, err)
	}
	last = (*calls)[len(*calls)-1]
	if !strings.Contains(last.Query, "q=pay") || !strings.Contains(last.Query, "label=tier%3Acore") || !strings.Contains(last.Query, "limit=5") {
		t.Errorf("search request = %+v", last)
	}

	// rel list / link list
	out, err = captureStdout(t, func() error { return runCMDB([]string{"rel", "list", "--ci", "service:pay", "--rel", "runs_on"}) })
	if err != nil || !strings.Contains(out, "runs_on") {
		t.Errorf("rel list: out=%q err=%v", out, err)
	}
	last = (*calls)[len(*calls)-1]
	if !strings.Contains(last.Query, "ci=service%3Apay") || !strings.Contains(last.Query, "rel=runs_on") {
		t.Errorf("rel list request = %+v", last)
	}
	out, err = captureStdout(t, func() error {
		return runCMDB([]string{"link", "list", "--ref-kind", "access_target", "--ref", "web-01"})
	})
	if err != nil || !strings.Contains(out, "web-01") {
		t.Errorf("link list: out=%q err=%v", out, err)
	}
	last = (*calls)[len(*calls)-1]
	if !strings.Contains(last.Query, "ref_kind=access_target") || !strings.Contains(last.Query, "ref_key=web-01") {
		t.Errorf("link list request = %+v", last)
	}

	// neighbors
	out, err = captureStdout(t, func() error { return runCMDB([]string{"neighbors", "service:pay", "--depth", "2", "--rel", "runs_on"}) })
	if err != nil || !strings.Contains(out, "neighbors of service:pay: nodes=2 edges=1") || !strings.Contains(out, "host:h1") {
		t.Errorf("neighbors: out=%q err=%v", out, err)
	}
	last = (*calls)[len(*calls)-1]
	if !strings.Contains(last.Query, "depth=2") || !strings.Contains(last.Query, "rel=runs_on") {
		t.Errorf("neighbors request = %+v", last)
	}

	// context (human + json)
	out, err = captureStdout(t, func() error { return runCMDB([]string{"context", "service:pay"}) })
	if err != nil {
		t.Fatalf("context: %v", err)
	}
	for _, want := range []string{"CI service:pay", "TARGETS", "10.0.0.1:22", "DOCS", "doc:rb", "Runbook", "NEIGHBORS", "EVENTS", "ci_created"} {
		if !strings.Contains(out, want) {
			t.Errorf("context output missing %q:\n%s", want, out)
		}
	}
	out, err = captureStdout(t, func() error { return runCMDB([]string{"context", "service:pay", "--json"}) })
	if err != nil || !strings.Contains(out, `"recent_events"`) {
		t.Errorf("context --json: out=%q err=%v", out, err)
	}

	// events
	out, err = captureStdout(t, func() error { return runCMDB([]string{"events", "service:pay", "--limit", "3"}) })
	if err != nil || !strings.Contains(out, "ci_updated") || !strings.Contains(out, "bob") {
		t.Errorf("events: out=%q err=%v", out, err)
	}
	last = (*calls)[len(*calls)-1]
	if !strings.Contains(last.Query, "limit=3") {
		t.Errorf("events request = %+v", last)
	}

	// seed dry-run: plan rows with ACTION CI TARGET REASON
	out, err = captureStdout(t, func() error { return runCMDB([]string{"seed"}) })
	if err != nil {
		t.Fatalf("seed dry-run: %v", err)
	}
	for _, want := range []string{"ACTION", "CI", "TARGET", "REASON", "create", "db:pg-main", "link", "host:web-01", "skip", "unknown target kind"} {
		if !strings.Contains(out, want) {
			t.Errorf("seed dry-run output missing %q:\n%s", want, out)
		}
	}
	// seed --apply: summary line
	out, err = captureStdout(t, func() error { return runCMDB([]string{"seed", "--apply"}) })
	if err != nil || !strings.Contains(out, "created_ci=1 created_link=1 skipped=1") {
		t.Errorf("seed --apply: out=%q err=%v", out, err)
	}
	last = (*calls)[len(*calls)-1]
	if last.Path != "/api/cmdb/seed" || !strings.Contains(last.Body, `"apply":true`) {
		t.Errorf("seed apply request = %+v", last)
	}

	// --json passes the raw body through
	out, err = captureStdout(t, func() error { return runCMDB([]string{"search", "pay", "--json"}) })
	if err != nil || !strings.Contains(out, `"truncated": false`) {
		t.Errorf("search --json: out=%q err=%v", out, err)
	}
}

func mustReadBody(r *http.Request) string {
	raw, _ := io.ReadAll(r.Body)
	return string(raw)
}

// A3：access target list 的过滤参数透传，add --ci 在请求体里带 ci_key。
func TestAccessTargetCLIListFiltersAndAddCI(t *testing.T) {
	calls, _ := setupCMDBFakeGateway(t, func(r *http.Request) (int, string) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/access/targets":
			return 200, `{"items":[{"key":"web-01","kind":"ssh","name":"Web 01","address":"10.0.0.1","port":22,"enabled":true}]}`
		case r.Method == http.MethodPost && r.URL.Path == "/api/access/targets":
			return 201, `{"key":"db-01","kind":"db","address":"10.0.0.2","port":5432,"enabled":true}`
		default:
			return 404, `{"error":"unexpected"}`
		}
	})

	out, err := captureStdout(t, func() error {
		return runAccessTarget([]string{"list", "--ci", "service:payment-api", "--project", "pay", "--env", "prod", "--kind", "ssh", "--q", "web", "--json"})
	})
	if err != nil {
		t.Fatalf("access target list: %v", err)
	}
	if !strings.Contains(out, "web-01") {
		t.Fatalf("list output = %q", out)
	}
	if len(*calls) != 1 || (*calls)[0].Method != http.MethodGet || (*calls)[0].Path != "/api/access/targets" {
		t.Fatalf("calls = %+v", *calls)
	}
	q, err := url.ParseQuery((*calls)[0].Query)
	if err != nil {
		t.Fatalf("query %q: %v", (*calls)[0].Query, err)
	}
	for k, want := range map[string]string{"ci": "service:payment-api", "project": "pay", "env": "prod", "kind": "ssh", "q": "web"} {
		if q.Get(k) != want {
			t.Errorf("query %s = %q, want %q (raw %q)", k, q.Get(k), want, (*calls)[0].Query)
		}
	}

	// 不带过滤参数时不发查询串（与 0.8 之前一致）
	if _, err := captureStdout(t, func() error { return runAccessTarget([]string{"list", "--json"}) }); err != nil {
		t.Fatalf("access target list (no filters): %v", err)
	}
	if (*calls)[1].Query != "" {
		t.Errorf("no-filter list sent query %q", (*calls)[1].Query)
	}

	// add --ci carries ci_key in the POST body
	if _, err := captureStdout(t, func() error {
		return runAccessTarget([]string{"add", "--key", "db-01", "--kind", "db", "--address", "10.0.0.2", "--ci", "service:payment-api"})
	}); err != nil {
		t.Fatalf("access target add --ci: %v", err)
	}
	body := decodeCLIBody(t, (*calls)[2].Body)
	if body["ci_key"] != "service:payment-api" {
		t.Errorf("add body ci_key = %v (body %v)", body["ci_key"], body)
	}
}

func TestCMDBCLIExport(t *testing.T) {
	calls, _ := setupCMDBFakeGateway(t, func(r *http.Request) (int, string) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/cmdb/export" {
			return 200, `{"cis":[{"key":"service:pay","type":"service","status":"active","rev":1},{"key":"service:old","type":"service","status":"retired","rev":2}],"rels":[{"from_key":"service:pay","rel":"depends_on","to_key":"host:web-01"}],"links":[{"ci_key":"service:pay","ref_kind":"access_target","ref_key":"web-01"}]}`
		}
		return 404, `{"error":"unexpected"}`
	})

	out, err := captureStdout(t, func() error { return runCMDB([]string{"export"}) })
	if err != nil {
		t.Fatalf("cmdb export: %v", err)
	}
	for _, want := range []string{`"cis"`, `"service:old"`, `"retired"`, `"rels"`, `"depends_on"`, `"links"`, `"access_target"`} {
		if !strings.Contains(out, want) {
			t.Errorf("export output missing %q:\n%s", want, out)
		}
	}
	if len(*calls) != 1 || (*calls)[0].Method != http.MethodGet || (*calls)[0].Path != "/api/cmdb/export" {
		t.Fatalf("export request = %+v", *calls)
	}

	if out, err := captureStdout(t, func() error { return runCMDB([]string{"export", "--format", "json"}) }); err != nil || !strings.Contains(out, `"cis"`) {
		t.Errorf("export --format json: out=%q err=%v", out, err)
	}
	if err := runCMDB([]string{"export", "--format", "yaml"}); err == nil || !strings.Contains(err.Error(), "json") {
		t.Errorf("export --format yaml: err=%v, want unsupported format error", err)
	}
}
