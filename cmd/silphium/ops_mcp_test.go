package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/eomecon/silphium/internal/ops"
)

type opsMCPRecordedRequest struct {
	Method string
	Path   string
	Query  map[string]string
	Actor  string
	Token  string
	Body   map[string]any
}

type opsMCPFakeGateway struct {
	mu       sync.Mutex
	requests []opsMCPRecordedRequest
}

func (g *opsMCPFakeGateway) record(r *http.Request, body map[string]any) {
	query := map[string]string{}
	for key := range r.URL.Query() {
		query[key] = r.URL.Query().Get(key)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.requests = append(g.requests, opsMCPRecordedRequest{
		Method: r.Method, Path: r.URL.Path, Query: query,
		Actor: r.Header.Get("X-Silphium-Actor"), Token: r.Header.Get("X-Silphium-Token"), Body: body,
	})
}

func (g *opsMCPFakeGateway) lastRequest() opsMCPRecordedRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.requests) == 0 {
		return opsMCPRecordedRequest{}
	}
	return g.requests[len(g.requests)-1]
}

func (g *opsMCPFakeGateway) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.requests)
}

func (g *opsMCPFakeGateway) snapshot() []opsMCPRecordedRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]opsMCPRecordedRequest(nil), g.requests...)
}

func (g *opsMCPFakeGateway) envelope(status string) map[string]any {
	return map[string]any{
		"run_id":       "run-1",
		"status":       status,
		"playbook":     map[string]any{"key": "preflight", "version": 1},
		"profile":      "prod",
		"current_step": "apply",
		"summary":      "摘要",
		"pending_gate": map[string]any{
			"id": "gate-1", "step_id": "apply", "prompt": "确认写入",
			"risk_summary": "修改服务", "requested_at": "2026-12-29T00:00:00Z",
		},
		"evidence_refs": []string{"ev-1"},
		"next_actions":  []string{"decide_gate:gate-1"},
		"updated_at":    "2026-12-29T00:00:00Z",
	}
}

func (g *opsMCPFakeGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if r.Body != nil && r.ContentLength != 0 {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	g.record(r, body)
	w.Header().Set("Content-Type", "application/json")
	write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	writeError := func(status int, msg string) {
		w.WriteHeader(status)
		write(map[string]any{"error": msg})
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/ops/playbooks":
		write(map[string]any{"items": []map[string]any{{
			"key": "preflight", "name": "只读预检", "description": "desc", "version": 1,
			"capabilities": []string{"aws.identity.caller@1"}, "gates": []string{}, "rollback_steps": []string{},
		}}, "next_cursor": ""})
	case r.Method == http.MethodPost && r.URL.Path == "/api/ops/runs":
		write(g.envelope(ops.RunWaitingGate))
	case r.Method == http.MethodGet && r.URL.Path == "/api/ops/runs":
		write(map[string]any{"items": []map[string]any{g.envelope(ops.RunWaitingGate)}, "next_cursor": ""})
	case r.Method == http.MethodGet && r.URL.Path == "/api/ops/runs/run-1":
		write(g.envelope(ops.RunRunning))
	case r.Method == http.MethodGet && r.URL.Path == "/api/ops/runs/missing":
		writeError(http.StatusNotFound, "ops 记录不存在: run missing")
	case r.Method == http.MethodPost && r.URL.Path == "/api/ops/runs/run-1/resume":
		write(g.envelope(ops.RunRunning))
	case r.Method == http.MethodPost && r.URL.Path == "/api/ops/runs/run-1/cancel":
		write(g.envelope(ops.RunCancelled))
	case r.Method == http.MethodPost && r.URL.Path == "/api/ops/gates/gate-1/decide":
		decision, _ := body["decision"].(string)
		if decision != "approve" && decision != "reject" {
			writeError(http.StatusBadRequest, "decision 必须是 approve 或 reject")
			return
		}
		status := ops.RunRunning
		if decision == "reject" {
			status = ops.RunCancelled
		}
		write(g.envelope(status))
	case r.Method == http.MethodGet && r.URL.Path == "/api/ops/evidence/ev-1":
		write(map[string]any{
			"id": "ev-1", "run_id": "run-1", "step_id": "step1", "kind": "stdout",
			"media_type": "text/plain", "content": "visible [REDACTED]",
			"truncated": false, "sha256": "abc123", "original_bytes": 17,
			"offset": 0, "next_cursor": "", "created_at": "2026-12-29T00:00:00Z",
		})
	case r.Method == http.MethodGet && (r.URL.Path == "/api/ops/runs/run-1/events" || r.URL.Path == "/api/ops/events"):
		write(map[string]any{"items": []map[string]any{{
			"id": "e1", "kind": "run_started", "run_id": "run-1",
			"actor": map[string]any{"session_id": "session-mcp"},
		}}, "next_cursor": ""})
	default:
		writeError(http.StatusNotFound, "unexpected path "+r.Method+" "+r.URL.Path)
	}
}

func opsMCPResponses(t *testing.T, out string) map[string]map[string]any {
	t.Helper()
	responses := map[string]map[string]any{}
	scanner := bufio.NewScanner(strings.NewReader(out))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("stdout line is not JSON: %q: %v", line, err)
		}
		if msg["jsonrpc"] != "2.0" {
			t.Fatalf("jsonrpc = %v, want 2.0", msg["jsonrpc"])
		}
		idRaw, hasID := msg["id"]
		if !hasID {
			continue
		}
		key := fmt.Sprintf("%v", idRaw)
		responses[key] = msg
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan MCP output: %v", err)
	}
	return responses
}

