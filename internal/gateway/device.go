package gateway

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Device Authorization Grant (RFC 8628) settings.
const (
	deviceCodeTTL       = 5 * time.Minute
	devicePollInterval  = 2 * time.Second
	deviceMaxPending    = 64
	deviceMaxFailures   = 10
	deviceFailWindowTTL = time.Minute
	deviceRequestLimit  = 16 << 10
	userCodeAlphabet    = "BCDFGHJKLMNPQRSTVWXYZ23456789"
	userCodeRawLength   = 8
	defaultDeviceName   = "device"
)

// deviceSession is a pending device-code login. It lives only in memory: a
// gateway restart invalidates pending logins, while issued tokens persist.
type deviceSession struct {
	DeviceCode string
	UserCode   string // display form, e.g. "ABCD-EFGH"
	Name       string
	ExpiresAt  time.Time
	Interval   time.Duration
	LastPoll   time.Time
	Approved   bool
	Denied     bool
	TokenRaw   string
}

type deviceFailWindow struct {
	count int
	reset time.Time
}

type deviceCodeResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete,omitempty"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

type deviceTokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
}

type deviceErrorResponse struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description,omitempty"`
}

func newDeviceSession(name string) (*deviceSession, error) {
	deviceBytes := make([]byte, 32)
	if _, err := rand.Read(deviceBytes); err != nil {
		return nil, fmt.Errorf("generate device code: %w", err)
	}
	userRaw, err := randomFromAlphabet(userCodeRawLength, userCodeAlphabet)
	if err != nil {
		return nil, fmt.Errorf("generate user code: %w", err)
	}
	name = sanitizeTokenName(name)
	if name == "" {
		name = defaultDeviceName
	}
	return &deviceSession{
		DeviceCode: base64.RawURLEncoding.EncodeToString(deviceBytes),
		UserCode:   formatUserCode(userRaw),
		Name:       name,
		ExpiresAt:  time.Now().Add(deviceCodeTTL),
		Interval:   devicePollInterval,
	}, nil
}

func randomFromAlphabet(n int, alphabet string) (string, error) {
	if alphabet == "" {
		return "", errors.New("empty alphabet")
	}
	max := big.NewInt(int64(len(alphabet)))
	var b strings.Builder
	b.Grow(n)
	for i := 0; i < n; i++ {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b.WriteByte(alphabet[v.Int64()])
	}
	return b.String(), nil
}

func formatUserCode(raw string) string {
	raw = strings.ToUpper(raw)
	if len(raw) == userCodeRawLength {
		return raw[:4] + "-" + raw[4:]
	}
	return raw
}

// normalizeUserCode makes "abcd efgh", "ABCD-EFGH" and "abcdefgh" compare equal.
func normalizeUserCode(in string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(in)) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func writeJSONStatus(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		fmt.Printf("encode auth response: %v\n", err)
	}
}

func writeDeviceError(w http.ResponseWriter, status int, code, desc string) {
	writeJSONStatus(w, status, deviceErrorResponse{Error: code, ErrorDescription: desc})
}

func methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	writeDeviceError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
}

// readDeviceParams reads a small request body as JSON or form values. Query
// parameters are used as a fallback for form requests.
func readDeviceParams(r *http.Request) (map[string]string, error) {
	out := map[string]string{}
	for k, vs := range r.URL.Query() {
		if len(vs) > 0 {
			out[k] = vs[0]
		}
	}
	if r.Body == nil {
		return out, nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, deviceRequestLimit+1))
	if err != nil {
		return nil, err
	}
	if len(body) > deviceRequestLimit {
		return nil, errors.New("request body too large")
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return out, nil
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		var doc map[string]interface{}
		if err := json.Unmarshal(body, &doc); err != nil {
			return nil, err
		}
		for k, v := range doc {
			if s, ok := v.(string); ok {
				out[k] = s
			}
		}
		return out, nil
	}
	values, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, err
	}
	for k, vs := range values {
		if len(vs) > 0 {
			out[k] = vs[0]
		}
	}
	return out, nil
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return strings.Trim(host, "[]")
}

func (s *Server) authStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeDeviceError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
		return
	}
	rt := s.rt.Load()
	writeJSONStatus(w, http.StatusOK, map[string]interface{}{
		"auth_required":           rt.authRequired,
		"device_login":            true,
		"static_token_configured": strings.TrimSpace(rt.token) != "",
	})
}

