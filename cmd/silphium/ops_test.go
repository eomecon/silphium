package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

type cliRecorded struct {
	Method string
	Path   string
	Query  map[string]string
	Actor  string
	Token  string
	Body   map[string]any
}

type cliFakeGateway struct {
	mu       sync.Mutex
	requests []cliRecorded
}

func (g *cliFakeGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if r.Body != nil && r.ContentLength != 0 {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	query := map[string]string{}
	for key := range r.URL.Query() {
		query[key] = r.URL.Query().Get(key)
	}
	g.mu.Lock()
	g.requests = append(g.requests, cliRecorded{
		Method: r.Method, Path: r.URL.Path, Query: query,
		Actor: r.Header.Get(opsActorHeader), Token: r.Header.Get("X-Silphium-Token"), Body: body,
	})
	g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/ops/profiles/dev":
		w.WriteHeader(http.StatusNotFound)
		write(map[string]any{"error": "ops 记录不存在: profile dev"})
	case r.Method == http.MethodPut && r.URL.Path == "/api/ops/profiles/dev":
		body["key"] = "dev"
		body["rev"] = 1
		write(body)
	case r.Method == http.MethodPost && r.URL.Path == "/api/ops/runs":
		write(map[string]any{
			"run_id": "run-1", "status": "waiting_gate",
			"playbook": map[string]any{"key": "preflight", "version": 1},
			"profile":  "prod", "current_step": "apply", "summary": "等待确认",
			"pending_gate": nil, "evidence_refs": []string{}, "next_actions": []string{},
			"updated_at": "2026-12-29T00:00:00Z",
		})
	case r.Method == http.MethodPost && r.URL.Path == "/api/ops/gates/g1/decide":
		write(map[string]any{"run_id": "run-1", "status": "running", "playbook": map[string]any{"key": "preflight", "version": 1}, "profile": "prod", "current_step": "apply", "summary": "审批完成", "pending_gate": nil, "evidence_refs": []string{}, "next_actions": []string{}, "updated_at": "2026-12-29T00:00:00Z"})
	case r.Method == http.MethodGet && r.URL.Path == "/api/ops/evidence/ev1":
		write(map[string]any{"id": "ev1", "run_id": "run-1", "content": "visible [REDACTED]", "truncated": false, "sha256": "abc", "offset": 50, "next_cursor": "", "original_bytes": 17, "created_at": "2026-12-29T00:00:00Z"})
	case r.Method == http.MethodGet && r.URL.Path == "/api/ops/runs/r1/events":
		write(map[string]any{"items": []map[string]any{{"id": "e1", "kind": "gate_requested", "run_id": "r1"}}, "next_cursor": ""})
	case r.Method == http.MethodPost && r.URL.Path == "/api/ops/playbooks/pb/versions/1/confirm":
		write(map[string]any{"playbook_key": "pb", "version": 1, "status": "confirmed", "confirmed_by": "cli", "rev": 3})
	case r.Method == http.MethodGet && r.URL.Path == "/api/ops/playbooks":
		write(map[string]any{"items": []map[string]any{}, "next_cursor": ""})
	default:
		w.WriteHeader(http.StatusNotFound)
		write(map[string]any{"error": "unexpected path " + r.Method + " " + r.URL.Path})
	}
}

func (g *cliFakeGateway) last() cliRecorded {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.requests) == 0 {
		return cliRecorded{}
	}
	return g.requests[len(g.requests)-1]
}

func (g *cliFakeGateway) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.requests)
}

func captureOpsStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	runErr := fn()
	_ = w.Close()
	os.Stdout = old
	data, readErr := io.ReadAll(r)
	_ = r.Close()
	if readErr != nil {
		t.Fatalf("read captured stdout: %v", readErr)
	}
	return string(data), runErr
}

func decodeOpsOutput(t *testing.T, out string) map[string]any {
	t.Helper()
	var decoded map[string]any
	scanner := bufio.NewScanner(strings.NewReader(out))
	_ = scanner
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &decoded); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}
	return decoded
}

