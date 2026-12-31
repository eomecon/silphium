package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/access"
)

func TestCMDBMCPToolsAreReadOnly(t *testing.T) {
	tools := cmdbMCPTools()
	want := map[string]bool{"cmdb_search": true, "cmdb_get": true, "cmdb_neighbors": true, "cmdb_context": true}
	names := map[string]bool{}
	for _, tool := range tools {
		name, _ := tool["name"].(string)
		names[name] = true
		lower := strings.ToLower(name)
		for _, bad := range []string{"add", "create", "update", "set", "delete", "remove", "retire", "restore", "seed", "write"} {
			if strings.Contains(lower, bad) {
				t.Fatalf("MCP must not expose write tool %s", name)
			}
		}
	}
	for name := range want {
		if !names[name] {
			t.Errorf("missing tool %s in %v", name, names)
		}
	}
	if len(names) != len(want) {
		t.Errorf("unexpected extra tools: %v", names)
	}
}

func TestCMDBMCPProxyAndValidation(t *testing.T) {
	var gotPath, gotQuery, gotToken string
	var hits int
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotToken = r.Header.Get("X-Silphium-Token")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/context"):
			_, _ = w.Write([]byte(`{"ci":{"key":"service:pay"},"targets":[],"docs":[],"recent_events":[]}`))
		case strings.Contains(r.URL.Path, "/neighbors"):
			_, _ = w.Write([]byte(`{"root":"service:pay","nodes":[],"edges":[],"truncated":false}`))
		case strings.HasPrefix(r.URL.Path, "/api/cmdb/cis/"):
			_, _ = w.Write([]byte(`{"ci":{"key":"service:pay"},"links":[]}`))
		default:
			_, _ = w.Write([]byte(`{"items":[{"key":"service:pay"}],"truncated":false}`))
		}
	}))
	defer gateway.Close()
	client := newAccessGatewayClientForConfig(access.TraceContext{Actor: "mcp"}, gateway.URL, "tok-cmdb")
	ctx := context.Background()

	resp, respond := handleCMDBMCPLine(ctx, client, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if !respond || resp.Error != nil {
		t.Fatalf("initialize: %+v", resp)
	}
	raw, _ := json.Marshal(resp.Result)
	if !strings.Contains(string(raw), `"name":"silphium-cmdb"`) || !strings.Contains(string(raw), "cmdb_context") {
		t.Fatalf("initialize result = %s", raw)
	}

	resp, _ = handleCMDBMCPLine(ctx, client, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	raw, _ = json.Marshal(resp.Result)
	for _, name := range []string{"cmdb_search", "cmdb_get", "cmdb_neighbors", "cmdb_context"} {
		if !strings.Contains(string(raw), name) {
			t.Errorf("tools/list missing %s", name)
		}
	}

	// cmdb_search: filters become query parameters; zero values are omitted.
	resp, _ = handleCMDBMCPLine(ctx, client,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"cmdb_search","arguments":{"q":"payment","type":"service","label":"tier:core","status":"all","limit":5,"env":""}}}`)
	if resp.Error != nil {
		t.Fatalf("cmdb_search error: %+v", resp.Error)
	}
	result, _ := json.Marshal(resp.Result)
	if !strings.Contains(string(result), `"isError":false`) || !strings.Contains(string(result), "service:pay") {
		t.Fatalf("cmdb_search result = %s", result)
	}
	if gotPath != "/api/cmdb/cis" {
		t.Errorf("search path = %q", gotPath)
	}
	for _, kv := range []string{"q=payment", "type=service", "label=tier%3Acore", "status=all", "limit=5"} {
		if !strings.Contains(gotQuery, kv) {
			t.Errorf("search query %q missing %q", gotQuery, kv)
		}
	}
	if strings.Contains(gotQuery, "env=") {
		t.Errorf("empty env should be omitted: %q", gotQuery)
	}
	if gotToken != "tok-cmdb" {
		t.Errorf("token = %q", gotToken)
	}

	// cmdb_get
	resp, _ = handleCMDBMCPLine(ctx, client, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"cmdb_get","arguments":{"key":"service:pay"}}}`)
	if resp.Error != nil || gotPath != "/api/cmdb/cis/service:pay" {
		t.Errorf("cmdb_get path = %q resp=%+v", gotPath, resp.Error)
	}

	// cmdb_neighbors with depth/rel/limit
	resp, _ = handleCMDBMCPLine(ctx, client, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"cmdb_neighbors","arguments":{"key":"service:pay","depth":2,"rel":"depends_on","limit":50}}}`)
	if resp.Error != nil || gotPath != "/api/cmdb/cis/service:pay/neighbors" {
		t.Errorf("neighbors path = %q err=%+v", gotPath, resp.Error)
	}
	for _, kv := range []string{"depth=2", "rel=depends_on", "limit=50"} {
		if !strings.Contains(gotQuery, kv) {
			t.Errorf("neighbors query %q missing %q", gotQuery, kv)
		}
	}

	// cmdb_context
	resp, _ = handleCMDBMCPLine(ctx, client, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"cmdb_context","arguments":{"key":"service:pay"}}}`)
	if resp.Error != nil || gotPath != "/api/cmdb/cis/service:pay/context" {
		t.Errorf("context path = %q err=%+v", gotPath, resp.Error)
	}

	// MCP-layer validation: rejected before any gateway call.
	before := hits
	for _, line := range []string{
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"cmdb_neighbors","arguments":{"key":"service:pay","depth":3}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"cmdb_search","arguments":{"limit":500}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"cmdb_search","arguments":{"q":42}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"cmdb_get","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"cmdb_search","arguments":{"bogus":"x"}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"cmdb_delete","arguments":{}}}`,
	} {
		resp, respond := handleCMDBMCPLine(ctx, client, line)
		if !respond || resp.Error != nil {
			t.Errorf("validation should be a tool error result, not JSON-RPC error: %s → %+v", line, resp)
			continue
		}
		raw, _ := json.Marshal(resp.Result)
		if !strings.Contains(string(raw), `"isError":true`) {
			t.Errorf("%s should be isError:true, got %s", line, raw)
		}
	}
	if hits != before {
		t.Errorf("validation failures reached the gateway %d time(s)", hits-before)
	}

	// unknown method still yields JSON-RPC error; notifications get no response.
	resp, respond = handleCMDBMCPLine(ctx, client, `{"jsonrpc":"2.0","id":13,"method":"nope"}`)
	if !respond || resp.Error == nil {
		t.Errorf("unknown method should be JSON-RPC error: %+v", resp)
	}
	if _, respond := handleCMDBMCPLine(ctx, client, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); respond {
		t.Errorf("notification must not get a response")
	}
}