func opsMCPToolText(t *testing.T, resp map[string]any) (string, bool) {
	t.Helper()
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("response has no result: %#v", resp)
	}
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("result content = %#v", result)
	}
	item := content[0].(map[string]any)
	if item["type"] != "text" {
		t.Fatalf("content type = %#v", item)
	}
	text, _ := item["text"].(string)
	isErr, _ := result["isError"].(bool)
	return text, isErr
}

func TestOpsMCPServeStdio(t *testing.T) {
	fake := &opsMCPFakeGateway{}
	ts := httptest.NewServer(fake)
	defer ts.Close()
	actor := ops.Actor{SessionID: "session-mcp", TurnID: "turn-7", BotKey: "qodercn"}
	client := newOpsGatewayClientForConfig(actor, ts.URL, "")
	lines := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"ops_start_run","arguments":{"playbook":"preflight","version":1,"profile":"prod","params":{"expected":"123"},"idempotency_key":"idem-mcp"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"ops_start_run","arguments":{"playbook":"preflight","profile":"prod","adapter":"aws-cli"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"ops_answer_gate","arguments":{"gate_id":"gate-1","reason":"bad"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"ops_answer_gate","arguments":{"gate_id":"gate-1","decision":"reject","reason":"no"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"ops_read_evidence","arguments":{"evidence_id":"ev-1","limit":1024}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"ops_list_events","arguments":{"run_id":"run-1","limit":10}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"ops_run_status","arguments":{"run_id":"run-1"}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"ops_list_runs","arguments":{"profile":"prod","status":"waiting_gate","limit":5}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"ops_resume_run","arguments":{"run_id":"run-1"}}}`,
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"ops_cancel_run","arguments":{"run_id":"run-1","reason":"stop"}}}`,
		`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"ops_list_playbooks","arguments":{"profile":"prod","limit":3}}}`,
		`{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"ops_run_status","arguments":{"run_id":"missing"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":16,"method":"unknown/method"}`,
		`not-json`,
	}
	var out bytes.Buffer
	if err := serveOpsMCP(context.Background(), client, strings.NewReader(strings.Join(lines, "\n")), &out); err != nil {
		t.Fatalf("serveOpsMCP: %v", err)
	}
	responses := opsMCPResponses(t, out.String())

	initResult := responses["1"]["result"].(map[string]any)
	if initResult["protocolVersion"] != "2025-03-26" {
		t.Fatalf("init protocolVersion = %v", initResult["protocolVersion"])
	}
	if info := initResult["serverInfo"].(map[string]any); info["name"] != "silphium-ops" {
		t.Fatalf("serverInfo = %#v", info)
	}
	if _, ok := responses["2"]["result"].(map[string]any); !ok {
		t.Fatalf("ping result = %#v", responses["2"])
	}
	toolsResult := responses["3"]["result"].(map[string]any)
	tools := toolsResult["tools"].([]any)
	if len(tools) != 9 {
		t.Fatalf("tools count = %d", len(tools))
	}
	names := map[string]bool{}
	var startSchema map[string]any
	for _, raw := range tools {
		tool := raw.(map[string]any)
		name := tool["name"].(string)
		names[name] = true
		if name == "ops_start_run" {
			startSchema = tool["inputSchema"].(map[string]any)
		}
	}
	for _, want := range []string{
		"ops_list_playbooks", "ops_start_run", "ops_run_status", "ops_list_runs",
		"ops_resume_run", "ops_cancel_run", "ops_answer_gate", "ops_read_evidence", "ops_list_events",
	} {
		if !names[want] {
			t.Fatalf("missing tool %q in %#v", want, names)
		}
	}
	if startSchema["additionalProperties"] != false {
		t.Fatalf("start_run schema = %#v", startSchema)
	}
	props := startSchema["properties"].(map[string]any)
	for key := range props {
		switch key {
		case "playbook", "version", "profile", "params", "idempotency_key":
		default:
			t.Fatalf("start_run schema exposes unexpected property %q", key)
		}
	}

	text, isErr := opsMCPToolText(t, responses["4"])
	if isErr {
		t.Fatalf("valid start returned tool error: %s", text)
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(text), &envelope); err != nil {
		t.Fatalf("start result is not JSON: %v: %s", err, text)
	}
	if envelope["run_id"] != "run-1" || envelope["status"] != ops.RunWaitingGate {
		t.Fatalf("start envelope = %#v", envelope)
	}
	if _, ok := envelope["pending_gate"].(map[string]any); !ok {
		t.Fatalf("start envelope pending_gate = %#v", envelope["pending_gate"])
	}
	if strings.Contains(text, "raw command output") || strings.Contains(text, `"params"`) {
		t.Fatalf("start result leaked raw data: %s", text)
	}
	reqs := fake.snapshot()
	if len(reqs) != 10 {
		t.Fatalf("gateway request count = %d, want 10: %#v", len(reqs), reqs)
	}
	startReq := reqs[0]
	if startReq.Method != http.MethodPost || startReq.Path != "/api/ops/runs" {
		t.Fatalf("start request = %+v", startReq)
	}
	if len(startReq.Body) != 5 {
		t.Fatalf("start body = %#v", startReq.Body)
	}
	for key := range startReq.Body {
		switch key {
		case "playbook", "version", "profile", "params", "idempotency_key":
		default:
			t.Fatalf("start body has unexpected key %q: %#v", key, startReq.Body)
		}
	}
	wantActor, _ := json.Marshal(actor)
	if startReq.Actor != string(wantActor) {
		t.Fatalf("start actor header = %q, want %q", startReq.Actor, wantActor)
	}

	// Raw adapter and implicit gate decisions never reach the gateway; the
	// snapshot above contains exactly the 10 accepted calls.
	text, isErr = opsMCPToolText(t, responses["5"])
	if !isErr || !strings.Contains(text, "adapter") {
		t.Fatalf("adapter rejection text=%q isErr=%v", text, isErr)
	}
	// Gate decision is never implicit.
	text, isErr = opsMCPToolText(t, responses["6"])
	if !isErr || !strings.Contains(text, "decision") {
		t.Fatalf("implicit gate decision text=%q isErr=%v", text, isErr)
	}
	text, isErr = opsMCPToolText(t, responses["7"])
	if isErr {
		t.Fatalf("explicit reject returned tool error: %s", text)
	}
	decideReq := reqs[1]
	if decideReq.Path != "/api/ops/gates/gate-1/decide" || decideReq.Body["decision"] != "reject" || decideReq.Body["reason"] != "no" {
		t.Fatalf("gate decide request = %+v", decideReq)
	}
	if decideReq.Actor != string(wantActor) {
		t.Fatalf("gate decide actor = %q", decideReq.Actor)
	}

	text, isErr = opsMCPToolText(t, responses["8"])
	if isErr {
		t.Fatalf("read evidence error: %s", text)
	}
	var evidence map[string]any
	if err := json.Unmarshal([]byte(text), &evidence); err != nil {
		t.Fatalf("evidence result not JSON: %v", err)
	}
	if evidence["content"] != "visible [REDACTED]" || evidence["sha256"] != "abc123" {
		t.Fatalf("evidence result = %#v", evidence)
	}
	if reqs[2].Path != "/api/ops/evidence/ev-1" || reqs[2].Query["limit"] != "1024" {
		t.Fatalf("evidence request = %+v", reqs[2])
	}

	text, isErr = opsMCPToolText(t, responses["9"])
	if isErr || !strings.Contains(text, `"kind":"run_started"`) {
		t.Fatalf("events result = %q isErr=%v", text, isErr)
	}
	if reqs[3].Path != "/api/ops/runs/run-1/events" || reqs[3].Query["limit"] != "10" {
		t.Fatalf("events request = %+v", reqs[3])
	}
	text, isErr = opsMCPToolText(t, responses["10"])
	if isErr || !strings.Contains(text, `"run_id":"run-1"`) {
		t.Fatalf("run status result = %q isErr=%v", text, isErr)
	}
	text, isErr = opsMCPToolText(t, responses["11"])
	if isErr || !strings.Contains(text, `"items"`) {
		t.Fatalf("list runs result = %q isErr=%v", text, isErr)
	}
	if reqs[5].Path != "/api/ops/runs" || reqs[5].Query["profile"] != "prod" ||
		reqs[5].Query["status"] != ops.RunWaitingGate || reqs[5].Query["limit"] != "5" {
		t.Fatalf("list runs request = %+v", reqs[5])
	}
	text, isErr = opsMCPToolText(t, responses["12"])
	if isErr || !strings.Contains(text, `"status":"running"`) {
		t.Fatalf("resume result = %q isErr=%v", text, isErr)
	}
	if reqs[6].Path != "/api/ops/runs/run-1/resume" {
		t.Fatalf("resume request = %+v", reqs[6])
	}
	text, isErr = opsMCPToolText(t, responses["13"])
	if isErr || !strings.Contains(text, `"status":"cancelled"`) {
		t.Fatalf("cancel result = %q isErr=%v", text, isErr)
	}
	if reqs[7].Body["reason"] != "stop" {
		t.Fatalf("cancel request = %+v", reqs[7])
	}
	text, isErr = opsMCPToolText(t, responses["14"])
	if isErr || !strings.Contains(text, `"preflight"`) {
		t.Fatalf("list playbooks result = %q isErr=%v", text, isErr)
	}
	if reqs[8].Path != "/api/ops/playbooks" || reqs[8].Query["profile"] != "prod" {
		t.Fatalf("list playbooks request = %+v", reqs[8])
	}
	// Gateway errors become MCP tool errors with remediation text.
	text, isErr = opsMCPToolText(t, responses["15"])
	if !isErr || !strings.Contains(text, "run missing") {
		t.Fatalf("gateway error tool result = %q isErr=%v", text, isErr)
	}
	unknown := responses["16"]["error"].(map[string]any)
	if unknown["code"] != float64(opsMCPCodeMethodNotFound) {
		t.Fatalf("unknown method error = %#v", unknown)
	}
	foundParse := false
	for _, resp := range responses {
		if errObj, ok := resp["error"].(map[string]any); ok {
			if errObj["code"] == float64(opsMCPCodeParse) {
				foundParse = true
			}
		}
	}
	if !foundParse {
		t.Fatalf("parse error missing from responses: %#v", responses)
	}
	// All HTTP calls carried actor attribution.
	for _, req := range reqs {
		if req.Actor != string(wantActor) {
			t.Errorf("%s %s actor = %q, want %q", req.Method, req.Path, req.Actor, wantActor)
		}
	}
}

func TestOpsMCPGateBooleanDecisionAndCap(t *testing.T) {
	fake := &opsMCPFakeGateway{}
	ts := httptest.NewServer(fake)
	defer ts.Close()
	client := newOpsGatewayClientForConfig(ops.Actor{}, ts.URL, "")
	lines := []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ops_answer_gate","arguments":{"gate_id":"gate-1","approve":true}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ops_answer_gate","arguments":{"gate_id":"gate-1","approve":false}}}`,
	}
	var out bytes.Buffer
	if err := serveOpsMCP(context.Background(), client, strings.NewReader(strings.Join(lines, "\n")), &out); err != nil {
		t.Fatalf("serveOpsMCP: %v", err)
	}
	responses := opsMCPResponses(t, out.String())
	if _, isErr := opsMCPToolText(t, responses["1"]); isErr {
		t.Fatalf("approve=true returned error: %#v", responses["1"])
	}
	if fake.lastRequest().Body["decision"] != "approve" {
		t.Fatalf("approve request = %+v", fake.lastRequest())
	}
	before := fake.count()
	if text, isErr := opsMCPToolText(t, responses["2"]); !isErr || !strings.Contains(text, "decision") {
		t.Fatalf("approve=false text=%q isErr=%v", text, isErr)
	}
	if fake.count() != before {
		t.Fatal("approve=false reached gateway")
	}
}
