package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/service"
)

var errAuthStatusUnsupported = errors.New("gateway does not expose /auth/status")

// gatewayAuthStatus is the unauthenticated capability probe served by the
// gateway at GET /auth/status.
type gatewayAuthStatus struct {
	AuthRequired          bool `json:"auth_required"`
	DeviceLogin           bool `json:"device_login"`
	StaticTokenConfigured bool `json:"static_token_configured"`
}

type deviceCodeStart struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
	Error                   string `json:"error"`
	ErrorDescription        string `json:"error_description"`
}

type deviceTokenPoll struct {
	AccessToken      string `json:"access_token"`
	TokenType        string `json:"token_type"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

// probeGatewayAuth asks the gateway whether auth is required and whether
// device_code login is supported. Older gateways have no /auth/status endpoint,
// which is reported as errAuthStatusUnsupported so callers can fall back.
func probeGatewayAuth(ctx context.Context, gatewayBase string) (gatewayAuthStatus, error) {
	var status gatewayAuthStatus
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(gatewayBase, "/")+"/auth/status", nil)
	if err != nil {
		return status, err
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return status, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
	if resp.StatusCode == http.StatusNotFound {
		return status, errAuthStatusUnsupported
	}
	if resp.StatusCode != http.StatusOK {
		return status, fmt.Errorf("%s/auth/status 返回 HTTP %d", strings.TrimRight(gatewayBase, "/"), resp.StatusCode)
	}
	if err := json.Unmarshal(body, &status); err != nil {
		return status, fmt.Errorf("%s/auth/status 返回的不是 Silphium Gateway 响应（地址可能指向了其他服务）: %w", strings.TrimRight(gatewayBase, "/"), err)
	}
	return status, nil
}

// probeGatewayIdentity checks GET /health and reports whether the address
// serves a Silphium Gateway. Older gateways may lack /auth/status, but the
// /health payload (status + uptime/requests/compressed) has been stable.
// A bool false with nil error means the server responded but is not a Silphium
// Gateway; a non-nil error means the request itself failed.
func probeGatewayIdentity(ctx context.Context, gatewayBase string) (bool, error) {
	base := strings.TrimRight(gatewayBase, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/health", nil)
	if err != nil {
		return false, err
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
	if resp.StatusCode != http.StatusOK {
		return false, nil
	}
	var health map[string]interface{}
	if err := json.Unmarshal(body, &health); err != nil {
		return false, nil
	}
	if _, ok := health["status"]; !ok {
		return false, nil
	}
	for _, key := range []string{"uptime", "requests", "compressed"} {
		if _, ok := health[key]; ok {
			return true, nil
		}
	}
	return false, nil
}

// notGatewayError explains that an address answered HTTP but does not look
// like a Silphium Gateway, pointing at the usual causes: wrong host/port or a
// reverse proxy that does not route the gateway root path.
func notGatewayError(gatewayBase string) error {
	base := strings.TrimRight(gatewayBase, "/")
	return fmt.Errorf("地址 %s 不是 Silphium Gateway：%s/auth/status 返回 404，%s/health 也不是网关响应；请检查 --gateway 地址与端口（如 http://主机IP:20188），经反向代理时确认根路径转发到网关", base, base, base)
}

func postDeviceJSON(ctx context.Context, client *http.Client, url string, payload interface{}, out interface{}) (int, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return resp.StatusCode, err
	}
	if out != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			// A 2xx response must parse; for an error status (e.g. a 404
			// from an older gateway returning plain text) keep the status so
			// the caller can report the right fallback message.
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return resp.StatusCode, fmt.Errorf("decode response: %w", err)
			}
		}
	}
	return resp.StatusCode, nil
}

// deviceLogin runs the OAuth 2.0 Device Authorization Grant (RFC 8628) against
// a Silphium Gateway: request a pair of codes, tell the user where to approve,
// then poll until the gateway issues a token. It returns the issued token.
func deviceLogin(ctx context.Context, gatewayBase, deviceName string, out io.Writer) (string, error) {
	base := strings.TrimRight(gatewayBase, "/")
	client := &http.Client{Timeout: 15 * time.Second}

	if strings.TrimSpace(deviceName) == "" {
		if host, err := os.Hostname(); err == nil {
			deviceName = host
		} else {
			deviceName = "silphium-client"
		}
	}
	var start deviceCodeStart
	status, err := postDeviceJSON(ctx, client, base+"/auth/device/code",
		map[string]string{"client_name": deviceName}, &start)
	if err != nil {
		return "", fmt.Errorf("发起 device_code 登录失败: %w", err)
	}
	if status == http.StatusNotFound {
		isGW, herr := probeGatewayIdentity(ctx, base)
		if herr == nil && !isGW {
			return "", notGatewayError(base)
		}
		return "", fmt.Errorf("远程网关不支持 device_code 登录（版本较旧），请使用 --gateway-token <token>")
	}
	if status != http.StatusOK {
		msg := start.ErrorDescription
		if msg == "" {
			msg = start.Error
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", status)
		}
		return "", fmt.Errorf("发起 device_code 登录失败: %s", msg)
	}
	if start.DeviceCode == "" || start.UserCode == "" {
		return "", errors.New("远程网关返回的 device_code 响应缺少字段")
	}

	verifyURL := start.VerificationURIComplete
	if verifyURL == "" {
		verifyURL = start.VerificationURI
	}
	if verifyURL == "" {
		verifyURL = base + "/auth/device"
	}
	_, _ = fmt.Fprintln(out, "需要浏览器批准登录（device_code）：")
	_, _ = fmt.Fprintf(out, "  1. 打开: %s\n", verifyURL)
	_, _ = fmt.Fprintf(out, "  2. 确认验证码: %s\n", start.UserCode)
	_, _ = fmt.Fprintln(out, "等待浏览器批准...")

	expiresIn := start.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 300
	}
	deadline := time.Now().Add(time.Duration(expiresIn) * time.Second)
	interval := time.Duration(start.Interval) * time.Second
	if interval <= 0 {
		interval = 2 * time.Second
	}
	// Tests (and very fast fake gateways) may advertise a sub-second cadence
	// encoded as 0; keep the floor short but non-zero so we do not spin.
	if interval < 50*time.Millisecond {
		interval = 50 * time.Millisecond
	}

	for {
		if time.Now().After(deadline) {
			return "", errors.New("设备码已过期，请重新运行登录")
		}
		var poll deviceTokenPoll
		status, err := postDeviceJSON(ctx, client, base+"/auth/device/token",
			map[string]string{"device_code": start.DeviceCode}, &poll)
		if err != nil {
			return "", fmt.Errorf("轮询登录结果失败: %w", err)
		}
		if status == http.StatusOK && poll.AccessToken != "" {
			_, _ = fmt.Fprintln(out, "✓ 登录成功，已获取访问 token")
			return poll.AccessToken, nil
		}
		if status == http.StatusOK {
			return "", errors.New("远程网关返回了空的 access_token")
		}
		switch poll.Error {
		case "authorization_pending":
			// keep waiting
		case "slow_down":
			interval += 5 * time.Second
		case "expired_token":
			return "", errors.New("设备码已过期，请重新运行登录")
		case "access_denied":
			return "", errors.New("登录请求已在浏览器中被拒绝")
		case "invalid_grant", "invalid_request":
			return "", errors.New("设备码无效或已使用，请重新运行登录")
		default:
			msg := poll.ErrorDescription
			if msg == "" {
				msg = poll.Error
			}
			if msg == "" {
				msg = fmt.Sprintf("HTTP %d", status)
			}
			return "", fmt.Errorf("device_code 登录失败: %s", msg)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(interval):
		}
	}
}

// probeGatewayToken checks whether token is accepted by a remote gateway that
// requires auth. GET /stats is used because it is gated by the same guard as
// the API endpoints; a 2xx means the token is valid, 401/403 means it is not.
func probeGatewayToken(ctx context.Context, gatewayBase, token string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(gatewayBase, "/")+"/stats", nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("X-Silphium-Token", token)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8<<10))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return true, nil
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return false, nil
	default:
		return false, fmt.Errorf("gateway /stats returned HTTP %d", resp.StatusCode)
	}
}

// resolveRemoteGatewayToken runs device_code login for a remote gateway when
// it requires auth and the local config has no valid token yet. It updates cfg
// in place and reports whether the token changed (the caller persists the
// file). If the configured token is still accepted, no login is triggered so
// repeated setup runs stay idempotent.
func resolveRemoteGatewayToken(ctx context.Context, cfg *service.Config, gatewayURL, deviceName string, out io.Writer) (bool, error) {
	status, err := probeGatewayAuth(ctx, gatewayURL)
	if errors.Is(err, errAuthStatusUnsupported) {
		isGW, herr := probeGatewayIdentity(ctx, gatewayURL)
		if herr != nil {
			return false, fmt.Errorf("连接远程 Gateway %s 失败: %w", gatewayURL, herr)
		}
		if !isGW {
			return false, notGatewayError(gatewayURL)
		}
		_, _ = fmt.Fprintln(out, "- gateway: 远程 Gateway 版本较旧，不支持 /auth/status 探测；如需鉴权请用 --gateway-token <token>")
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("连接远程 Gateway %s 失败: %w", gatewayURL, err)
	}
	if !status.AuthRequired {
		return false, nil
	}
	if existing := strings.TrimSpace(cfg.Gateway.Token); existing != "" {
		ok, err := probeGatewayToken(ctx, gatewayURL, existing)
		if err != nil {
			return false, fmt.Errorf("校验远程 Gateway token 失败: %w", err)
		}
		if ok {
			return false, nil
		}
	}
	if !status.DeviceLogin {
		return false, fmt.Errorf("远程 Gateway 需要鉴权但不支持 device_code 登录，请使用 --gateway-token <token>")
	}
	token, err := deviceLogin(ctx, gatewayURL, deviceName, out)
	if err != nil {
		return false, err
	}
	cfg.Gateway.Token = token
	return true, nil
}
