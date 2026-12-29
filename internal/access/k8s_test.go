package access

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func kubeTestConfig(server, token string, caData string) string {
	var b strings.Builder
	b.WriteString("apiVersion: v1\nkind: Config\n")
	b.WriteString("current-context: test\n")
	b.WriteString("clusters:\n- name: test-cluster\n  cluster:\n")
	b.WriteString("    server: " + server + "\n")
	if caData != "" {
		b.WriteString("    certificate-authority-data: " + caData + "\n")
	}
	b.WriteString("contexts:\n- name: test\n  context:\n    cluster: test-cluster\n    user: test-user\n    namespace: default\n")
	b.WriteString("users:\n- name: test-user\n  user:\n    token: " + token + "\n")
	return b.String()
}

func TestKubeNormalizeAndPolicy(t *testing.T) {
	op, err := normalizeKubeOperation(&K8sRequest{Verb: "get", Resource: "pod", Name: "web"}, Target{Kind: TargetKindK8s})
	if err != nil {
		t.Fatal(err)
	}
	if op.Resource != "pods" || op.Namespace != "default" || op.policyNamespace() != "default" {
		t.Fatalf("normalized op = %+v", op)
	}
	clusterOp, err := normalizeKubeOperation(&K8sRequest{Verb: "list", Resource: "namespaces"}, Target{Kind: TargetKindK8s})
	if err != nil {
		t.Fatal(err)
	}
	if !clusterOp.ClusterScoped || clusterOp.policyNamespace() != "_cluster" {
		t.Fatalf("cluster op = %+v", clusterOp)
	}
	if _, err := normalizeKubeOperation(&K8sRequest{Verb: "get", Resource: "pods", Namespace: "kube-system", Name: "web", APIGroup: "apps"}, Target{Kind: TargetKindK8s}); err != nil {
		t.Fatalf("get with api group: %v", err)
	}
	if _, err := normalizeKubeOperation(&K8sRequest{Verb: "delete", Resource: "pods", Name: "web", Namespace: "default", Body: "{}"}, Target{Kind: TargetKindK8s}); err == nil {
		t.Fatal("delete with body must be rejected")
	}
	if _, err := normalizeKubeOperation(&K8sRequest{Verb: "port-forward", Resource: "pods", Name: "web", Port: 80, Path: "/../x"}, Target{Kind: TargetKindK8s}); err == nil {
		t.Fatal("port-forward path traversal must be rejected")
	}
	execOp, err := normalizeKubeOperation(&K8sRequest{Verb: "exec", Resource: "pods", Name: "web", Command: []string{"ls", "/"}}, Target{Kind: TargetKindK8s})
	if err != nil {
		t.Fatal(err)
	}
	if kubeVerbEffect(execOp.Verb) != EffectDestructive {
		t.Fatalf("exec effect = %s", kubeVerbEffect(execOp.Verb))
	}

	grant := Grant{
		Key: "g1", TargetKey: "k", Effect: EffectRead,
		KubeNamespaces: []string{"default"}, KubeResources: []string{"pods"},
		KubeVerbs: []string{"get", "list", "port-forward"}, Enabled: true,
	}
	readOp, _ := normalizeKubeOperation(&K8sRequest{Verb: "get", Resource: "pods", Name: "web"}, Target{Kind: TargetKindK8s})
	decision := Check(PolicyInput{
		Target:  Target{Key: "k", Kind: TargetKindK8s, Enabled: true},
		Account: Account{Key: "a", TargetKey: "k", AuthType: AuthKubeconfig, Enabled: true},
		Grants:  []Grant{grant},
		Request: ExecRequest{TargetKey: "k", K8s: &K8sRequest{Verb: "get", Resource: "pods", Name: "web"}},
	})
	if !decision.Allow || decision.Effect != EffectRead || decision.RequiresApproval {
		t.Fatalf("read decision = %+v", decision)
	}

	denied := Check(PolicyInput{
		Target:  Target{Key: "k", Kind: TargetKindK8s, Enabled: true},
		Account: Account{Key: "a", TargetKey: "k", AuthType: AuthKubeconfig, Enabled: true},
		Grants:  []Grant{grant},
		Request: ExecRequest{TargetKey: "k", K8s: &K8sRequest{Verb: "get", Resource: "pods", Namespace: "kube-system", Name: "web"}},
	})
	if denied.Allow {
		t.Fatalf("namespace denial failed: %+v", denied)
	}

	denyGrant := grant
	denyGrant.KubeDeny = []string{`^get pods default$`}
	denied = Check(PolicyInput{
		Target:  Target{Key: "k", Kind: TargetKindK8s, Enabled: true},
		Account: Account{Key: "a", TargetKey: "k", AuthType: AuthKubeconfig, Enabled: true},
		Grants:  []Grant{denyGrant},
		Request: ExecRequest{TargetKey: "k", K8s: &K8sRequest{Verb: "get", Resource: "pods", Name: "web"}},
	})
	if denied.Allow {
		t.Fatalf("kube_deny failed: %+v", denied)
	}

	writeGrant := grant
	writeGrant.Effect = EffectWrite
	writeGrant.KubeVerbs = []string{"create", "patch"}
	writeDecision := Check(PolicyInput{
		Target:  Target{Key: "k", Kind: TargetKindK8s, Enabled: true},
		Account: Account{Key: "a", TargetKey: "k", AuthType: AuthKubeconfig, Enabled: true},
		Grants:  []Grant{writeGrant},
		Request: ExecRequest{TargetKey: "k", K8s: &K8sRequest{Verb: "create", Resource: "pods", Namespace: "default", Body: `{"apiVersion":"v1","kind":"Pod"}`}},
	})
	if !writeDecision.Allow || writeDecision.Effect != EffectWrite || writeDecision.RequiresApproval {
		t.Fatalf("write decision = %+v", writeDecision)
	}

	destructiveGrant := grant
	destructiveGrant.Effect = EffectDestructive
	destructiveGrant.KubeVerbs = []string{"delete", "exec"}
	destructiveDecision := Check(PolicyInput{
		Target:  Target{Key: "k", Kind: TargetKindK8s, Enabled: true},
		Account: Account{Key: "a", TargetKey: "k", AuthType: AuthKubeconfig, Enabled: true},
		Grants:  []Grant{destructiveGrant},
		Request: ExecRequest{TargetKey: "k", K8s: &K8sRequest{Verb: "delete", Resource: "pods", Name: "web"}},
	})
	if !destructiveDecision.Allow || !destructiveDecision.RequiresApproval {
		t.Fatalf("destructive decision = %+v", destructiveDecision)
	}
	lowEffect := Check(PolicyInput{
		Target:  Target{Key: "k", Kind: TargetKindK8s, Enabled: true},
		Account: Account{Key: "a", TargetKey: "k", AuthType: AuthKubeconfig, Enabled: true},
		Grants:  []Grant{grant},
		Request: ExecRequest{TargetKey: "k", K8s: &K8sRequest{Verb: "delete", Resource: "pods", Name: "web"}},
	})
	if lowEffect.Allow {
		t.Fatalf("read grant must not allow delete: %+v", lowEffect)
	}
	_ = readOp
}

