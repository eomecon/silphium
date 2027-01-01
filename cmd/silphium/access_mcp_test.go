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

func TestAccessMCPToolsExcludeApprovalAndTrust(t *testing.T) {
	tools := accessMCPTools()
	names := map[string]bool{}
	for _, tool := range tools {
		if name, ok := tool["name"].(string); ok {
			names[name] = true
		}
	}
	for _, want := range []string{"access_list_targets", "access_exec", "access_session_get", "access_session_events"} {
		if !names[want] {
			t.Fatalf("missing tool %s in %v", want, names)
		}
	}
	for name := range names {
		lower := strings.ToLower(name)
		if strings.Contains(lower, "approve") || strings.Contains(lower, "reject") || strings.Contains(lower, "trust") {
			t.Fatalf("MCP must not expose human-only mutation tool %s", name)
		}
	}
}

func TestAccessMCPInitializeAndExecProxy(t *testing.T) {
	var gotPath, gotToken, gotTrace, gotActor string
	var gotBody map[string]any
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotToken = r.Header.Get("X-Silphium-Token")
		gotTrace = r.Header.Get("X-Silphium-Trace")
		gotActor = r.Header.Get("X-Silphium-Actor")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"session":{"key":"as_1","status":"closed"},"stdout":"ok","exit_code":0}`))
	}))
	defer gateway.Close()

	client := newAccessGatewayClientForConfig(access.TraceContext{
		Actor: "mcp", SessionID: "trace-s1", TurnID: "trace-t1",
	}, gateway.URL, "tok123")
	ctx := context.Background()

	resp, respond := handleAccessMCPLine(ctx, client, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if !respond {
		t.Fatal("initialize should respond")
	}
	raw, _ := json.Marshal(resp.Result)
	if !strings.Contains(string(raw), `"name":"silphium-access"`) || !strings.Contains(string(raw), "human-only") {
		t.Fatalf("initialize result = %s", raw)
	}

	resp, respond = handleAccessMCPLine(ctx, client,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"access_exec","arguments":{"target":"web","argv":["uptime"],"effect":"read"}}}`)
	if !respond || resp.Error != nil {
		t.Fatalf("tools/call response = %+v", resp)
	}
	result, _ := json.Marshal(resp.Result)
	if !strings.Contains(string(result), `\"key\":\"as_1\"`) || !strings.Contains(string(result), `"isError":false`) {
		t.Fatalf("tools/call result = %s", result)
	}
	if gotPath != "/api/access/exec" || gotToken != "tok123" ||
		!strings.Contains(gotTrace, `"session_id":"trace-s1"`) || gotActor != "mcp" {
		t.Fatalf("gateway saw path=%q token=%q trace=%q actor=%q", gotPath, gotToken, gotTrace, gotActor)
	}
	if gotBody["target"] != "web" || gotBody["effect"] != "read" {
		t.Fatalf("gateway body = %+v", gotBody)
	}
}

func TestAccessMCPExecQueryProxy(t *testing.T) {
	var gotBody map[string]any
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"session":{"key":"as_db","status":"closed"},"exit_code":0}`))
	}))
	defer gateway.Close()
	client := newAccessGatewayClientForConfig(access.TraceContext{Actor: "mcp"}, gateway.URL, "")
	resp, respond := handleAccessMCPLine(context.Background(), client,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"access_exec","arguments":{"target":"pg","query":"SELECT 1"}}}`)
	if !respond || resp.Error != nil {
		t.Fatalf("response = %+v", resp)
	}
	raw, _ := json.Marshal(resp.Result)
	if !strings.Contains(string(raw), `"isError":false`) {
		t.Fatalf("result = %s", raw)
	}
	if gotBody["target"] != "pg" || gotBody["query"] != "SELECT 1" {
		t.Fatalf("body = %+v", gotBody)
	}
	if _, hasArgv := gotBody["argv"]; hasArgv {
		t.Fatalf("argv should not be sent for query body: %+v", gotBody)
	}
}

func TestAccessMCPHostKeyErrorTellsUserNextStep(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"SSH 主机密钥尚未信任: 10.0.0.1:22 (SHA256:abc)","kind":"host_key_untrusted","session":{"key":"as_9","status":"failed","host_key_address":"10.0.0.1:22","host_key_fingerprint":"SHA256:abc"}}`))
	}))
	defer gateway.Close()
	client := newAccessGatewayClientForConfig(access.TraceContext{Actor: "mcp"}, gateway.URL, "")
	resp, respond := handleAccessMCPLine(context.Background(), client,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"access_exec","arguments":{"target":"web","argv":["uptime"]}}}`)
	if !respond || resp.Error != nil {
		t.Fatalf("response = %+v", resp)
	}
	raw, _ := json.Marshal(resp.Result)
	text := string(raw)
	if !strings.Contains(text, `"isError":true`) || !strings.Contains(text, "as_9") ||
		!strings.Contains(text, "silphium access trust") {
		t.Fatalf("host key error result = %s", text)
	}
}

func TestAccessCLIErrorRedactsAndCapsRawBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "upstream failed Bearer super-secret-token "+strings.Repeat("x", 4096))
	}))
	defer srv.Close()
	client := &accessGatewayClient{baseURL: srv.URL, http: srv.Client()}
	_, err := client.do(context.Background(), http.MethodGet, "/api/access/targets", nil, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if strings.Contains(msg, "super-secret-token") {
		t.Fatalf("raw body leaked token: %s", msg)
	}
	if len(msg) > 2200 {
		t.Fatalf("raw body not capped: len=%d", len(msg))
	}
}

func TestAccessMCPExecRejectsInvalidArgs(t *testing.T) {
	invalid := []map[string]any{
		{"target": "web", "argv": []any{"uptime"}, "timeout_sec": float64(0)},
		{"target": "web", "argv": []any{"uptime"}, "timeout_sec": float64(3601)},
		{"target": "web", "argv": []any{"uptime"}, "effect": "allow"},
		{"target": "web", "k8s": map[string]any{"verb": "get", "resource": "pods", "bogus": true}},
	}
	for _, args := range invalid {
		if _, err := callAccessMCPTool(context.Background(), nil, "access_exec", args); err == nil {
			t.Fatalf("args %+v should be rejected", args)
		}
	}
}

func TestAccessCLIErrorFormatIncludesSessionHint(t *testing.T) {
	err := &accessAPIError{
		Message: "SSH 主机密钥尚未信任", Kind: "host_key_untrusted",
		Session: &access.Session{
			Key: "as_5", Status: access.StatusFailed,
			HostKeyAddress: "10.0.0.1:22", HostKeyFingerprint: "SHA256:abc",
		},
	}
	got := formatAccessExecError(err).Error()
	for _, want := range []string{"as_5", "10.0.0.1:22", "SHA256:abc", "silphium access trust as_5"} {
		if !strings.Contains(got, want) {
			t.Fatalf("formatted error missing %q:\n%s", want, got)
		}
	}
}

func TestValidateAccessSecretRefAcceptsCMDB(t *testing.T) {
	for _, ref := range []string{
		"env://DB_PASSWORD",
		"keychain://svc/acct",
		"encrypted-file:///abs/path",
		"cmdb://service:order-api/db_password",
	} {
		if err := validateAccessSecretRef(ref); err != nil {
			t.Errorf("validateAccessSecretRef(%q) = %v", ref, err)
		}
	}
	for _, ref := range []string{"", "cmdb://", "vault://x/y", "plain"} {
		if err := validateAccessSecretRef(ref); err == nil {
			t.Errorf("validateAccessSecretRef(%q) accepted", ref)
		}
	}
}
