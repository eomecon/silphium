package main

import (
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/service"
)

// llmFromEnv builds the model config like llm.FromEnv, except that when
// SILPHIUM_BASE_URL is not set it probes the local Gateway (20188 by default)
// and connects to it if healthy. The gateway compresses tool output before
// forwarding to the upstream, so chat benefits without extra configuration.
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
		return cfg, nil // config error is not fatal here; fall back to direct
	}

	base := gwCfg.Gateway.BaseURL()
	client := &http.Client{Timeout: 500 * time.Millisecond}
	resp, err := client.Get(base + "/health")
	if err != nil {
		return cfg, nil // gateway not running: use upstream directly
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return cfg, nil
	}

	cfg.BaseURL = base + "/v1"
	if gwCfg.Gateway.Token != "" && os.Getenv(llm.EnvAPIKey) == "" {
		// Present the gateway token as the Bearer credential; the gateway
		// strips it before forwarding upstream.
		cfg.APIKey = gwCfg.Gateway.Token
	}
	fmt.Fprintf(os.Stderr, "检测到 Silphium Gateway，已连接 %s\n", cfg.BaseURL)
	return cfg, nil
}
