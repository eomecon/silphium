package llm

import (
	"fmt"
	"os"
	"time"
)

// Environment variables this layer reads. Nothing above it has to know these
// names; it just calls FromEnv.
const (
	EnvBaseURL = "SILPHIUM_BASE_URL"
	EnvModel   = "SILPHIUM_MODEL"
	EnvAPIKey  = "SILPHIUM_API_KEY"
	EnvTimeout = "SILPHIUM_TIMEOUT"
)

// Defaults point at the local Silphium Gateway. The model must be chosen
// explicitly via SILPHIUM_MODEL or gateway.default_model.
const (
	DefaultBaseURL = "http://127.0.0.1:20188/v1"
	DefaultModel   = ""
)

// Config is how to reach the model endpoint.
type Config struct {
	BaseURL string        // no trailing /chat/completions, e.g. http://host/v1
	Model   string        // default model when a Request names none
	APIKey  string        // optional; empty sends no Authorization header
	Timeout time.Duration // stream idle timeout (also bounds non-streaming requests), default DefaultTimeout
}

// FromEnv builds a Config from the environment. Only a malformed timeout is an
// error: silently ignoring a typo there would make a slow model look hung.
func FromEnv() (Config, error) {
	cfg := Config{
		BaseURL: envOr(EnvBaseURL, DefaultBaseURL),
		Model:   envOr(EnvModel, DefaultModel),
		APIKey:  os.Getenv(EnvAPIKey),
		Timeout: DefaultTimeout,
	}
	if raw := os.Getenv(EnvTimeout); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return cfg, fmt.Errorf("%s=%q 无法解析: %w", EnvTimeout, raw, err)
		}
		if d <= 0 {
			return cfg, fmt.Errorf("%s=%q 必须大于 0", EnvTimeout, raw)
		}
		cfg.Timeout = d
	}
	return cfg, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
