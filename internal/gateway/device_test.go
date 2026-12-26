package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newDeviceTestConfig(t *testing.T, upstream string) (*Server, string) {
	t.Helper()
	cfg := newTestConfig(upstream)
	cfg.Auth = "device"
	cfg.Token = ""
	cfg.TokenFile = filepath.Join(t.TempDir(), "tokens.json")
	srv := NewServer(cfg)
	srv.devices = map[string]*deviceSession{}
	srv.approvalFails = map[string]*deviceFailWindow{}
	return srv, cfg.TokenFile
}

func decodeJSONBody(t *testing.T, resp *http.Response, out interface{}) {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			t.Fatalf("decode %q: %v", body, err)
		}
	}
}

func requestDeviceCode(t *testing.T, base string) deviceCodeResponse {
	t.Helper()
	resp, err := http.Post(base+"/auth/device/code", "application/json",
		strings.NewReader(`{"client_name":"test-laptop"}`))
	if err != nil {
		t.Fatalf("request device code: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		t.Fatalf("device code status = %d body=%s", resp.StatusCode, body)
	}
	var start deviceCodeResponse
	decodeJSONBody(t, resp, &start)
	if start.DeviceCode == "" || start.UserCode == "" {
		t.Fatalf("incomplete device code response: %+v", start)
	}
	return start
}

func pollDeviceToken(t *testing.T, base, deviceCode string) (int, deviceTokenResponse) {
	t.Helper()
	payload, _ := json.Marshal(map[string]string{"device_code": deviceCode})
	resp, err := http.Post(base+"/auth/device/token", "application/json", strings.NewReader(string(payload)))
	if err != nil {
		t.Fatalf("poll token: %v", err)
	}
	var out deviceTokenResponse
	decodeJSONBody(t, resp, &out)
	return resp.StatusCode, out
}

func pollDeviceError(t *testing.T, base, deviceCode string) (int, string) {
	t.Helper()
	payload, _ := json.Marshal(map[string]string{"device_code": deviceCode})
	resp, err := http.Post(base+"/auth/device/token", "application/json", strings.NewReader(string(payload)))
	if err != nil {
		t.Fatalf("poll token: %v", err)
	}
	var out deviceErrorResponse
	decodeJSONBody(t, resp, &out)
	return resp.StatusCode, out.Error
}

func approveDevice(t *testing.T, h http.Handler, remoteAddr, userCode, action string) *httptest.ResponseRecorder {
	t.Helper()
	form := url.Values{}
	form.Set("user_code", userCode)
	if action != "" {
		form.Set("action", action)
	}
	req := httptest.NewRequest("POST", "/auth/device/approve", strings.NewReader(form.Encode()))
	req.RemoteAddr = remoteAddr
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestAuthStatusEndpoint(t *testing.T) {
	srv, _ := newDeviceTestConfig(t, "http://127.0.0.1:1")
	ts := httptest.NewServer(srv.guard(srv.routes()))
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/auth/status")
	if err != nil {
		t.Fatal(err)
	}
	var status gatewayAuthStatusResponse
	decodeJSONBody(t, resp, &status)
	if !status.AuthRequired || !status.DeviceLogin {
		t.Errorf("auth status = %+v, want auth_required + device_login", status)
	}

	// Explicitly disabling auth (and no static token) reports not required.
	cfg := newTestConfig("http://127.0.0.1:1")
	cfg.TokenFile = filepath.Join(t.TempDir(), "tokens.json")
	open := NewServer(cfg)
	openTS := httptest.NewServer(open.guard(open.routes()))
	defer openTS.Close()
	resp, err = http.Get(openTS.URL + "/auth/status")
	if err != nil {
		t.Fatal(err)
	}
	decodeJSONBody(t, resp, &status)
	if status.AuthRequired {
		t.Errorf("open gateway auth_required = true, want false")
	}
}

type gatewayAuthStatusResponse struct {
	AuthRequired bool `json:"auth_required"`
	DeviceLogin  bool `json:"device_login"`
}

func TestDeviceCodeLoginFlow(t *testing.T) {
	var upstreamHeaders []http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHeaders = append(upstreamHeaders, r.Header.Clone())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	srv, tokenFile := newDeviceTestConfig(t, upstream.URL)
	h := srv.guard(srv.routes())
	ts := httptest.NewServer(h)
	defer ts.Close()

	// Remote requests are rejected before login when Auth=device.
	remoteReq := func(method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "10.0.0.5:4321"
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := remoteReq("POST", "/v1/chat/completions", `{"model":"t","messages":[]}`, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("remote before login: status = %d, want 401", w.Code)
	}
	if w := remoteReq("GET", "/stats", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("remote /stats before login: status = %d, want 401", w.Code)
	}

	start := requestDeviceCode(t, ts.URL)
	if len(start.UserCode) != 9 || start.UserCode[4] != '-' {
		t.Errorf("user_code = %q, want formatted XXXX-XXXX", start.UserCode)
	}
	if start.ExpiresIn != int(deviceCodeTTL/time.Second) || start.Interval != int(devicePollInterval/time.Second) {
		t.Errorf("expires_in=%d interval=%d", start.ExpiresIn, start.Interval)
	}
	if start.VerificationURI != ts.URL+"/auth/device" {
		t.Errorf("verification_uri = %q, want %q", start.VerificationURI, ts.URL+"/auth/device")
	}
	if !strings.Contains(start.VerificationURIComplete, "code=") {
		t.Errorf("verification_uri_complete = %q, want code query", start.VerificationURIComplete)
	}

	// First poll: pending. Immediate second poll: slow_down.
	if code, errCode := pollDeviceError(t, ts.URL, start.DeviceCode); code != http.StatusBadRequest || errCode != "authorization_pending" {
		t.Fatalf("first poll = %d %q, want 400 authorization_pending", code, errCode)
	}
	if code, errCode := pollDeviceError(t, ts.URL, start.DeviceCode); code != http.StatusBadRequest || errCode != "slow_down" {
		t.Fatalf("second poll = %d %q, want 400 slow_down", code, errCode)
	}

	// Verification page serves the embedded SPA without authentication.
	pageResp := remoteReq("GET", "/auth/device?code="+url.QueryEscape(start.UserCode), "", nil)
	if pageResp.Code != http.StatusOK {
		t.Fatalf("verification page status = %d, want 200", pageResp.Code)
	}
	pageBody := pageResp.Body.String()
	if !strings.Contains(pageBody, `id="root"`) || !strings.Contains(pageBody, "/ui/assets/") {
		t.Errorf("verification page missing embedded SPA shell:\n%s", pageBody)
	}
	assetPath := firstUIAssetPath(t, pageBody)
	if w := remoteReq("GET", assetPath, "", nil); w.Code != http.StatusOK {
		t.Fatalf("public UI asset %s status = %d, want 200", assetPath, w.Code)
	}
	if w := remoteReq("GET", "/ui/", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("remote /ui/ without token: status = %d, want 401", w.Code)
	}

	// Invalid code is rejected; valid code approves (case/hyphen insensitive).
	if w := approveDevice(t, h, "10.0.0.5:4321", "ZZZZ-ZZZZ", "approve"); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid code approve status = %d, want 400", w.Code)
	} else if !strings.Contains(w.Body.String(), "验证码无效或已过期") {
		t.Errorf("invalid code response = %s", w.Body.String())
	}
	if w := approveDevice(t, h, "10.0.0.5:4321", strings.ToLower(strings.ReplaceAll(start.UserCode, "-", " ")), "approve"); w.Code != http.StatusOK {
		t.Fatalf("approve status = %d, want 200 (body=%s)", w.Code, w.Body.String())
	}
	approveResp := approveDevice(t, h, "10.0.0.5:4321", start.UserCode, "approve")
	var result struct {
		Title   string `json:"title"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(approveResp.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode approve response: %v (body=%s)", err, approveResp.Body.String())
	}
	if !strings.Contains(result.Title, "已批准") || !strings.Contains(result.Message, "验证码已确认") {
		t.Fatalf("approve response = %+v", result)
	}

	code, tok := pollDeviceToken(t, ts.URL, start.DeviceCode)
	if code != http.StatusOK {
		t.Fatalf("token poll status = %d", code)
	}
	if tok.AccessToken == "" || !strings.HasPrefix(tok.AccessToken, issuedTokenPrefix) || tok.TokenType != "Bearer" {
		t.Fatalf("token response = %+v", tok)
	}
	rawToken := tok.AccessToken

	// A device code can only be redeemed once.
	if code, errCode := pollDeviceError(t, ts.URL, start.DeviceCode); code != http.StatusBadRequest || errCode != "invalid_grant" {
		t.Errorf("second token poll = %d %q, want 400 invalid_grant", code, errCode)
	}

	// The tokens file is owner-only, hashed, and records metadata.
	info, err := os.Stat(tokenFile)
	if err != nil {
		t.Fatalf("tokens file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Errorf("tokens file mode = %o, want 0600", perm)
	}
	data, err := os.ReadFile(tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), rawToken) {
		t.Error("tokens file contains raw token")
	}
	if !strings.Contains(string(data), hashToken(rawToken)) || !strings.Contains(string(data), `"test-laptop"`) {
		t.Errorf("tokens file missing hash/name:\n%s", data)
	}

	// Remote API accepts the issued token in each supported header and strips it.
	body := `{"model":"t","messages":[]}`
	cases := []struct {
		name    string
		headers map[string]string
		strip   string
	}{
		{"x-silphium-token", map[string]string{"X-Silphium-Token": rawToken}, "X-Silphium-Token"},
		{"bearer", map[string]string{"Authorization": "Bearer " + rawToken}, "Authorization"},
		{"x-api-key", map[string]string{"x-api-key": rawToken}, "x-api-key"},
	}
	for _, tc := range cases {
		upstreamHeaders = nil
		w := remoteReq("POST", "/v1/chat/completions", body, tc.headers)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", tc.name, w.Code)
		}
		if len(upstreamHeaders) != 1 {
			t.Fatalf("%s: upstream hits = %d, want 1", tc.name, len(upstreamHeaders))
		}
		if got := upstreamHeaders[0].Get(tc.strip); got != "" {
			t.Errorf("%s: gateway token leaked upstream as %q", tc.name, got)
		}
	}

	// Loopback remains trusted without a token.
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:9999"
	req.Host = "127.0.0.1:20188"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("loopback API status = %d, want 200", w.Code)
	}

	// Revoking the token revokes remote access immediately (the running
	// token store re-syncs from disk).
	records, err := ListTokens(tokenFile)
	if err != nil || len(records) != 1 {
		t.Fatalf("ListTokens = %v, %v; want 1 record", records, err)
	}
	removed, err := RevokeToken(tokenFile, records[0].ID)
	if err != nil || !removed {
		t.Fatalf("RevokeToken = %v, %v; want removed", removed, err)
	}
	if w := remoteReq("POST", "/v1/chat/completions", body, map[string]string{"Authorization": "Bearer " + rawToken}); w.Code != http.StatusUnauthorized {
		t.Errorf("revoked token status = %d, want 401", w.Code)
	}
}

func TestDeviceCodeDeny(t *testing.T) {
	srv, _ := newDeviceTestConfig(t, "http://127.0.0.1:1")
	h := srv.guard(srv.routes())
	ts := httptest.NewServer(h)
	defer ts.Close()

	start := requestDeviceCode(t, ts.URL)
	if w := approveDevice(t, h, "10.0.0.5:4321", start.UserCode, "deny"); w.Code != http.StatusOK {
		t.Fatalf("deny status = %d", w.Code)
	}
	if code, errCode := pollDeviceError(t, ts.URL, start.DeviceCode); code != http.StatusBadRequest || errCode != "access_denied" {
		t.Fatalf("poll after deny = %d %q, want 400 access_denied", code, errCode)
	}
	// The denied session is consumed.
	if code, errCode := pollDeviceError(t, ts.URL, start.DeviceCode); code != http.StatusBadRequest || errCode != "invalid_grant" {
		t.Errorf("poll after deny again = %d %q, want invalid_grant", code, errCode)
	}
}

func TestDeviceCodeExpired(t *testing.T) {
	srv, _ := newDeviceTestConfig(t, "http://127.0.0.1:1")
	ts := httptest.NewServer(srv.guard(srv.routes()))
	defer ts.Close()

	start := requestDeviceCode(t, ts.URL)
	srv.deviceMu.Lock()
	for _, sess := range srv.devices {
		sess.ExpiresAt = time.Now().Add(-time.Second)
	}
	srv.deviceMu.Unlock()

	if code, errCode := pollDeviceError(t, ts.URL, start.DeviceCode); code != http.StatusBadRequest || errCode != "expired_token" {
		t.Fatalf("expired poll = %d %q, want 400 expired_token", code, errCode)
	}
	if w := approveDevice(t, srv.guard(srv.routes()), "10.0.0.5:4321", start.UserCode, "approve"); w.Code != http.StatusBadRequest {
		t.Errorf("approve expired code status = %d, want 400", w.Code)
	}
}

func TestDeviceApproveRateLimited(t *testing.T) {
	srv, _ := newDeviceTestConfig(t, "http://127.0.0.1:1")
	h := srv.guard(srv.routes())
	ts := httptest.NewServer(h)
	defer ts.Close()

	start := requestDeviceCode(t, ts.URL)
	for i := 0; i < deviceMaxFailures; i++ {
		if w := approveDevice(t, h, "10.0.0.9:1234", "ZZZZ-ZZZZ", "approve"); w.Code != http.StatusBadRequest {
			t.Fatalf("failure %d status = %d, want 400", i, w.Code)
		}
	}
	if w := approveDevice(t, h, "10.0.0.9:1234", start.UserCode, "approve"); w.Code != http.StatusTooManyRequests {
		t.Errorf("valid approve after max failures status = %d, want 429", w.Code)
	}
	// A different client IP is unaffected.
	if w := approveDevice(t, h, "10.0.0.10:1234", start.UserCode, "approve"); w.Code != http.StatusOK {
		t.Errorf("approve from another IP status = %d, want 200", w.Code)
	}
}

func TestDeviceCodeEndpointLimitsAndMethods(t *testing.T) {
	srv, _ := newDeviceTestConfig(t, "http://127.0.0.1:1")
	ts := httptest.NewServer(srv.guard(srv.routes()))
	defer ts.Close()

	// Wrong method.
	resp, err := http.Get(ts.URL + "/auth/device/code")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET /auth/device/code status = %d, want 405", resp.StatusCode)
	}

	// Missing device_code.
	resp, err = http.Post(ts.URL+"/auth/device/token", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var errResp deviceErrorResponse
	decodeJSONBody(t, resp, &errResp)
	if resp.StatusCode != http.StatusBadRequest || errResp.Error != "invalid_request" {
		t.Errorf("missing device_code = %d %q, want 400 invalid_request", resp.StatusCode, errResp.Error)
	}

	// Pending session cap.
	srv.deviceMu.Lock()
	for i := 0; i < deviceMaxPending; i++ {
		srv.devices[string(rune('a'+i%26))+strings.Repeat("x", i+1)] = &deviceSession{
			DeviceCode: string(rune('a'+i%26)) + strings.Repeat("x", i+1),
			ExpiresAt:  time.Now().Add(time.Minute),
		}
	}
	srv.deviceMu.Unlock()
	resp, err = http.Post(ts.URL+"/auth/device/code", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("pending cap status = %d, want 429", resp.StatusCode)
	}
}

func TestGuardDeviceAuthReload(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	cfg := newTestConfig(upstream.URL)
	cfg.TokenFile = filepath.Join(t.TempDir(), "tokens.json")
	srv := NewServer(cfg)
	h := srv.guard(srv.routes())

	call := func() int {
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"t","messages":[]}`))
		req.RemoteAddr = "10.0.0.5:4321"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	if code := call(); code != http.StatusOK {
		t.Fatalf("open gateway remote status = %d, want 200", code)
	}

	next := newTestConfig(upstream.URL)
	next.Auth = "device"
	next.TokenFile = cfg.TokenFile
	if err := srv.Reload(next); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if code := call(); code != http.StatusUnauthorized {
		t.Errorf("auth=device remote status = %d, want 401", code)
	}
}
