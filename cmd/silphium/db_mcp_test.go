package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/dbtool"
)

func dbMCPTestClient(t *testing.T, h http.HandlerFunc) *dbtool.Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return dbtool.NewClient(srv.URL, "gw-token", dbtool.TraceFromEnv(dbtool.ActorMCP))
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}

func TestDBMCPToolsListAndInitialize(t *testing.T) {
	client := dbMCPTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
	})
	resp, ok := handleDBMCPLine(context.Background(), client, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if !ok || resp.Error != nil {
		t.Fatalf("initialize resp = %+v", resp)
	}
	raw, _ := json.Marshal(resp)
	for _, want := range []string{`"silphium-db"`, `"protocolVersion":"2025-03-26"`, `"tools"`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("initialize missing %s: %s", want, raw)
		}
	}

	resp, ok = handleDBMCPLine(context.Background(), client, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if !ok || resp.Error != nil {
		t.Fatalf("tools/list resp = %+v", resp)
	}
	var result struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(mustJSON(t, resp.Result), &result); err != nil {
		t.Fatalf("tools/list unmarshal: %v", err)
	}
	if len(result.Tools) != 2 || result.Tools[0].Name != "db_list" || result.Tools[1].Name != "db_query" {
		names := make([]string, 0, len(result.Tools))
		for _, tool := range result.Tools {
			names = append(names, tool.Name)
		}
		t.Fatalf("tools = %v, want only db_list and db_query", names)
	}
}

func TestDBMCPDBListRequestShape(t *testing.T) {
	var gotMethod, gotPath, gotQuery, gotToken, gotActor, gotTrace string
	client := dbMCPTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotQuery = r.Method, r.URL.Path, r.URL.RawQuery
		gotToken = r.Header.Get("X-Silphium-Token")
		gotActor = r.Header.Get("X-Silphium-Actor")
		gotTrace = r.Header.Get("X-Silphium-Trace")
		_, _ = io.WriteString(w, `{"items":[{"ci_key":"db:orders-prod","name":"订单库","engine":"postgres","target":"10.0.0.5:5432","database":"orders","username":"app","secret_configured":true,"target_key":"db:orders-prod","ready":true}],"truncated":false}`)
	})
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "db_list", "arguments": map[string]any{"q": "orders", "status": "active", "limit": 10}},
	})
	resp, ok := handleDBMCPLine(context.Background(), client, string(body))
	if !ok || resp.Error != nil {
		t.Fatalf("resp = %+v", resp)
	}
	raw, _ := json.Marshal(resp)
	if strings.Contains(string(raw), `"isError":true`) {
		t.Fatalf("db_list returned error: %s", raw)
	}
	if gotMethod != http.MethodGet || gotPath != "/api/access/databases" {
		t.Fatalf("request = %s %s", gotMethod, gotPath)
	}
	if !strings.Contains(gotQuery, "q=orders") || !strings.Contains(gotQuery, "status=active") || !strings.Contains(gotQuery, "limit=10") {
		t.Fatalf("query = %q", gotQuery)
	}
	if gotToken != "gw-token" || gotActor != dbtool.ActorMCP || !strings.Contains(gotTrace, `"actor":"silphium-db-mcp"`) {
		t.Fatalf("headers token=%q actor=%q trace=%q", gotToken, gotActor, gotTrace)
	}
	if !strings.Contains(string(raw), `db:orders-prod`) {
		t.Fatalf("tool text missing item: %s", raw)
	}
}

func TestDBMCPDBQueryRequestShapeAndPendingApproval(t *testing.T) {
	var gotBody map[string]any
	client := dbMCPTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/access/exec" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = io.WriteString(w, `{"session":{"key":"as_1","status":"closed","started_at":"2026-01-01T00:00:00Z","ended_at":"2026-01-01T00:00:00.125Z"},"exit_code":0,"db":{"engine":"sqlite","columns":["n"],"rows":[["1"]],"row_count":1}}`)
	})
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "db_query", "arguments": map[string]any{"ci": "db:orders-prod", "sql": "select 1", "timeout_sec": 30}},
	})
	resp, ok := handleDBMCPLine(context.Background(), client, string(body))
	if !ok || resp.Error != nil {
		t.Fatalf("resp = %+v", resp)
	}
	if gotBody["ci"] != "db:orders-prod" || gotBody["query"] != "select 1" || gotBody["timeout_sec"] != float64(30) {
		t.Fatalf("request body = %v", gotBody)
	}
	if _, hasTarget := gotBody["target"]; hasTarget {
		t.Fatalf("ci-mode query must not send target: %v", gotBody)
	}
	raw, _ := json.Marshal(resp)
	if !strings.Contains(string(raw), "row_count") || !strings.Contains(string(raw), `"isError":false`) {
		t.Fatalf("db_query resp = %s", raw)
	}

	// Approval rejected: gateway returns error + kind + session; the MCP text
	// keeps all three and never claims success.
	rejectClient := dbMCPTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"error":"access 审批被拒绝","kind":"approval_rejected","session":{"key":"as_2","status":"closed"}}`)
	})
	resp, ok = handleDBMCPLine(context.Background(), rejectClient, string(body))
	if !ok {
		t.Fatal("expected a response")
	}
	raw, _ = json.Marshal(resp)
	for _, want := range []string{`"isError":true`, `approval_rejected`, `as_2`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("rejected resp missing %s: %s", want, raw)
		}
	}

	// Argument validation never reaches the gateway.
	var called bool
	strictClient := dbMCPTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		called = true
	})
	bad, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "db_query", "arguments": map[string]any{"ci": "db:x"}},
	})
	resp, _ = handleDBMCPLine(context.Background(), strictClient, string(bad))
	raw, _ = json.Marshal(resp)
	if called || !strings.Contains(string(raw), `"isError":true`) {
		t.Fatalf("missing sql: called=%v resp=%s", called, raw)
	}
	badList, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": "db_list", "arguments": map[string]any{"status": "weird"}},
	})
	resp, _ = handleDBMCPLine(context.Background(), strictClient, string(badList))
	raw, _ = json.Marshal(resp)
	if called || !strings.Contains(string(raw), `"isError":true`) {
		t.Fatalf("bad status: called=%v resp=%s", called, raw)
	}
}