func TestKubeHTTPOperationsAndTLS(t *testing.T) {
	const token = "kube-token-value"
	var mu sync.Mutex
	var requests []string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"kind":"Status","status":"Failure","message":"unauthorized"}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests = append(requests, fmt.Sprintf("%s %s %s %s", r.Method, r.URL.RequestURI(), r.Header.Get("Content-Type"), string(body)))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/version":
			_, _ = io.WriteString(w, `{"gitVersion":"v1.30.0"}`)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/secrets/demo"):
			_, _ = io.WriteString(w, `{"kind":"Secret","data":{"password":"`+base64.StdEncoding.EncodeToString([]byte(token))+`"}}`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/log"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "log line token="+token)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, ":8080/proxy/healthz"):
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "ok")
		default:
			_, _ = io.WriteString(w, `{"kind":"Pod","metadata":{"name":"web"}}`)
		}
	})
	ts := httptest.NewTLSServer(handler)
	defer ts.Close()
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})
	cfg := kubeTestConfig(ts.URL, token, base64.StdEncoding.EncodeToString(certPEM))
	material, err := parseSecretMaterial([]byte(cfg))
	if err != nil {
		t.Fatalf("parseSecretMaterial: %v", err)
	}
	if len(material.Kubeconfig) == 0 {
		t.Fatal("kubeconfig not detected from secret material")
	}
	conn, err := parseKubeConnection(Target{Kind: TargetKindK8s}, material)
	if err != nil {
		t.Fatalf("parseKubeConnection: %v", err)
	}
	client, err := newKubeHTTPClient(conn, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx := context.Background()
	if err := client.Probe(ctx); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	redactor := NewRedactor(append(material.RedactionValues(), conn.RedactionValues()...)...)

	op, err := normalizeKubeOperation(&K8sRequest{Verb: "create", Resource: "deployments", APIGroup: "apps", Namespace: "default", Body: `{"metadata":{"name":"web"}}`}, Target{Kind: TargetKindK8s})
	if err != nil {
		t.Fatal(err)
	}
	res, err := runKubeOperation(ctx, client, op, kubeMaxResponseBytes)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if res.StatusCode != http.StatusOK || !strings.Contains(res.Body, `"Pod"`) {
		t.Fatalf("create result = %+v", res)
	}
	op, _ = normalizeKubeOperation(&K8sRequest{Verb: "patch", Resource: "pods", Name: "web", PatchType: "strategic", Body: `{"spec":{}}`}, Target{Kind: TargetKindK8s})
	if _, err := runKubeOperation(ctx, client, op, kubeMaxResponseBytes); err != nil {
		t.Fatalf("patch: %v", err)
	}
	op, _ = normalizeKubeOperation(&K8sRequest{Verb: "get", Resource: "secrets", Name: "demo"}, Target{Kind: TargetKindK8s})
	res, err = runKubeOperation(ctx, client, op, kubeMaxResponseBytes)
	if err != nil {
		t.Fatalf("get secret: %v", err)
	}
	redactK8sResult(&res, redactor)
	if strings.Contains(res.Body, token) || !strings.Contains(res.Body, redactedMarker) {
		t.Fatalf("secret body not redacted: %s", res.Body)
	}
	op, _ = normalizeKubeOperation(&K8sRequest{Verb: "logs", Resource: "pods", Name: "web"}, Target{Kind: TargetKindK8s})
	res, err = runKubeOperation(ctx, client, op, kubeMaxResponseBytes)
	if err != nil {
		t.Fatalf("logs: %v", err)
	}
	redactK8sResult(&res, redactor)
	if strings.Contains(res.Body, token) || !strings.Contains(res.Body, "log line") {
		t.Fatalf("logs not redacted: %s", res.Body)
	}
	op, _ = normalizeKubeOperation(&K8sRequest{Verb: "port-forward", Resource: "pods", Name: "web", Port: 8080, Path: "/healthz"}, Target{Kind: TargetKindK8s})
	res, err = runKubeOperation(ctx, client, op, kubeMaxResponseBytes)
	if err != nil {
		t.Fatalf("port-forward: %v", err)
	}
	if res.Body != "ok" {
		t.Fatalf("port-forward body = %q", res.Body)
	}
	op, _ = normalizeKubeOperation(&K8sRequest{Verb: "delete", Resource: "pods", Name: "web"}, Target{Kind: TargetKindK8s})
	if _, err := runKubeOperation(ctx, client, op, kubeMaxResponseBytes); err != nil {
		t.Fatalf("delete: %v", err)
	}

	mu.Lock()
	joined := strings.Join(requests, "\n")
	mu.Unlock()
	for _, want := range []string{
		"POST /apis/apps/v1/namespaces/default/deployments application/json",
		"PATCH /api/v1/namespaces/default/pods/web application/strategic-merge-patch+json",
		"GET /api/v1/namespaces/default/pods/web:8080/proxy/healthz",
		"DELETE /api/v1/namespaces/default/pods/web",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing request %q in:\n%s", want, joined)
		}
	}
}