// handleDeviceCode starts a device authorization grant:
// POST /auth/device/code -> device_code, user_code, verification_uri...
func (s *Server) handleDeviceCode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	params, err := readDeviceParams(r)
	if err != nil {
		writeDeviceError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	name := params["client_name"]
	if name == "" {
		name = params["device_name"]
	}
	if name == "" {
		name = params["name"]
	}

	now := time.Now()
	s.deviceMu.Lock()
	s.pruneDevicesLocked(now)
	if len(s.devices) >= deviceMaxPending {
		s.deviceMu.Unlock()
		writeDeviceError(w, http.StatusTooManyRequests, "too_many_requests", "too many pending login requests")
		return
	}
	sess, err := newDeviceSession(name)
	if err != nil {
		s.deviceMu.Unlock()
		writeDeviceError(w, http.StatusInternalServerError, "server_error", "failed to create device code")
		return
	}
	s.devices[sess.DeviceCode] = sess
	s.deviceMu.Unlock()

	base := requestBaseURL(r)
	verification := base + "/auth/device"
	resp := deviceCodeResponse{
		DeviceCode:              sess.DeviceCode,
		UserCode:                sess.UserCode,
		VerificationURI:         verification,
		VerificationURIComplete: verification + "?code=" + url.QueryEscape(sess.UserCode),
		ExpiresIn:               int(deviceCodeTTL / time.Second),
		Interval:                int(sess.Interval / time.Second),
	}
	writeJSONStatus(w, http.StatusOK, resp)
}

func requestBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		host = "localhost"
	}
	return scheme + "://" + host
}

// handleDeviceToken is polled by the client with the device_code:
// POST /auth/device/token -> access_token once approved.
func (s *Server) handleDeviceToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	params, err := readDeviceParams(r)
	if err != nil {
		writeDeviceError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	deviceCode := strings.TrimSpace(params["device_code"])
	if deviceCode == "" {
		writeDeviceError(w, http.StatusBadRequest, "invalid_request", "device_code is required")
		return
	}

	now := time.Now()
	s.deviceMu.Lock()
	defer s.deviceMu.Unlock()
	sess, ok := s.devices[deviceCode]
	if !ok {
		s.pruneDevicesLocked(now)
		writeDeviceError(w, http.StatusBadRequest, "invalid_grant", "unknown or already used device code")
		return
	}
	if now.After(sess.ExpiresAt) {
		delete(s.devices, deviceCode)
		writeDeviceError(w, http.StatusBadRequest, "expired_token", "device code expired")
		return
	}
	if sess.Denied {
		delete(s.devices, deviceCode)
		writeDeviceError(w, http.StatusBadRequest, "access_denied", "login request was denied")
		return
	}
	if !sess.Approved {
		if !sess.LastPoll.IsZero() && now.Sub(sess.LastPoll) < sess.Interval {
			sess.LastPoll = now
			writeDeviceError(w, http.StatusBadRequest, "slow_down", "poll less frequently")
			return
		}
		sess.LastPoll = now
		writeDeviceError(w, http.StatusBadRequest, "authorization_pending", "waiting for user approval")
		return
	}
	if sess.TokenRaw == "" {
		writeDeviceError(w, http.StatusInternalServerError, "server_error", "approved session has no token")
		return
	}
	raw := sess.TokenRaw
	delete(s.devices, deviceCode)
	writeJSONStatus(w, http.StatusOK, deviceTokenResponse{AccessToken: raw, TokenType: "Bearer"})
}

// handleDevicePage serves the browser verification page. It is intentionally
// unauthenticated: the user_code shown in the client terminal is the proof the
// user consents to this specific login.
func (s *Server) handleDevicePage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	code := r.URL.Query().Get("code")
	page := strings.ReplaceAll(devicePageHTML, "{{CODE}}", html.EscapeString(code))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'")
	if _, err := io.WriteString(w, page); err != nil {
		fmt.Printf("write device page: %v\n", err)
	}
}

// handleDeviceApprove approves or denies a pending login after the user enters
// the user_code on the verification page:
// POST /auth/device/approve (user_code=..., action=approve|deny).
func (s *Server) handleDeviceApprove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	params, err := readDeviceParams(r)
	if err != nil {
		s.renderDeviceResult(w, http.StatusBadRequest, "请求无效", "没有收到验证码。")
		return
	}
	status, title, message := s.approveDevice(params, clientIP(r))
	s.renderDeviceResult(w, status, title, message)
}

