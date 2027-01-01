package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/access"
)

type stubAccessService struct {
	targets     []access.Target
	lastTrace   access.TraceContext
	lastReq     access.ExecRequest
	lastTarget  access.Target
	lastGrant   access.Grant
	lastActor   string
	lastComment string
	lastSession string
	lastFilter  access.SessionFilter
	execResult  access.ExecResult
	execErr     error

	// recording fields for the CMDB-derived target tests
	grants      []access.Grant
	putTargets  []access.Target
	putAccounts []access.Account
	putGrants   []access.Grant
}

func (s *stubAccessService) Targets(context.Context) ([]access.Target, error) {
	if s.targets != nil {
		return s.targets, nil
	}
	return []access.Target{{Key: "web", Kind: access.TargetKindSSH, Address: "10.0.0.1", Port: 22, Enabled: true}}, nil
}
func (s *stubAccessService) PutTarget(_ context.Context, target access.Target, actor string) (access.Target, error) {
	s.lastTarget, s.lastActor = target, actor
	s.putTargets = append(s.putTargets, target)
	return target, nil
}
func (s *stubAccessService) Gateways(context.Context) ([]access.Gateway, error) {
	return []access.Gateway{{Key: "bastion", Address: "10.0.0.9", Port: 22, Enabled: true}}, nil
}
func (s *stubAccessService) PutGateway(_ context.Context, gateway access.Gateway, actor string) (access.Gateway, error) {
	s.lastActor = actor
	return gateway, nil
}
func (s *stubAccessService) Accounts(context.Context, string) ([]access.Account, error) {
	return nil, nil
}
func (s *stubAccessService) PutAccount(_ context.Context, account access.Account, actor string) (access.Account, error) {
	s.lastActor = actor
	s.putAccounts = append(s.putAccounts, account)
	return account, nil
}
func (s *stubAccessService) Grants(context.Context, string) ([]access.Grant, error) {
	return s.grants, nil
}
func (s *stubAccessService) PutGrant(_ context.Context, grant access.Grant, actor string) (access.Grant, error) {
	s.lastGrant, s.lastActor = grant, actor
	s.putGrants = append(s.putGrants, grant)
	return grant, nil
}
func (s *stubAccessService) Exec(_ context.Context, trace access.TraceContext, req access.ExecRequest) (access.ExecResult, error) {
	s.lastTrace, s.lastReq = trace, req
	return s.execResult, s.execErr
}
func (s *stubAccessService) Session(_ context.Context, key string) (access.Session, error) {
	s.lastSession = key
	return access.Session{Key: key, Status: access.StatusClosed}, nil
}
func (s *stubAccessService) Sessions(_ context.Context, filter access.SessionFilter) ([]access.Session, error) {
	s.lastFilter = filter
	return []access.Session{{Key: "as_listed", Status: access.StatusActive}}, nil
}
func (s *stubAccessService) Events(_ context.Context, key string) ([]access.Event, error) {
	s.lastSession = key
	return []access.Event{{SessionKey: key, Seq: 1, Kind: access.EventSessionCreated}}, nil
}
func (s *stubAccessService) Recording(_ context.Context, key string) (access.RecordingView, error) {
	s.lastSession = key
	return access.RecordingView{SessionKey: key, Format: access.FormatExecJSONL, Content: "{}\n"}, nil
}
func (s *stubAccessService) Cancel(_ context.Context, key, actor, reason string) (access.Session, error) {
	s.lastSession, s.lastActor, s.lastComment = key, actor, reason
	return access.Session{Key: key, Status: access.StatusCancelled}, nil
}
func (s *stubAccessService) Approve(_ context.Context, key, actor, comment string) (access.Session, error) {
	s.lastSession, s.lastActor, s.lastComment = key, actor, comment
	return access.Session{Key: key, Status: access.StatusActive}, nil
}
func (s *stubAccessService) Reject(_ context.Context, key, actor, reason string) (access.Session, error) {
	s.lastSession, s.lastActor, s.lastComment = key, actor, reason
	return access.Session{Key: key, Status: access.StatusDenied}, nil
}
func (s *stubAccessService) TrustHostKey(_ context.Context, key, actor string) (access.HostKey, error) {
	s.lastSession, s.lastActor = key, actor
	return access.HostKey{Key: "hk_1", SessionKey: key, Status: access.HostKeyTrusted, ApprovedBy: actor}, nil
}