func TestKubeExecWebSocket(t *testing.T) {
	const token = "ws-token"
	var gotQuery string
	upgrader := websocket.Upgrader{Subprotocols: []string{kubeExecProtocol}, CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/exec") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gotQuery = r.URL.RawQuery
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()
		frames := [][]byte{
			append([]byte{1}, []byte("hello ")...),
			append([]byte{2}, []byte("warn")...),
			append([]byte{1}, []byte("world")...),
		}
		for _, frame := range frames {
			if err := ws.WriteMessage(websocket.BinaryMessage, frame); err != nil {
				return
			}
		}
		_ = ws.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
		time.Sleep(10 * time.Millisecond)
	}))
	defer server.Close()

	cfg := kubeTestConfig(server.URL, token, "")
	material, err := parseSecretMaterial([]byte(cfg))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := parseKubeConnection(Target{Kind: TargetKindK8s}, material)
	if err != nil {
		t.Fatal(err)
	}
	client, err := newKubeHTTPClient(conn, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	op, err := normalizeKubeOperation(&K8sRequest{Verb: "exec", Resource: "pods", Name: "web", Container: "app", Command: []string{"echo", "hi"}}, Target{Kind: TargetKindK8s})
	if err != nil {
		t.Fatal(err)
	}
	res, err := runKubeOperation(context.Background(), client, op, kubeMaxResponseBytes)
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if res.Body != "hello world\nwarn" {
		t.Fatalf("exec body = %q", res.Body)
	}
	for _, want := range []string{"command=echo", "command=hi", "container=app", "stdout=true"} {
		if !strings.Contains(gotQuery, want) {
			t.Fatalf("exec query missing %q: %s", want, gotQuery)
		}
	}
}

