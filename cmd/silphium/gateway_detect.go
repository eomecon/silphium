package main

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/service"
)

// llmFromEnv builds the model config like llm.FromEnv, except that when
// SILPHIUM_BASE_URL is not set it probes the local Gateway (20188 by default)
// and connects to it if healthy. gateway.default_model supplies the model when
// SILPHIUM_MODEL is unset; there is no automatic model selection.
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
	client := &http.Client{Timeout: 500 * time.Millisecond}
	resp, err := client.Get(base + "/health")
	if err != nil {
		return cfg, nil // gateway not running: use configured base URL directly
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return cfg, nil
	}

	cfg.BaseURL = base + "/v1"
	if gwCfg.Gateway.Token != "" && os.Getenv(llm.EnvAPIKey) == "" {
		// Present the gateway token as the Bearer credential; the gateway
		// strips it before forwarding upstream.
		cfg.APIKey = gwCfg.Gateway.Token
	}
	_, _ = fmt.Fprintf(os.Stderr, "检测到 Silphium Gateway，已连接 %s\n", cfg.BaseURL)
	return cfg, nil
}