func TestAccessExecRoutePassesTraceAndReturnsSessionOnHostKeyError(t *testing.T) {
	stub := &stubAccessService{
		execResult: access.ExecResult{Session: access.Session{
			Key: "as_hostkey", Status: access.StatusFailed,
			HostKeyAddress: "10.0.0.1:22", HostKeyFingerprint: "SHA256:abc",
		}},
		execErr: access.ErrHostKeyUntrusted,
	}
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.SetAccess(stub)

	w := doChatRequest(srv.routes(), http.MethodPost, "/api/access/exec",
		`{"target":"web","argv":["uptime"],"effect":"read"}`, func(r *http.Request) {
			r.Header.Set("X-Silphium-Actor", `{"bot_key":"mcp","session_id":"s1","turn_id":"t1"}`)
			r.Header.Set("X-Silphium-Run", "r1")
		})
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	var payload struct {
		Error   string          `json:"error"`
		Kind    string          `json:"kind"`
		Session *access.Session `json:"session"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Kind != "host_key_untrusted" || payload.Session == nil || payload.Session.Key != "as_hostkey" {
		t.Fatalf("payload = %+v", payload)
	}
	if stub.lastTrace.Actor != "mcp" || stub.lastTrace.SessionID != "s1" ||
		stub.lastTrace.TurnID != "t1" || stub.lastTrace.RunID != "r1" {
		t.Fatalf("trace = %+v", stub.lastTrace)
	}
	if len(stub.lastReq.Argv) != 1 || stub.lastReq.Argv[0] != "uptime" || stub.lastReq.Effect != "read" {
		t.Fatalf("req = %+v", stub.lastReq)
	}
}

func TestAccessTargetPostDefaultsEnabled(t *testing.T) {
	stub := &stubAccessService{}
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.SetAccess(stub)
	w := doChatRequest(srv.routes(), http.MethodPost, "/api/access/targets",
		`{"key":"web","kind":"ssh","address":"10.0.0.1"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	if !stub.lastTarget.Enabled {
		t.Fatal("target enabled should default true")
	}
	if stub.lastActor != "api" {
		t.Fatalf("actor = %q, want api", stub.lastActor)
	}
}

func TestAccessDecisionAndTrustRoutes(t *testing.T) {
	stub := &stubAccessService{}
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.SetAccess(stub)
	h := srv.routes()

	w := doChatRequest(h, http.MethodPost, "/api/access/sessions/as_1/approve", `{"comment":"ok"}`, func(r *http.Request) {
		r.Header.Set("X-Silphium-Actor", "human")
	})
	if w.Code != http.StatusOK || stub.lastSession != "as_1" || stub.lastActor != "human" || stub.lastComment != "ok" {
		t.Fatalf("approve status=%d session=%q actor=%q comment=%q body=%s",
			w.Code, stub.lastSession, stub.lastActor, stub.lastComment, w.Body.String())
	}

	w = doChatRequest(h, http.MethodPost, "/api/access/sessions/as_1/reject", `{"reason":"no"}`, nil)
	if w.Code != http.StatusOK || stub.lastComment != "no" {
		t.Fatalf("reject status=%d reason=%q", w.Code, stub.lastComment)
	}

	w = doChatRequest(h, http.MethodPost, "/api/access/sessions/as_1/trust-host-key", "", func(r *http.Request) {
		r.Header.Set("X-Silphium-Actor", "human")
	})
	if w.Code != http.StatusOK || stub.lastActor != "human" {
		t.Fatalf("trust status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestAccessRoutesUnavailableWithoutService(t *testing.T) {
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	for _, path := range []string{"/api/access/targets", "/api/access/sessions", "/api/access/sessions/as_1"} {
		w := doChatRequest(srv.routes(), http.MethodGet, path, "", nil)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("GET %s status = %d, want 503", path, w.Code)
		}
	}
}

func TestAccessExecRejectsUnknownFields(t *testing.T) {
	stub := &stubAccessService{}
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.SetAccess(stub)
	w := doChatRequest(srv.routes(), http.MethodPost, "/api/access/exec",
		`{"target":"web","argv":["id"],"password":"leak"}`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "unknown field") {
		t.Fatalf("body = %s", w.Body.String())
	}
}

func TestAccessGatewayPostDefaultsEnabled(t *testing.T) {
	stub := &stubAccessService{}
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.SetAccess(stub)
	w := doChatRequest(srv.routes(), http.MethodPost, "/api/access/gateways",
		`{"key":"bastion","address":"10.0.0.9","username":"ops","auth_type":"ssh_key","secret_ref":"env://GW"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"enabled":true`) {
		t.Fatalf("gateway enabled should default true: %s", w.Body.String())
	}
	w = doChatRequest(srv.routes(), http.MethodGet, "/api/access/gateways", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "bastion") {
		t.Fatalf("list gateways status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestAccessExecPassesShellAndSFTPFields(t *testing.T) {
	stub := &stubAccessService{}
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.SetAccess(stub)
	h := srv.routes()
	body := `{"target":"web","shell":true,"input":"ZWNobyBoaQo=","effect":"write"}`
	w := doChatRequest(h, http.MethodPost, "/api/access/exec", body, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("shell status = %d, body=%s", w.Code, w.Body.String())
	}
	if !stub.lastReq.Shell || string(stub.lastReq.Input) != "echo hi\n" {
		t.Fatalf("shell req = %+v", stub.lastReq)
	}
	body = `{"target":"web","sftp":true,"sftp_op":"upload","remote_path":"/tmp/a","content":"ZGF0YQ=="}`
	w = doChatRequest(h, http.MethodPost, "/api/access/exec", body, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("sftp status = %d, body=%s", w.Code, w.Body.String())
	}
	if !stub.lastReq.SFTP || stub.lastReq.SFTPOp != "upload" || string(stub.lastReq.Content) != "data" {
		t.Fatalf("sftp req = %+v", stub.lastReq)
	}
}

func TestAccessDBQueryTargetAndGrantFields(t *testing.T) {
	stub := &stubAccessService{}
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.SetAccess(stub)
	h := srv.routes()

	w := doChatRequest(h, http.MethodPost, "/api/access/exec",
		`{"target":"pg","query":"SELECT id FROM users","effect":"read"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("query exec status = %d, body=%s", w.Code, w.Body.String())
	}
	if stub.lastReq.Query != "SELECT id FROM users" || len(stub.lastReq.Argv) != 0 {
		t.Fatalf("query req = %+v", stub.lastReq)
	}

	w = doChatRequest(h, http.MethodPost, "/api/access/targets",
		`{"key":"pg","kind":"db","address":"10.0.0.2","port":5432,"engine":"postgres","database":"app","tls":true}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("target status = %d, body=%s", w.Code, w.Body.String())
	}
	if stub.lastTarget.Kind != access.TargetKindDB || stub.lastTarget.Engine != "postgres" ||
		stub.lastTarget.Database != "app" || !stub.lastTarget.TLS {
		t.Fatalf("target = %+v", stub.lastTarget)
	}

	w = doChatRequest(h, http.MethodPost, "/api/access/grants",
		`{"key":"g-db","target_key":"pg","effect":"read","query_allow":["^select "],"query_deny":["pg_sleep"]}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("grant status = %d, body=%s", w.Code, w.Body.String())
	}
	if len(stub.lastGrant.QueryAllow) != 1 || stub.lastGrant.QueryAllow[0] != "^select " ||
		len(stub.lastGrant.QueryDeny) != 1 || stub.lastGrant.QueryDeny[0] != "pg_sleep" {
		t.Fatalf("grant = %+v", stub.lastGrant)
	}
}

func TestAccessTraceHeadersOverrideActorJSON(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/access/sessions", nil)
	req.Header.Set("X-Silphium-Actor", `{"bot_key":"mcp","session_id":"s1"}`)
	req.Header.Set("X-Silphium-Trace", `{"actor":"explicit","profile_key":"prod"}`)
	req.Header.Set("X-Silphium-Step", "step-9")
	trace := accessTraceFromRequest(req)
	if trace.Actor != "explicit" || trace.SessionID != "s1" || trace.ProfileKey != "prod" || trace.StepID != "step-9" {
		t.Fatalf("trace = %+v", trace)
	}
	if accessHTTPStatus(access.ErrHostKeyUntrusted) != http.StatusForbidden {
		t.Fatal("host key error should map to 403")
	}
}

func TestAccessAccountAndGrantRoutes(t *testing.T) {
	stub := &stubAccessService{}
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.SetAccess(stub)
	h := srv.routes()

	w := doChatRequest(h, http.MethodGet, "/api/access/accounts?target=web", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list accounts status = %d, body=%s", w.Code, w.Body.String())
	}
	w = doChatRequest(h, http.MethodPost, "/api/access/accounts",
		`{"key":"ops","target_key":"web","auth_type":"ssh_key","username":"root","secret_ref":"env://OPS","default":true}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("put account status = %d, body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"default":true`) || !strings.Contains(w.Body.String(), `"enabled":true`) {
		t.Fatalf("account defaults = %s", w.Body.String())
	}
	w = doChatRequest(h, http.MethodPost, "/api/access/accounts", ``, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("empty account body status = %d, body=%s", w.Code, w.Body.String())
	}

	w = doChatRequest(h, http.MethodGet, "/api/access/grants?target=web", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list grants status = %d, body=%s", w.Code, w.Body.String())
	}
	w = doChatRequest(h, http.MethodPost, "/api/access/grants",
		`{"key":"g1","target_key":"web","effect":"allow","argv_allow":[["uptime"]],"allow_shell":true}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("put grant status = %d, body=%s", w.Code, w.Body.String())
	}
	if len(stub.lastGrant.ArgvAllow) != 1 || stub.lastGrant.ArgvAllow[0][0] != "uptime" || !stub.lastGrant.AllowShell {
		t.Fatalf("grant = %+v", stub.lastGrant)
	}
}

func TestAccessSessionListDetailEventsRecordingRoutes(t *testing.T) {
	stub := &stubAccessService{}
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.SetAccess(stub)
	h := srv.routes()

	w := doChatRequest(h, http.MethodGet, "/api/access/sessions?target=web&status=pending&trace=tr1&limit=7", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "as_listed") {
		t.Fatalf("list sessions status=%d body=%s", w.Code, w.Body.String())
	}
	if stub.lastFilter.TargetKey != "web" || stub.lastFilter.Status != "pending" ||
		stub.lastFilter.TraceID != "tr1" || stub.lastFilter.Limit != 7 {
		t.Fatalf("filter = %+v", stub.lastFilter)
	}

	w = doChatRequest(h, http.MethodGet, "/api/access/sessions?limit=abc", "", nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid limit status=%d body=%s", w.Code, w.Body.String())
	}
	w = doChatRequest(h, http.MethodGet, "/api/access/sessions?limit=0", "", nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("zero limit status=%d body=%s", w.Code, w.Body.String())
	}

	w = doChatRequest(h, http.MethodGet, "/api/access/sessions/as_1", "", nil)
	if w.Code != http.StatusOK || stub.lastSession != "as_1" || !strings.Contains(w.Body.String(), `"as_1"`) {
		t.Fatalf("session detail status=%d body=%s", w.Code, w.Body.String())
	}

	w = doChatRequest(h, http.MethodGet, "/api/access/sessions/as_1/events", "", nil)
	if w.Code != http.StatusOK || stub.lastSession != "as_1" || !strings.Contains(w.Body.String(), "session.created") {
		t.Fatalf("events status=%d body=%s", w.Code, w.Body.String())
	}

	w = doChatRequest(h, http.MethodGet, "/api/access/sessions/as_1/recording", "", nil)
	if w.Code != http.StatusOK || stub.lastSession != "as_1" || !strings.Contains(w.Body.String(), "exec-jsonl") {
		t.Fatalf("recording status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestAccessSessionCancelRoute(t *testing.T) {
	stub := &stubAccessService{}
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.SetAccess(stub)
	h := srv.routes()

	w := doChatRequest(h, http.MethodPost, "/api/access/sessions/as_1/cancel", `{"comment":"operator cancel"}`, func(r *http.Request) {
		r.Header.Set("X-Silphium-Actor", "human")
	})
	if w.Code != http.StatusOK || stub.lastSession != "as_1" ||
		stub.lastActor != "human" || stub.lastComment != "operator cancel" {
		t.Fatalf("cancel status=%d session=%q actor=%q reason=%q body=%s",
			w.Code, stub.lastSession, stub.lastActor, stub.lastComment, w.Body.String())
	}
	w = doChatRequest(h, http.MethodPost, "/api/access/sessions/as_1/cancel", `{"reason":"stop"}`, nil)
	if w.Code != http.StatusOK || stub.lastComment != "stop" {
		t.Fatalf("cancel reason status=%d reason=%q", w.Code, stub.lastComment)
	}
	w = doChatRequest(h, http.MethodPost, "/api/access/sessions/as_1/cancel", `{"bogus":true}`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("cancel invalid body status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestAccessErrorResponseMapping(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{nil, http.StatusOK},
		{access.ErrValidation, http.StatusBadRequest},
		{access.ErrNotFound, http.StatusNotFound},
		{access.ErrExists, http.StatusConflict},
		{access.ErrConflict, http.StatusConflict},
		{access.ErrSessionClosed, http.StatusConflict},
		{access.ErrUnsupportedProtocol, http.StatusNotImplemented},
		{access.ErrRecordingLimit, http.StatusRequestEntityTooLarge},
		{access.ErrOutputLimit, http.StatusRequestEntityTooLarge},
		{access.ErrTimeout, http.StatusGatewayTimeout},
		{access.ErrConnectFailed, http.StatusBadGateway},
		{access.ErrExecFailed, http.StatusBadGateway},
		{access.ErrSecretUnavailable, http.StatusFailedDependency},
		{access.ErrDenied, http.StatusForbidden},
		{access.ErrApprovalRequired, http.StatusForbidden},
		{access.ErrApprovalRejected, http.StatusForbidden},
		{access.ErrHostKeyUntrusted, http.StatusForbidden},
		{access.ErrHostKeyMismatch, http.StatusForbidden},
		{access.ErrHostKeyRejected, http.StatusForbidden},
		{err: &testAccessError{}, want: http.StatusInternalServerError},
	}
	for _, tc := range cases {
		if got := accessHTTPStatus(tc.err); got != tc.want {
			t.Errorf("accessHTTPStatus(%v) = %d, want %d", tc.err, got, tc.want)
		}
	}
	rec := httptest.NewRecorder()
	writeAccessError(rec, access.ErrValidation)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"kind":"validation"`) {
		t.Fatalf("writeAccessError code=%d body=%s", rec.Code, rec.Body.String())
	}
}

type testAccessError struct{}

func (*testAccessError) Error() string { return "boom" }