func TestKubeParseRejectsRemotePlaintextAndUserinfo(t *testing.T) {
	cases := []struct {
		name   string
		server string
		target Target
	}{
		{name: "remote http", server: "http://10.0.0.5:8080", target: Target{Kind: TargetKindK8s}},
		{name: "remote override of loopback http", server: "http://127.0.0.1:8080", target: Target{Kind: TargetKindK8s, Address: "10.0.0.5"}},
		{name: "userinfo", server: "https://user:pass@example.com", target: Target{Kind: TargetKindK8s}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := kubeTestConfig(tc.server, "tok", "")
			material, err := parseSecretMaterial([]byte(cfg))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := parseKubeConnection(tc.target, material); err == nil {
				t.Fatalf("parseKubeConnection(%s) succeeded, want error", tc.server)
			}
		})
	}
}

func TestKubeSecretRedactionFailClosedAndAnnotations(t *testing.T) {
	redactor := NewRedactor()
	truncated := K8sResult{Resource: "secrets", Body: `{"kind":"Secret","data":{"password":"c2VjcmV0`, Truncated: true}
	redactK8sResult(&truncated, redactor)
	if truncated.Body != redactedMarker {
		t.Fatalf("truncated secret body = %q, want marker", truncated.Body)
	}
	malformed := K8sResult{Resource: "secrets", Body: `{"kind":"Secret","data":`}
	redactK8sResult(&malformed, redactor)
	if malformed.Body != redactedMarker {
		t.Fatalf("malformed secret body = %q, want marker", malformed.Body)
	}
	nonMap := K8sResult{Resource: "secrets", Body: `{"kind":"Secret","data":"plain-secret","stringData":"other-secret"}`}
	redactK8sResult(&nonMap, redactor)
	if strings.Contains(nonMap.Body, "plain-secret") || strings.Contains(nonMap.Body, "other-secret") {
		t.Fatalf("non-map secret leaked: %s", nonMap.Body)
	}
	if !strings.Contains(nonMap.Body, redactedMarker) {
		t.Fatalf("non-map secret missing marker: %s", nonMap.Body)
	}
	embedded, _ := json.Marshal(map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"data":       map[string]any{"token": "c2VjcmV0"},
	})
	annotated := K8sResult{Resource: "secrets", Body: fmt.Sprintf(
		`{"kind":"Secret","metadata":{"annotations":{"kubectl.kubernetes.io/last-applied-configuration":%q}},"data":{"password":"cGFzcw=="}}`,
		string(embedded))}
	redactK8sResult(&annotated, redactor)
	if strings.Contains(annotated.Body, "c2VjcmV0") || strings.Contains(annotated.Body, "cGFzcw==") {
		t.Fatalf("annotation secret leaked: %s", annotated.Body)
	}
}

func TestKubeExecTruncationPropagates(t *testing.T) {
	const token = "trunc-token"
	upgrader := websocket.Upgrader{Subprotocols: []string{kubeExecProtocol}, CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()
		_ = ws.WriteMessage(websocket.BinaryMessage, append([]byte{1}, []byte("0123456789abcdef")...))
		_ = ws.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
		time.Sleep(10 * time.Millisecond)
	}))
	defer server.Close()
	material, err := parseSecretMaterial([]byte(kubeTestConfig(server.URL, token, "")))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := parseKubeConnection(Target{Kind: TargetKindK8s}, material)
	if err != nil {
		t.Fatal(err)
	}
	client, err := newKubeHTTPClient(conn, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	op, err := normalizeKubeOperation(&K8sRequest{Verb: "exec", Resource: "pods", Name: "web", Command: []string{"cat", "big"}}, Target{Kind: TargetKindK8s})
	if err != nil {
		t.Fatal(err)
	}
	res, err := runKubeOperation(context.Background(), client, op, 8)
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if !res.Truncated || !strings.Contains(res.Body, "[truncated]") {
		t.Fatalf("truncation not propagated: %+v", res)
	}
}