// approveDevice applies the form submission under deviceMu and returns the
// page status/text; rendering happens after the lock is released.
func (s *Server) approveDevice(params map[string]string, ip string) (status int, title, message string) {
	code := normalizeUserCode(params["user_code"])
	action := strings.ToLower(strings.TrimSpace(params["action"]))
	if action == "" {
		action = "approve"
	}
	if code == "" {
		return http.StatusBadRequest, "缺少验证码", "请输入终端里显示的验证码。"
	}

	now := time.Now()
	s.deviceMu.Lock()
	defer s.deviceMu.Unlock()
	if s.approvalLimitedLocked(ip, now) {
		return http.StatusTooManyRequests, "尝试次数过多", "请稍后再试。"
	}
	s.pruneDevicesLocked(now)
	var sess *deviceSession
	for _, candidate := range s.devices {
		if normalizeUserCode(candidate.UserCode) == code {
			sess = candidate
			break
		}
	}
	if sess == nil {
		s.recordApprovalFailureLocked(ip, now)
		return http.StatusBadRequest, "验证码无效或已过期", "请回到终端重新发起登录，或检查输入的验证码。"
	}

	switch action {
	case "deny", "reject", "cancel":
		sess.Denied = true
		sess.TokenRaw = ""
		delete(s.approvalFails, ip)
		return http.StatusOK, "已拒绝登录", "客户端不会获得访问 token，可以关闭此页面。"
	case "approve", "allow":
		if !sess.Approved {
			raw, _, err := s.tokens.Issue(sess.Name)
			if err != nil {
				return http.StatusInternalServerError, "签发 token 失败", "请查看网关日志后重试。"
			}
			sess.TokenRaw = raw
			sess.Approved = true
		}
		delete(s.approvalFails, ip)
		return http.StatusOK, "登录已批准", "验证码已确认，客户端会自动完成登录，可以关闭此页面。"
	default:
		return http.StatusBadRequest, "未知操作", "请选择批准或拒绝。"
	}
}

func (s *Server) renderDeviceResult(w http.ResponseWriter, status int, title, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(status)
	page := strings.ReplaceAll(deviceResultHTML, "{{TITLE}}", html.EscapeString(title))
	page = strings.ReplaceAll(page, "{{MESSAGE}}", html.EscapeString(message))
	_, _ = io.WriteString(w, page)
}

func (s *Server) approvalLimitedLocked(ip string, now time.Time) bool {
	if s.approvalFails == nil {
		return false
	}
	win, ok := s.approvalFails[ip]
	if !ok {
		return false
	}
	if now.After(win.reset) {
		delete(s.approvalFails, ip)
		return false
	}
	return win.count >= deviceMaxFailures
}

func (s *Server) recordApprovalFailureLocked(ip string, now time.Time) {
	if s.approvalFails == nil {
		s.approvalFails = map[string]*deviceFailWindow{}
	}
	win, ok := s.approvalFails[ip]
	if !ok || now.After(win.reset) {
		s.approvalFails[ip] = &deviceFailWindow{count: 1, reset: now.Add(deviceFailWindowTTL)}
		return
	}
	win.count++
}

// pruneDevicesLocked drops expired sessions and stale approval-failure
// windows. Callers must hold s.deviceMu.
func (s *Server) pruneDevicesLocked(now time.Time) {
	for code, sess := range s.devices {
		if now.After(sess.ExpiresAt) {
			delete(s.devices, code)
		}
	}
	for ip, win := range s.approvalFails {
		if now.After(win.reset) {
			delete(s.approvalFails, ip)
		}
	}
}

const devicePageHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Silphium Gateway 设备登录</title>
<style>
body{font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;background:#f5f6f8;color:#1f2933;margin:0;display:flex;justify-content:center;align-items:center;min-height:100vh}
main{background:#fff;border-radius:12px;padding:32px;max-width:420px;width:90%;box-shadow:0 8px 24px rgba(0,0,0,.08)}
h1{font-size:20px;margin:0 0 12px}
p{color:#52606d;line-height:1.6;margin:0 0 20px}
input{width:100%;box-sizing:border-box;font-size:20px;letter-spacing:2px;text-align:center;text-transform:uppercase;padding:12px;border:1px solid #cbd2d9;border-radius:8px;margin-bottom:16px}
.actions{display:flex;gap:12px}
button{flex:1;padding:12px;border:0;border-radius:8px;font-size:15px;cursor:pointer}
.approve{background:#2563eb;color:#fff}
.deny{background:#e5e7eb;color:#1f2933}
</style>
</head>
<body>
<main>
<h1>批准设备登录</h1>
<p>请在下方输入终端里显示的验证码，确认允许这台设备访问 Silphium Gateway。</p>
<form method="post" action="/auth/device/approve">
<input name="user_code" value="{{CODE}}" placeholder="ABCD-EFGH" autocomplete="off" autocapitalize="characters" spellcheck="false" autofocus>
<div class="actions">
<button class="approve" type="submit" name="action" value="approve">批准登录</button>
<button class="deny" type="submit" name="action" value="deny">拒绝</button>
</div>
</form>
</main>
</body>
</html>
`

const deviceResultHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Silphium Gateway</title>
<style>
body{font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;background:#f5f6f8;color:#1f2933;margin:0;display:flex;justify-content:center;align-items:center;min-height:100vh}
main{background:#fff;border-radius:12px;padding:32px;max-width:420px;width:90%;box-shadow:0 8px 24px rgba(0,0,0,.08)}
h1{font-size:20px;margin:0 0 12px}
p{color:#52606d;line-height:1.6;margin:0}
</style>
</head>
<body>
<main>
<h1>{{TITLE}}</h1>
<p>{{MESSAGE}}</p>
</main>
</body>
</html>
`
