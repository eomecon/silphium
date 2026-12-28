package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/eomecon/silphium/internal/service"
)

type fakeDeviceGateway struct {
	*httptest.Server
	mu             sync.Mutex
	authRequired   bool
	deviceLogin    bool
	statusMissing  bool
	tokenErrors    []string // per-poll error sequence; exhausted means success
	issuedToken    string
	validToken     string
	codeRequests   atomic.Int32
	tokenPolls     atomic.Int32
	lastClientName string
}

func newFakeDeviceGateway(t *testing.T, authRequired, deviceLogin bool) *fakeDeviceGateway {
	t.Helper()
	f := &fakeDeviceGateway{
		authRequired: authRequired,
		deviceLogin:  deviceLogin,
		issuedToken:  "sph_fake_issued_token",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"status":     "ok",
			"uptime":     "1s",
			"requests":   0,
			"compressed": 0,
		})
	})
	mux.HandleFunc("/auth/status", func(w http.ResponseWriter, r *http.Request) {
		if f.statusMissing {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"auth_required": f.authRequired,
			"device_login":  f.deviceLogin,
		})
	})
	mux.HandleFunc("/auth/device/code", func(w http.ResponseWriter, r *http.Request) {
		f.codeRequests.Add(1)
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.lastClientName = body["client_name"]
		f.mu.Unlock()
		base := "http://" + r.Host
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"device_code":               "device-code-1",
			"user_code":                 "ABCD-EFGH",
			"verification_uri":          base + "/auth/device",
			"verification_uri_complete": base + "/auth/device?code=ABCD-EFGH",
			"expires_in":                300,
			"interval":                  0,
		})
	})
	mux.HandleFunc("/auth/device/token", func(w http.ResponseWriter, r *http.Request) {
		poll := int(f.tokenPolls.Add(1))
		f.mu.Lock()
		errCode := ""
		if poll-1 < len(f.tokenErrors) {
			errCode = f.tokenErrors[poll-1]
		}
		issued := f.issuedToken
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if errCode != "" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": errCode})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"access_token": issued,
			"token_type":   "Bearer",
		})
	})
	mux.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		valid := f.validToken
		f.mu.Unlock()
		if valid != "" && r.Header.Get("X-Silphium-Token") == valid {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

func TestDeviceLoginClientSuccess(t *testing.T) {
	f := newFakeDeviceGateway(t, true, true)
	f.tokenErrors = []string{"authorization_pending"}
	f.validToken = "sph_fake_issued_token"

	var out bytes.Buffer
	token, err := deviceLogin(context.Background(), f.URL, "my-laptop", &out)
	if err != nil {
		t.Fatalf("deviceLogin: %v", err)
	}
	if token != "sph_fake_issued_token" {
		t.Errorf("token = %q", token)
	}
	text := out.String()
	for _, want := range []string{"ABCD-EFGH", f.URL + "/auth/device?code=ABCD-EFGH", "登录成功"} {
		if !contains(text, want) {
			t.Errorf("output missing %q:\n%s", want, text)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lastClientName != "my-laptop" {
		t.Errorf("client_name = %q, want my-laptop", f.lastClientName)
	}
	if f.tokenPolls.Load() != 2 {
		t.Errorf("polls = %d, want 2", f.tokenPolls.Load())
	}
}

func TestDeviceLoginClientErrors(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*fakeDeviceGateway)
		want  string
	}{
		{"denied", func(f *fakeDeviceGateway) { f.tokenErrors = []string{"access_denied"} }, "拒绝"},
		{"expired", func(f *fakeDeviceGateway) { f.tokenErrors = []string{"expired_token"} }, "过期"},
		{"invalid_grant", func(f *fakeDeviceGateway) { f.tokenErrors = []string{"invalid_grant"} }, "无效"},
		{"unknown error", func(f *fakeDeviceGateway) { f.tokenErrors = []string{"server_error"} }, "server_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeDeviceGateway(t, true, true)
			tc.setup(f)
			var out bytes.Buffer
			if _, err := deviceLogin(context.Background(), f.URL, "laptop", &out); err == nil || !contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want contains %q", err, tc.want)
			}
		})
	}
}

