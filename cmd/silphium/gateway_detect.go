package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/service"
)

// remoteGatewayConfig returns the configured shared Gateway address and token.
// A non-empty ok means this machine is a remote-Gateway client: it relies on
// the other machine for the model endpoint and does not own a local database.
func remoteGatewayConfig() (base, token string, ok bool) {
	gwCfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		return "", "", false
	}
	base = strings.TrimRight(strings.TrimSpace(gwCfg.Gateway.URL), "/")
	if base == "" {
		return "", "", false
	}
	return base, gwCfg.Gateway.Token, true
}

// llmFromEnv builds the model config like llm.FromEnv, except that when
// SILPHIUM_BASE_URL is not set it probes the configured Gateway (the shared
// gateway.url when set, otherwise the local listen address) and connects to it
// if healthy. gateway.default_model supplies the model when SILPHIUM_MODEL is
// unset; when that is also empty, the gateway's /v1/models list supplies the
// first available model.
func llmFromEnv() (llm.Config, error) {
	cfg, err := llm.FromEnv()
	if err != nil {
		return cfg, err
	}

	// An explicit SILPHIUM_BASE_URL always wins.
	if os.Getenv(llm.EnvBaseURL) != "" {
		return cfg, nil
	}

	gwCfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		return cfg, nil // config error is not fatal here; fall back to default
	}
	if cfg.Model == "" {
		cfg.Model = strings.TrimSpace(gwCfg.Gateway.DefaultModel)
	}

	base := gwCfg.Gateway.BaseURL()
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(base + "/health")
	healthy := false
	if err == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		_ = resp.Body.Close()
		healthy = resp.StatusCode == http.StatusOK
	}

	// Always target the configured gateway. In particular, a remote client
	// with gateway.url set must never silently fall back to 127.0.0.1 when the
	// remote health probe fails: the error should name the gateway the caller
	// actually configured.
	cfg.BaseURL = base + "/v1"
	if gwCfg.Gateway.Token != "" && os.Getenv(llm.EnvAPIKey) == "" {
		// Present the gateway token as the Bearer credential; the gateway
		// strips it before forwarding upstream.
		cfg.APIKey = gwCfg.Gateway.Token
	}
	if cfg.Model == "" {
		cfg.Model = fetchGatewayModel(client, base, cfg.APIKey)
	}
	if healthy {
		_, _ = fmt.Fprintf(os.Stderr, "检测到 Silphium Gateway，已连接 %s\n", cfg.BaseURL)
	}
	return cfg, nil
}

// fetchGatewayModel asks the gateway for its model list and returns the first
// id. It is best effort: a gateway that does not implement /v1/models, or a
// failed request, leaves the model empty so the existing "model required"
// error still points at the real configuration gap.
func fetchGatewayModel(client *http.Client, base, token string) string {
	req, err := http.NewRequest(http.MethodGet, base+"/v1/models", nil)
	if err != nil {
		return ""
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return ""
	}
	for _, item := range payload.Data {
		if id := strings.TrimSpace(item.ID); id != "" {
			return id
		}
	}
	return ""
}
