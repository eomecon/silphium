package dbtool

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClientRequestShapes(t *testing.T) {
	var gotMethod, gotPath, gotQuery, gotToken, gotActor, gotTrace string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotQuery = r.Method, r.URL.Path, r.URL.RawQuery
		gotToken = r.Header.Get("X-Silphium-Token")
		gotActor = r.Header.Get("X-Silphium-Actor")
		gotTrace = r.Header.Get("X-Silphium-Trace")
		if r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			_, _ = io.WriteString(w, `{"session":{"key":"as_1","status":"closed"},"exit_code":0,"db":{"engine":"sqlite","columns":["n"],"rows":[["1"]],"row_count":1}}`)
			return
		}
		_, _ = io.WriteString(w, `{"items":[{"ci_key":"db:orders-prod","engine":"postgres","target":"10.0.0.5:5432","secret_configured":true,"target_key":"db:orders-prod","ready":true}],"truncated":false}`)
	}))
	defer srv.Close()

	client := NewClient(srv.URL+"/", "tok", Trace{Actor: ActorCLI, SessionID: "s1"})
	raw, list, err := client.List(context.Background(), "orders", "active", 10)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if gotMethod != http.MethodGet || gotPath != "/api/access/databases" {
		t.Fatalf("list request = %s %s", gotMethod, gotPath)
	}
	if !strings.Contains(gotQuery, "q=orders") || !strings.Contains(gotQuery, "status=active") || !strings.Contains(gotQuery, "limit=10") {
		t.Fatalf("list query = %q", gotQuery)
	}
	if gotToken != "tok" || gotActor != ActorCLI || !strings.Contains(gotTrace, `"session_id":"s1"`) {
		t.Fatalf("headers token=%q actor=%q trace=%q", gotToken, gotActor, gotTrace)
	}
	if len(list.Items) != 1 || !strings.Contains(string(raw), `"ci_key":"db:orders-prod"`) {
		t.Fatalf("list = %+v raw=%s", list, raw)
	}

	raw, res, err := client.Query(context.Background(), "db:orders-prod", "select 1", 30)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/api/access/exec" {
		t.Fatalf("query request = %s %s", gotMethod, gotPath)
	}
	if gotBody["ci"] != "db:orders-prod" || gotBody["query"] != "select 1" || gotBody["timeout_sec"] != float64(30) {
		t.Fatalf("query body = %v", gotBody)
	}
	if _, has := gotBody["target"]; has {
		t.Fatalf("query body must not carry target: %v", gotBody)
	}
	if res.DB == nil || res.DB.RowCount != 1 || !strings.Contains(string(raw), `"row_count":1`) {
		t.Fatalf("result = %+v raw=%s", res, raw)
	}
}

func TestClientErrorMapping(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGatewayTimeout)
		_, _ = io.WriteString(w, `{"error":"access 审批等待超时","kind":"timeout","session":{"key":"as_9","status":"cancelled"}}`)
	}))
	defer srv.Close()
	client := NewClient(srv.URL, "", Trace{Actor: ActorCLI})
	_, _, err := client.Query(context.Background(), "db:x", "delete from t", 0)
	if err == nil {
		t.Fatal("expected error")
	}
	if !IsAPIError(err) {
		t.Fatalf("err = %v, want APIError", err)
	}
	apiErr := err.(*APIError)
	if apiErr.Status != http.StatusGatewayTimeout || apiErr.Kind != "timeout" ||
		apiErr.Session == nil || apiErr.Session.Key != "as_9" || apiErr.Session.Status != "cancelled" {
		t.Fatalf("apiErr = %+v session=%+v", apiErr, apiErr.Session)
	}
}

func TestNewGatewayClientReadsConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".silphium")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "[gateway]\nurl = \"http://127.0.0.1:29999\"\ntoken = \"cfg-token\"\n"
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := NewGatewayClient("", Trace{Actor: ActorCLI})
	if err != nil {
		t.Fatalf("NewGatewayClient: %v", err)
	}
	if client.BaseURL != "http://127.0.0.1:29999" || client.Token != "cfg-token" {
		t.Fatalf("client = %+v", client)
	}
	overridden, err := NewGatewayClient("http://127.0.0.1:1", Trace{})
	if err != nil {
		t.Fatal(err)
	}
	if overridden.BaseURL != "http://127.0.0.1:1" || overridden.Trace.Actor != ActorCLI || overridden.HTTP.Timeout != 0 {
		t.Fatalf("overridden = %+v", overridden)
	}
}

func TestTraceFromEnv(t *testing.T) {
	t.Setenv("SILPHIUM_ACTOR", `{"bot_key":"bot-x","session_id":"s2","turn_id":"t2"}`)
	trace := TraceFromEnv(ActorMCP)
	if trace.Actor != "bot-x" || trace.SessionID != "s2" || trace.TurnID != "t2" {
		t.Fatalf("trace = %+v", trace)
	}
	t.Setenv("SILPHIUM_ACTOR", `not-json`)
	trace = TraceFromEnv(ActorCLI)
	if trace.Actor != ActorCLI || trace.SessionID != "" {
		t.Fatalf("trace = %+v", trace)
	}
	t.Setenv("SILPHIUM_ACTOR", "")
	if trace := TraceFromEnv(ActorMCP); trace.Actor != ActorMCP {
		t.Fatalf("trace = %+v", trace)
	}
}

func withFakeClient(t *testing.T, srv *httptest.Server) {
	t.Helper()
	prev := newClient
	newClient = func(string, Trace) (*Client, error) {
		return NewClient(srv.URL, "tok", Trace{Actor: ActorCLI}), nil
	}
	t.Cleanup(func() { newClient = prev })
}

func TestRunListTableAndJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"items":[
			{"ci_key":"db:orders-prod","name":"订单库","engine":"postgres","target":"10.0.0.5:5432","database":"orders","username":"app","secret_configured":true,"target_key":"db:orders-prod","ready":true},
			{"ci_key":"db:local","name":"本地","engine":"sqlite","target":"/tmp/a.db","database":"/tmp/a.db","secret_configured":false,"target_key":"db:local","ready":false,"problem":"缺少 attr address"}
		],"truncated":false}`)
	}))
	defer srv.Close()
	withFakeClient(t, srv)

	var out, errOut bytes.Buffer
	if err := Run(context.Background(), []string{"list"}, Streams{Out: &out, Err: &errOut}); err != nil {
		t.Fatalf("list: %v", err)
	}
	text := out.String()
	for _, want := range []string{"CI", "名称", "引擎", "目标", "库", "用户名", "密钥", "状态",
		"db:orders-prod", "订单库", "postgres", "10.0.0.5:5432", "orders", "app", "已配置", "就绪",
		"db:local", "无", "问题：缺少 attr address"} {
		if !strings.Contains(text, want) {
			t.Fatalf("list output missing %q:\n%s", want, text)
		}
	}

	out.Reset()
	if err := Run(context.Background(), []string{"list", "--json"}, Streams{Out: &out, Err: &errOut}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"ci_key":"db:orders-prod"`) {
		t.Fatalf("json output = %s", out.String())
	}
}

func TestRunQueryRenderingAndErrors(t *testing.T) {
	cliResult := `{"session":{"key":"as_1","status":"closed","started_at":"2026-01-01T00:00:00Z","ended_at":"2026-01-01T00:00:00.125Z"},"exit_code":0,"db":{"engine":"sqlite","columns":["id","name"],"rows":[["1","a"],["2",null]],"row_count":5,"truncated":true}}`
	affectedResult := `{"session":{"key":"as_2","status":"closed","started_at":"2026-01-01T00:00:00Z","ended_at":"2026-01-01T00:00:00.002Z"},"exit_code":0,"db":{"engine":"mysql","row_count":0,"affected_rows":3,"command_tag":"OK"}}`
	var mode string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		switch mode {
		case "rows":
			_, _ = io.WriteString(w, cliResult)
		case "affected":
			_, _ = io.WriteString(w, affectedResult)
		default:
			w.WriteHeader(http.StatusGatewayTimeout)
			_, _ = io.WriteString(w, `{"error":"access 审批等待超时","kind":"timeout","session":{"key":"as_9","status":"cancelled"}}`)
		}
	}))
	defer srv.Close()
	withFakeClient(t, srv)

	var out, errOut bytes.Buffer
	mode = "rows"
	if err := Run(context.Background(), []string{"query", "db:local", "--sql", "select * from t"}, Streams{Out: &out, Err: &errOut}); err != nil {
		t.Fatalf("query rows: %v", err)
	}
	if gotBody["ci"] != "db:local" || gotBody["query"] != "select * from t" {
		t.Fatalf("body = %v", gotBody)
	}
	if _, has := gotBody["timeout_sec"]; has {
		t.Fatalf("timeout_sec should be omitted when zero: %v", gotBody)
	}
	if !strings.Contains(errOut.String(), "若语句需要审批，将在 /ui/access 等待批准（最长 5 分钟）") {
		t.Fatalf("approval hint missing: %q", errOut.String())
	}
	text := out.String()
	for _, want := range []string{"id", "name", "1", "a", "NULL", "2 行（共 5 行）", "耗时 125 ms", "session as_1", "已截断"} {
		if !strings.Contains(text, want) {
			t.Fatalf("rows output missing %q:\n%s", want, text)
		}
	}

	out.Reset()
	mode = "affected"
	if err := Run(context.Background(), []string{"query", "db:local", "--sql", "update t set a = 1", "--timeout-sec", "30", "--json"}, Streams{Out: &out, Err: &errOut}); err != nil {
		t.Fatalf("query json: %v", err)
	}
	if gotBody["timeout_sec"] != float64(30) {
		t.Fatalf("body = %v", gotBody)
	}
	if !strings.Contains(out.String(), `"affected_rows":3`) {
		t.Fatalf("json output = %s", out.String())
	}

	out.Reset()
	if err := Run(context.Background(), []string{"query", "db:local", "--sql", "update t set a = 1"}, Streams{Out: &out, Err: &errOut}); err != nil {
		t.Fatalf("query affected: %v", err)
	}
	if !strings.Contains(out.String(), "影响 3 行 · session as_2") {
		t.Fatalf("affected output = %q", out.String())
	}

	out.Reset()
	mode = "error"
	err := Run(context.Background(), []string{"query", "db:local", "--sql", "delete from t"}, Streams{Out: &out, Err: &errOut})
	if err == nil {
		t.Fatal("approval timeout should return an error")
	}
	msg := err.Error()
	for _, want := range []string{"error: access 审批等待超时", "kind: timeout", "session: as_9 (status cancelled)"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error missing %q: %q", want, msg)
		}
	}

	if err := Run(context.Background(), []string{"query", "db:local"}, Streams{Out: &out, Err: &errOut}); err == nil {
		t.Fatal("missing --sql should fail")
	}
	if err := Run(context.Background(), []string{"bogus"}, Streams{Out: &out, Err: &errOut}); err == nil {
		t.Fatal("unknown subcommand should fail")
	}
}