func TestDeviceLoginClientUnsupported(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer ts.Close()
	var out bytes.Buffer
	// A server that is not a Silphium Gateway gets the clearer wrong-address
	// diagnosis instead of "older gateway".
	if _, err := deviceLogin(context.Background(), ts.URL, "laptop", &out); err == nil || !contains(err.Error(), "不是 Silphium Gateway") {
		t.Fatalf("err = %v, want wrong-address error", err)
	}

	// A real (old) Silphium Gateway without device endpoints reports the
	// unsupported-version message.
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","uptime":"1s","requests":0,"compressed":0}`))
	})
	ts2 := httptest.NewServer(mux)
	defer ts2.Close()
	if _, err := deviceLogin(context.Background(), ts2.URL, "laptop", &out); err == nil || !contains(err.Error(), "不支持") {
		t.Fatalf("err = %v, want unsupported-device-login error", err)
	}
}

func TestDeviceLoginClientContextCancelled(t *testing.T) {
	f := newFakeDeviceGateway(t, true, true)
	// Many pending responses so the loop blocks waiting between polls.
	f.tokenErrors = []string{"authorization_pending", "authorization_pending", "authorization_pending"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	if _, err := deviceLogin(ctx, f.URL, "laptop", &out); err == nil {
		t.Fatal("cancelled context should fail")
	}
}

func TestResolveRemoteGatewayToken(t *testing.T) {
	t.Run("no token triggers device login", func(t *testing.T) {
		f := newFakeDeviceGateway(t, true, true)
		f.validToken = "sph_fake_issued_token"
		cfg := service.DefaultConfig()
		var out bytes.Buffer
		changed, err := resolveRemoteGatewayToken(context.Background(), cfg, f.URL, "laptop", &out)
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if !changed || cfg.Gateway.Token != f.issuedToken {
			t.Errorf("changed=%v token=%q, want true + issued token", changed, cfg.Gateway.Token)
		}
		if f.codeRequests.Load() != 1 {
			t.Errorf("code requests = %d, want 1", f.codeRequests.Load())
		}
	})

	t.Run("valid existing token skips login", func(t *testing.T) {
		f := newFakeDeviceGateway(t, true, true)
		f.validToken = "existing-valid-token"
		cfg := service.DefaultConfig()
		cfg.Gateway.Token = "existing-valid-token"
		var out bytes.Buffer
		changed, err := resolveRemoteGatewayToken(context.Background(), cfg, f.URL, "laptop", &out)
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if changed || cfg.Gateway.Token != "existing-valid-token" {
			t.Errorf("changed=%v token=%q, want untouched", changed, cfg.Gateway.Token)
		}
		if f.codeRequests.Load() != 0 {
			t.Errorf("code requests = %d, want 0", f.codeRequests.Load())
		}
	})

	t.Run("stale token is replaced by device login", func(t *testing.T) {
		f := newFakeDeviceGateway(t, true, true)
		f.validToken = "another-token"
		cfg := service.DefaultConfig()
		cfg.Gateway.Token = "stale-token"
		var out bytes.Buffer
		changed, err := resolveRemoteGatewayToken(context.Background(), cfg, f.URL, "laptop", &out)
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if !changed || cfg.Gateway.Token != f.issuedToken {
			t.Errorf("changed=%v token=%q, want new issued token", changed, cfg.Gateway.Token)
		}
	})

	t.Run("open gateway needs no login", func(t *testing.T) {
		f := newFakeDeviceGateway(t, false, true)
		cfg := service.DefaultConfig()
		var out bytes.Buffer
		changed, err := resolveRemoteGatewayToken(context.Background(), cfg, f.URL, "laptop", &out)
		if err != nil || changed {
			t.Errorf("resolve = changed %v err %v, want no-op", changed, err)
		}
		if f.codeRequests.Load() != 0 {
			t.Errorf("code requests = %d, want 0", f.codeRequests.Load())
		}
	})

	t.Run("older gateway without auth status is tolerated", func(t *testing.T) {
		f := newFakeDeviceGateway(t, true, true)
		f.statusMissing = true
		cfg := service.DefaultConfig()
		var out bytes.Buffer
		changed, err := resolveRemoteGatewayToken(context.Background(), cfg, f.URL, "laptop", &out)
		if err != nil || changed {
			t.Errorf("resolve = changed %v err %v, want no-op hint", changed, err)
		}
		if !contains(out.String(), "--gateway-token") {
			t.Errorf("output missing fallback hint:\n%s", out.String())
		}
	})

	t.Run("wrong address is rejected with a clear error", func(t *testing.T) {
		// A web server that is not a Silphium Gateway (e.g. the wrong host).
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/health" {
				// Another service's health payload must not be mistaken for
				// a Silphium Gateway.
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"ok"}`))
				return
			}
			http.NotFound(w, r)
		}))
		defer ts.Close()
		cfg := service.DefaultConfig()
		var out bytes.Buffer
		_, err := resolveRemoteGatewayToken(context.Background(), cfg, ts.URL, "laptop", &out)
		if err == nil {
			t.Fatal("wrong address should error")
		}
		for _, want := range []string{"不是 Silphium Gateway", ts.URL, "--gateway", "20188"} {
			if !contains(err.Error(), want) {
				t.Errorf("err = %v, want contains %q", err, want)
			}
		}
	})

	t.Run("auth required without device login errors", func(t *testing.T) {
		f := newFakeDeviceGateway(t, true, false)
		cfg := service.DefaultConfig()
		var out bytes.Buffer
		if _, err := resolveRemoteGatewayToken(context.Background(), cfg, f.URL, "laptop", &out); err == nil || !contains(err.Error(), "--gateway-token") {
			t.Errorf("err = %v, want --gateway-token hint", err)
		}
	})

	t.Run("unreachable gateway errors", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		url := ts.URL
		ts.Close()
		cfg := service.DefaultConfig()
		var out bytes.Buffer
		if _, err := resolveRemoteGatewayToken(context.Background(), cfg, url, "laptop", &out); err == nil {
			t.Error("unreachable gateway should error")
		}
	})
}

func TestRunLoginSavesTokenAndConfiguresAgents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("QODER_CONFIG_DIR", "")
	t.Setenv("SILPHIUM_MODEL", "")

	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0755); err != nil {
		t.Fatal(err)
	}
	claudeSettings := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(claudeSettings, []byte(`{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:18080"}}`), 0600); err != nil {
		t.Fatal(err)
	}

	f := newFakeDeviceGateway(t, true, true)
	f.validToken = "sph_fake_issued_token"

	if err := runLogin([]string{"--gateway", f.URL, "--name", "work-laptop"}); err != nil {
		t.Fatalf("runLogin: %v", err)
	}

	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Gateway.URL != f.URL {
		t.Errorf("gateway.url = %q, want %q", cfg.Gateway.URL, f.URL)
	}
	if cfg.Gateway.Token != "sph_fake_issued_token" {
		t.Errorf("gateway.token = %q, want issued token", cfg.Gateway.Token)
	}
	f.mu.Lock()
	gotName := f.lastClientName
	f.mu.Unlock()
	if gotName != "work-laptop" {
		t.Errorf("client_name = %q, want work-laptop", gotName)
	}

	data, err := os.ReadFile(claudeSettings)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(string(data), `"ANTHROPIC_BASE_URL": "`+f.URL+`"`) ||
		!contains(string(data), `"ANTHROPIC_AUTH_TOKEN": "sph_fake_issued_token"`) {
		t.Errorf("Claude settings not updated with URL/token:\n%s", data)
	}
}

func TestRunLoginRequiresGateway(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := runLogin(nil); err == nil {
		t.Error("runLogin without --gateway and no gateway.url should error")
	}
	if err := runLogin([]string{"--gateway", "ftp://bad"}); err == nil {
		t.Error("runLogin with non-http gateway should error")
	}
}

func TestRunLoginNoAgents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	f := newFakeDeviceGateway(t, true, true)
	if err := runLogin([]string{"--gateway", f.URL, "--no-agents"}); err != nil {
		t.Fatalf("runLogin: %v", err)
	}
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Gateway.Token != f.issuedToken {
		t.Errorf("token = %q, want issued", cfg.Gateway.Token)
	}
	// No agent files were touched.
	if _, err := os.Stat(filepath.Join(home, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Errorf("agent config should not be created with --no-agents")
	}
}

func TestProbeGatewayToken(t *testing.T) {
	f := newFakeDeviceGateway(t, true, true)
	f.validToken = "good"
	if ok, err := probeGatewayToken(context.Background(), f.URL, "good"); err != nil || !ok {
		t.Errorf("good token = %v, %v; want true", ok, err)
	}
	if ok, err := probeGatewayToken(context.Background(), f.URL, "bad"); err != nil || ok {
		t.Errorf("bad token = %v, %v; want false", ok, err)
	}
}