func TestCMDBMCPGatewayErrorBecomesToolError(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"cmdb: not found: ci service:nope","kind":"not_found"}`))
	}))
	defer gateway.Close()
	client := newAccessGatewayClientForConfig(access.TraceContext{Actor: "mcp"}, gateway.URL, "")
	resp, _ := handleCMDBMCPLine(context.Background(), client,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"cmdb_context","arguments":{"key":"service:nope"}}}`)
	if resp.Error != nil {
		t.Fatalf("gateway errors must be tool results, got JSON-RPC error %+v", resp.Error)
	}
	raw, _ := json.Marshal(resp.Result)
	if !strings.Contains(string(raw), `"isError":true`) || !strings.Contains(string(raw), "not found") {
		t.Errorf("error result = %s", raw)
	}
}

func TestAccessMCPListTargetsFilters(t *testing.T) {
	var gotPath, gotQuery string
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer gateway.Close()
	client := newAccessGatewayClientForConfig(access.TraceContext{Actor: "mcp"}, gateway.URL, "")
	ctx := context.Background()

	resp, _ := handleAccessMCPLine(ctx, client,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"access_list_targets","arguments":{"ci":"service:pay","kind":"ssh","q":"web"}}}`)
	if resp.Error != nil {
		t.Fatalf("access_list_targets error: %+v", resp.Error)
	}
	if gotPath != "/api/access/targets" {
		t.Errorf("path = %q", gotPath)
	}
	for _, kv := range []string{"ci=service%3Apay", "kind=ssh", "q=web"} {
		if !strings.Contains(gotQuery, kv) {
			t.Errorf("query %q missing %q", gotQuery, kv)
		}
	}
	// no args → no query string (old behaviour)
	gotQuery = "unset"
	_, _ = handleAccessMCPLine(ctx, client,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"access_list_targets","arguments":{}}}`)
	if gotQuery != "" {
		t.Errorf("no-arg list should have empty query, got %q", gotQuery)
	}
	// unknown argument rejected before the gateway
	gotQuery = "unset"
	resp, _ = handleAccessMCPLine(ctx, client,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"access_list_targets","arguments":{"bogus":"x"}}}`)
	raw, _ := json.Marshal(resp.Result)
	if !strings.Contains(string(raw), `"isError":true`) || gotQuery != "unset" {
		t.Errorf("unknown arg: result=%s query=%q", raw, gotQuery)
	}
}

func TestCMDBAttrParsingAndKVList(t *testing.T) {
	if v := parseCMDBAttrValue("8080"); v != float64(8080) {
		t.Errorf("number attr = %v (%T)", v, v)
	}
	if v := parseCMDBAttrValue("true"); v != true {
		t.Errorf("bool attr = %v (%T)", v, v)
	}
	if v := parseCMDBAttrValue(`"quoted"`); v != "quoted" {
		t.Errorf("quoted attr = %v (%T)", v, v)
	}
	if v := parseCMDBAttrValue("10.0.0.1"); v != "10.0.0.1" {
		t.Errorf("plain string attr = %v (%T)", v, v)
	}
	if v := parseCMDBAttrValue("[1,2]"); v != "[1,2]" {
		t.Errorf("array-like attr stays string, got %v (%T)", v, v)
	}
	var labels cmdbKVList
	if err := labels.Set("tier=core"); err != nil {
		t.Fatal(err)
	}
	if err := labels.Set("team:pay"); err != nil {
		t.Fatal(err)
	}
	if err := labels.Set("novalue"); err == nil {
		t.Errorf("Set without separator should fail")
	}
	got := labels.labels()
	if got["tier"] != "core" || got["team"] != "pay" || len(got) != 2 {
		t.Errorf("labels = %v", got)
	}
	var attrs cmdbKVList
	_ = attrs.Set("port=5432")
	_ = attrs.Set("tls=true")
	_ = attrs.Set("address=10.0.0.1")
	a := attrs.attrs()
	if a["port"] != float64(5432) || a["tls"] != true || a["address"] != "10.0.0.1" {
		t.Errorf("attrs = %v", a)
	}
}
