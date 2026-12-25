package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/gateway"
	"github.com/eomecon/silphium/internal/service"
)

// TestReloadGatewayFromFileHotSwapsProvider pins the SIGHUP path: the config
// file is re-read, the provider changes without a restart, and a broken file
// leaves the running gateway untouched.
func TestReloadGatewayFromFileHotSwapsProvider(t *testing.T) {
	// ConfigPath is derived from $HOME; point it at a temp dir so the real
	// user config is never touched.
	t.Setenv("HOME", t.TempDir())

	var hitsA, hitsB atomic.Int64
	makeUpstream := func(hits *atomic.Int64) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
	}
	upA := makeUpstream(&hitsA)
	defer upA.Close()
	upB := makeUpstream(&hitsB)
	defer upB.Close()

	// Pick a free port for the gateway listener.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("pick port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	cfg := service.DefaultConfig()
	cfg.Gateway.Host = "127.0.0.1"
	cfg.Gateway.Port = port
	cfg.Gateway.Providers = []service.ProviderConfig{{
		Name:    "test",
		BaseURL: upA.URL + "/v1",
		APIType: "openai",
	}}
	cfg.Gateway.Compress = false
	if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	srv := gateway.NewServer(&cfg.Gateway)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Start(ctx) }()

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitForGateway(t, base+"/health")

	post := func() {
		t.Helper()
		resp, err := http.Post(base+"/v1/chat/completions", "application/json",
			strings.NewReader(`{"model":"t","messages":[{"role":"user","content":"hi"}]}`))
		if err != nil {
			t.Fatalf("post: %v", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
	}

	post()
	if hitsA.Load() != 1 || hitsB.Load() != 0 {
		t.Fatalf("before reload: hitsA=%d hitsB=%d, want 1/0", hitsA.Load(), hitsB.Load())
	}

	// Point the config file at upstream B and trigger the reload handler.
	cfg.Gateway.Providers[0].BaseURL = upB.URL + "/v1"
	if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	reloadGatewayFromFile(srv)

	post()
	if hitsA.Load() != 1 || hitsB.Load() != 1 {
		t.Fatalf("after reload: hitsA=%d hitsB=%d, want 1/1", hitsA.Load(), hitsB.Load())
	}

	// A broken config file must not crash or change the active provider.
	if err := os.WriteFile(service.ConfigPath(), []byte("not = [toml"), 0o644); err != nil {
		t.Fatalf("write bad config: %v", err)
	}
	reloadGatewayFromFile(srv)
	post()
	if hitsB.Load() != 2 {
		t.Fatalf("after bad config: hitsB=%d, want 2 (upstream unchanged)", hitsB.Load())
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("gateway stop: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("gateway did not stop in time")
	}
}

func TestApplyGatewayStartFlags(t *testing.T) {
	cfg := service.DefaultConfig()
	if err := applyGatewayStartFlags("start", cfg, []string{"--host", "0.0.0.0", "--port", "20200"}); err != nil {
		t.Fatalf("apply flags: %v", err)
	}
	if cfg.Gateway.Host != "0.0.0.0" || cfg.Gateway.Port != 20200 {
		t.Errorf("gateway = %s:%d, want 0.0.0.0:20200", cfg.Gateway.Host, cfg.Gateway.Port)
	}

	// No flags keeps the configured listener.
	cfg2 := service.DefaultConfig()
	if err := applyGatewayStartFlags("restart", cfg2, nil); err != nil {
		t.Fatalf("apply no flags: %v", err)
	}
	if cfg2.Gateway.Host != "127.0.0.1" || cfg2.Gateway.Port != 20188 {
		t.Errorf("gateway = %s:%d, want unchanged defaults", cfg2.Gateway.Host, cfg2.Gateway.Port)
	}

	if err := applyGatewayStartFlags("start", service.DefaultConfig(), []string{"--port", "0"}); err == nil {
		t.Error("--port 0 should be rejected")
	}
	if err := applyGatewayStartFlags("start", service.DefaultConfig(), []string{"extra"}); err == nil {
		t.Error("positional argument should be rejected")
	}
}

func TestLLMFromEnvUsesConfiguredGateway(t *testing.T) {
	t.Setenv("SILPHIUM_BASE_URL", "")
	t.Setenv("SILPHIUM_MODEL", "")
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer health.Close()
	port := health.Listener.Addr().(*net.TCPAddr).Port

	t.Run("wildcard host dials loopback", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		cfg := service.DefaultConfig()
		cfg.Gateway.Host = "0.0.0.0"
		cfg.Gateway.Port = port
		if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
			t.Fatalf("save config: %v", err)
		}
		got, err := llmFromEnv()
		if err != nil {
			t.Fatalf("llmFromEnv: %v", err)
		}
		want := fmt.Sprintf("http://127.0.0.1:%d/v1", port)
		if got.BaseURL != want {
			t.Errorf("BaseURL = %q, want %q", got.BaseURL, want)
		}
	})

	t.Run("shared gateway URL wins", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		cfg := service.DefaultConfig()
		cfg.Gateway.URL = health.URL
		if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
			t.Fatalf("save config: %v", err)
		}
		got, err := llmFromEnv()
		if err != nil {
			t.Fatalf("llmFromEnv: %v", err)
		}
		want := health.URL + "/v1"
		if got.BaseURL != want {
			t.Errorf("BaseURL = %q, want %q", got.BaseURL, want)
		}
	})
	t.Run("configured token becomes API key", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("SILPHIUM_API_KEY", "")
		cfg := service.DefaultConfig()
		cfg.Gateway.Host = "0.0.0.0"
		cfg.Gateway.Port = port
		cfg.Gateway.Token = "s3cret-token"
		if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
			t.Fatalf("save config: %v", err)
		}
		got, err := llmFromEnv()
		if err != nil {
			t.Fatalf("llmFromEnv: %v", err)
		}
		if got.APIKey != "s3cret-token" {
			t.Errorf("APIKey = %q, want gateway token", got.APIKey)
		}
	})
	t.Run("configured default model", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		cfg := service.DefaultConfig()
		cfg.Gateway.Host = "0.0.0.0"
		cfg.Gateway.Port = port
		cfg.Gateway.DefaultModel = "provider/model"
		if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
			t.Fatalf("save config: %v", err)
		}
		got, err := llmFromEnv()
		if err != nil {
			t.Fatalf("llmFromEnv: %v", err)
		}
		if got.Model != "provider/model" {
			t.Errorf("Model = %q, want provider/model", got.Model)
		}
	})
}

func waitForGateway(t *testing.T, url string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	client := &http.Client{Timeout: 200 * time.Millisecond}
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("gateway did not become healthy at %s", url)
}