func TestOpsCLICommands(t *testing.T) {
	fake := &cliFakeGateway{}
	ts := httptest.NewServer(fake)
	defer ts.Close()
	client := newOpsGatewayClientForConfig(localOpsActor(), ts.URL, "gateway-token")
	ctx := context.Background()

	out, err := captureOpsStdout(t, func() error {
		return runOpsWithClient(ctx, client, []string{
			"profile", "set", "dev", "--project", "proj", "--env", "dev",
			"--bindings", `[{"capability":"cap","capability_version":1,"adapter":"aws-cli","adapter_version":1}]`,
		})
	})
	if err != nil {
		t.Fatalf("profile set: %v", err)
	}
	profile := decodeOpsOutput(t, out)
	if profile["rev"].(float64) != 1 {
		t.Fatalf("profile set output = %#v", profile)
	}
	req := fake.last()
	if req.Method != http.MethodPut || req.Path != "/api/ops/profiles/dev" {
		t.Fatalf("profile set request = %+v", req)
	}
	if req.Body["project"] != "proj" || req.Body["env"] != "dev" {
		t.Fatalf("profile set body = %#v", req.Body)
	}
	bindings, _ := req.Body["bindings"].([]any)
	if len(bindings) != 1 || bindings[0].(map[string]any)["adapter"] != "aws-cli" {
		t.Fatalf("profile set bindings = %#v", req.Body["bindings"])
	}
	if req.Token != "gateway-token" {
		t.Fatalf("gateway token header = %q", req.Token)
	}
	var actor map[string]string
	if err := json.Unmarshal([]byte(req.Actor), &actor); err != nil || actor["bot_key"] != "cli" {
		t.Fatalf("cli actor header = %q (%v)", req.Actor, err)
	}

	out, err = captureOpsStdout(t, func() error {
		return runOpsWithClient(ctx, client, []string{
			"run", "start", "--playbook", "preflight", "--profile", "prod",
			"--params", `{"expected":"123"}`, "--idempotency-key", "idem-cli",
		})
	})
	if err != nil {
		t.Fatalf("run start: %v", err)
	}
	run := decodeOpsOutput(t, out)
	if run["run_id"] != "run-1" {
		t.Fatalf("run start output = %#v", run)
	}
	req = fake.last()
	if req.Method != http.MethodPost || req.Path != "/api/ops/runs" {
		t.Fatalf("run start request = %+v", req)
	}
	if len(req.Body) != 4 || req.Body["playbook"] != "preflight" || req.Body["profile"] != "prod" ||
		req.Body["idempotency_key"] != "idem-cli" {
		t.Fatalf("run start body = %#v", req.Body)
	}
	if params := req.Body["params"].(map[string]any); params["expected"] != "123" {
		t.Fatalf("run start params = %#v", params)
	}

	before := fake.count()
	_, err = captureOpsStdout(t, func() error {
		return runOpsWithClient(ctx, client, []string{"gate", "decide", "g1"})
	})
	if err == nil || !strings.Contains(err.Error(), "decision") {
		t.Fatalf("gate decide without decision err = %v", err)
	}
	if fake.count() != before {
		t.Fatal("gate decide without explicit decision reached gateway")
	}
	out, err = captureOpsStdout(t, func() error {
		return runOpsWithClient(ctx, client, []string{"gate", "decide", "g1", "--approve", "--reason", "ok"})
	})
	if err != nil {
		t.Fatalf("gate decide: %v", err)
	}
	if decodeOpsOutput(t, out)["status"] != "running" {
		t.Fatalf("gate decide output = %s", out)
	}
	req = fake.last()
	if req.Path != "/api/ops/gates/g1/decide" || req.Body["decision"] != "approve" || req.Body["reason"] != "ok" {
		t.Fatalf("gate decide request = %+v", req)
	}

	out, err = captureOpsStdout(t, func() error {
		return runOpsWithClient(ctx, client, []string{"evidence", "show", "ev1", "--limit", "100", "--cursor", "50"})
	})
	if err != nil {
		t.Fatalf("evidence show: %v", err)
	}
	if decodeOpsOutput(t, out)["content"] != "visible [REDACTED]" {
		t.Fatalf("evidence show output = %s", out)
	}
	req = fake.last()
	if req.Path != "/api/ops/evidence/ev1" || req.Query["limit"] != "100" || req.Query["cursor"] != "50" {
		t.Fatalf("evidence show request = %+v", req)
	}

	out, err = captureOpsStdout(t, func() error {
		return runOpsWithClient(ctx, client, []string{"event", "list", "r1", "--kind", "gate_requested", "--limit", "10"})
	})
	if err != nil {
		t.Fatalf("event list: %v", err)
	}
	if !strings.Contains(out, "gate_requested") {
		t.Fatalf("event list output = %s", out)
	}
	req = fake.last()
	if req.Path != "/api/ops/runs/r1/events" || req.Query["kind"] != "gate_requested" || req.Query["limit"] != "10" {
		t.Fatalf("event list request = %+v", req)
	}

	out, err = captureOpsStdout(t, func() error {
		return runOpsWithClient(ctx, client, []string{"playbook", "confirm", "pb", "1", "--profile", "dev", "--rev", "2"})
	})
	if err != nil {
		t.Fatalf("playbook confirm: %v", err)
	}
	if decodeOpsOutput(t, out)["status"] != "confirmed" {
		t.Fatalf("playbook confirm output = %s", out)
	}
	req = fake.last()
	if req.Path != "/api/ops/playbooks/pb/versions/1/confirm" || req.Body["profile"] != "dev" || req.Body["rev"].(float64) != 2 {
		t.Fatalf("playbook confirm request = %+v", req)
	}
}
