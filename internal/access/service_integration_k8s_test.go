package access

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAccessServiceEndToEndT10Kubernetes(t *testing.T) {
	st, svc, prefix := openAccessIntegration(t)
	_ = st
	ctx := context.Background()
	trace := TraceContext{Actor: "tester"}
	const kubeToken = "k8s-secret-token-xyz"

	var paths []string
	var deleted bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+kubeToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/version":
			_, _ = io.WriteString(w, `{"gitVersion":"v1.30.0"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces/default/configmaps/demo":
			_, _ = io.WriteString(w, `{"kind":"ConfigMap","metadata":{"name":"demo"},"data":{"token":"`+kubeToken+`"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces/default/pods":
			_, _ = io.WriteString(w, `{"kind":"PodList","items":[{"metadata":{"name":"web"}}]}`)
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/namespaces/default/pods/web":
			deleted = true
			_, _ = io.WriteString(w, `{"kind":"Status","status":"Success"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"kind":"Status","status":"Failure","message":"not found"}`)
		}
	}))
	defer api.Close()

	cfg := kubeTestConfig(api.URL, kubeToken, "")
	t.Setenv("SILPHIUM_ACCESS_TEST_KUBECONFIG", cfg)
	target, err := svc.PutTarget(ctx, Target{
		Key: prefix + "k8s_target", Kind: TargetKindK8s,
		KubeContext: "test", Address: "", Port: 0, Enabled: true,
	}, "test")
	if err != nil {
		t.Fatalf("PutTarget: %v", err)
	}
	account, err := svc.PutAccount(ctx, Account{
		Key: prefix + "k8s_account", TargetKey: target.Key, AuthType: AuthKubeconfig,
		SecretRef: "env://SILPHIUM_ACCESS_TEST_KUBECONFIG", Default: true, Enabled: true,
	}, "test")
	if err != nil {
		t.Fatalf("PutAccount: %v", err)
	}
	if _, err := svc.PutGrant(ctx, Grant{
		Key: prefix + "kube_read", TargetKey: target.Key, Effect: EffectRead,
		KubeNamespaces: []string{"default"}, KubeResources: []string{"pods", "configmaps"},
		KubeVerbs: []string{"get", "list"}, Enabled: true,
	}, "test"); err != nil {
		t.Fatalf("PutGrant read: %v", err)
	}
	destructive, err := svc.PutGrant(ctx, Grant{
		Key: prefix + "kube_delete", TargetKey: target.Key, Effect: EffectDestructive,
		KubeNamespaces: []string{"default"}, KubeResources: []string{"pods"},
		KubeVerbs: []string{"delete"}, Enabled: true,
	}, "test")
	if err != nil {
		t.Fatalf("PutGrant delete: %v", err)
	}

	readRes, err := svc.Exec(ctx, trace, ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key,
		K8s: &K8sRequest{Verb: "get", Resource: "configmaps", Namespace: "default", Name: "demo"},
	})
	if err != nil {
		t.Fatalf("get configmap: %v (session=%+v)", err, readRes.Session)
	}
	if readRes.K8s == nil || readRes.K8s.StatusCode != http.StatusOK ||
		!strings.Contains(readRes.K8s.Body, redactedMarker) {
		t.Fatalf("read result not redacted: %+v", readRes.K8s)
	}
	if strings.Contains(readRes.Stdout, kubeToken) || strings.Contains(readRes.K8s.Body, kubeToken) {
		t.Fatalf("token leaked in read output: stdout=%s k8s=%s", readRes.Stdout, readRes.K8s.Body)
	}
	readEvents, err := svc.Events(ctx, readRes.Session.Key)
	if err != nil {
		t.Fatal(err)
	}
	assertEventKinds(t, readEvents, EventSessionCreated, EventSessionAuthorized,
		EventConnected, EventCommandStarted, EventK8sExecuted, EventCommandCompleted, EventSessionClosed)
	assertNoSecret(t, kubeToken, readRes.Session, readEvents)
	rec, err := svc.Recording(ctx, readRes.Session.Key)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rec.Content, kubeToken) || !strings.Contains(rec.Content, redactedMarker) {
		t.Fatalf("recording not redacted: %s", rec.Content)
	}

	listRes, err := svc.Exec(ctx, trace, ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key,
		K8s: &K8sRequest{Verb: "list", Resource: "pods", Namespace: "default"},
	})
	if err != nil {
		t.Fatalf("list pods: %v", err)
	}
	if listRes.K8s == nil || !strings.Contains(listRes.K8s.Body, "PodList") {
		t.Fatalf("list result = %+v", listRes.K8s)
	}

	failRes, failErr := svc.Exec(ctx, trace, ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key,
		K8s: &K8sRequest{Verb: "get", Resource: "pods", Namespace: "default", Name: "missing"},
	})
	if failErr == nil {
		t.Fatalf("missing pod unexpectedly succeeded: %+v", failRes.K8s)
	}
	if failRes.K8s == nil || failRes.K8s.StatusCode != http.StatusNotFound {
		t.Fatalf("failed k8s result = %+v", failRes.K8s)
	}
	failEvents, err := svc.Events(ctx, failRes.Session.Key)
	if err != nil {
		t.Fatal(err)
	}
	assertEventKinds(t, failEvents, EventConnected, EventCommandStarted, EventK8sExecuted, EventSessionCreated)
	assertNoSecret(t, kubeToken, failRes.Session, failEvents)

	denied, err := svc.Exec(ctx, trace, ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key,
		K8s: &K8sRequest{Verb: "get", Resource: "pods", Namespace: "kube-system", Name: "web"},
	})
	if err == nil {
		t.Fatalf("namespace denial unexpectedly allowed: %+v", denied)
	}
	if denied.Session.Status != StatusDenied {
		t.Fatalf("denied session = %+v", denied.Session)
	}

	type execOutcome struct {
		res ExecResult
		err error
	}
	done := make(chan execOutcome, 1)
	go func() {
		r, e := svc.Exec(ctx, trace, ExecRequest{
			TargetKey: target.Key, AccountKey: account.Key,
			K8s: &K8sRequest{Verb: "delete", Resource: "pods", Namespace: "default", Name: "web"},
		})
		done <- execOutcome{res: r, err: e}
	}()
	var waiting Session
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		sessions, listErr := svc.Sessions(ctx, SessionFilter{TargetKey: target.Key, Status: StatusWaitingApproval, Limit: 10})
		if listErr == nil && len(sessions) > 0 {
			waiting = sessions[0]
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if waiting.Key == "" {
		t.Fatal("destructive k8s delete never reached waiting_approval")
	}
	if _, err := svc.Approve(ctx, waiting.Key, "cli-human", "approved for test"); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	select {
	case out := <-done:
		if out.err != nil {
			t.Fatalf("approved delete err = %v", out.err)
		}
		if out.res.Session.Status != StatusClosed || out.res.K8s == nil || out.res.K8s.StatusCode != http.StatusOK {
			t.Fatalf("approved result = session=%+v k8s=%+v", out.res.Session, out.res.K8s)
		}
		if out.res.Session.PolicySnapshot == nil {
			t.Fatalf("missing policy snapshot")
		}
		deleteEvents, err := svc.Events(ctx, waiting.Key)
		if err != nil {
			t.Fatal(err)
		}
		assertEventKinds(t, deleteEvents, EventApprovalRequested, EventApprovalDecided,
			EventConnected, EventCommandStarted, EventK8sExecuted, EventCommandCompleted, EventSessionClosed)
	case <-time.After(5 * time.Second):
		t.Fatal("approved k8s delete did not finish")
	}
	if !deleted {
		t.Fatalf("delete request never reached API server; paths=%v", paths)
	}
	if destructive.Key == "" {
		t.Fatal("missing destructive grant")
	}
}
