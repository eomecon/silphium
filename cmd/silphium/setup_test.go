package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPointCodexProviderAt(t *testing.T) {
	text := `model = 'xylem-auto-1.1'
model_provider = 'xylem'

[model_providers.custom]
base_url = 'https://opencode.ai/zen/go/v1'

[model_providers.xylem]
name = 'xylem'
base_url = 'http://127.0.0.1:10178/v1'
wire_api = 'responses'
`
	got, changed := pointCodexProviderAt(text, "http://127.0.0.1:20188/v1")
	if !changed {
		t.Fatal("should change the active provider's base_url")
	}
	if !contains(got, "base_url = 'http://127.0.0.1:20188/v1'") {
		t.Errorf("new base_url not applied:\n%s", got)
	}
	// The inactive provider (custom) must be untouched.
	if !contains(got, "base_url = 'https://opencode.ai/zen/go/v1'") {
		t.Error("custom provider base_url was modified")
	}
	if !contains(got, "wire_api = 'responses'") {
		t.Error("other fields were lost")
	}
}

func TestPointCodexProviderAtNoProvider(t *testing.T) {
	text := "model = 'foo'\n"
	_, changed := pointCodexProviderAt(text, "http://127.0.0.1:20188/v1")
	if changed {
		t.Error("should not change anything when there is no model_provider")
	}
}

func TestConfigureAgents(t *testing.T) {
	home := t.TempDir()

	// Claude Code settings
	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0755); err != nil {
		t.Fatal(err)
	}
	claudeSettings := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(claudeSettings, []byte(`{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:10178","ANTHROPIC_MODEL":"x"}}`), 0600); err != nil {
		t.Fatal(err)
	}

	// Codex config
	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0755); err != nil {
		t.Fatal(err)
	}
	codexConfig := filepath.Join(codexDir, "config.toml")
	if err := os.WriteFile(codexConfig, []byte("model_provider = 'xylem'\n[model_providers.xylem]\nbase_url = 'http://127.0.0.1:10178/v1'\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// configureAgents uses os.UserHomeDir, so point HOME at the temp dir.
	t.Setenv("HOME", home)

	updated, skipped, err := configureAgents("http://127.0.0.1:20188")
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 2 {
		t.Errorf("updated = %v (skipped %v), want 2 entries", updated, skipped)
	}

	// Verify Claude settings point at the gateway and other fields are kept.
	data, err := os.ReadFile(claudeSettings)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(string(data), `"ANTHROPIC_BASE_URL": "http://127.0.0.1:20188"`) {
		t.Errorf("Claude settings not updated:\n%s", data)
	}
	if !contains(string(data), `"ANTHROPIC_MODEL": "x"`) {
		t.Error("Claude settings lost other env fields")
	}

	// Verify Codex config points at the gateway /v1.
	data, err = os.ReadFile(codexConfig)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(string(data), "base_url = 'http://127.0.0.1:20188/v1'") {
		t.Errorf("Codex config not updated:\n%s", data)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
