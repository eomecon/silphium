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

	// configureAgents uses os.UserHomeDir (and XDG_CONFIG_HOME for opencode),
	// so isolate both in the temp dir.
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")

	updated, skipped, err := configureAgents("http://127.0.0.1:20188", supportedAgents)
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

func TestConfigureAgentsSelective(t *testing.T) {
	home := t.TempDir()

	// Both config files exist, but only claude is selected.
	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0755); err != nil {
		t.Fatal(err)
	}
	claudeSettings := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(claudeSettings, []byte(`{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:10178"}}`), 0600); err != nil {
		t.Fatal(err)
	}

	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0755); err != nil {
		t.Fatal(err)
	}
	codexConfig := filepath.Join(codexDir, "config.toml")
	const originalCodex = "model_provider = 'xylem'\n[model_providers.xylem]\nbase_url = 'http://127.0.0.1:10178/v1'\n"
	if err := os.WriteFile(codexConfig, []byte(originalCodex), 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")

	updated, skipped, err := configureAgents("http://127.0.0.1:20188", []string{"claude"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 1 || len(skipped) != 0 {
		t.Fatalf("updated = %v skipped = %v, want 1 updated and 0 skipped", updated, skipped)
	}

	data, err := os.ReadFile(claudeSettings)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(string(data), `"ANTHROPIC_BASE_URL": "http://127.0.0.1:20188"`) {
		t.Errorf("Claude settings not updated:\n%s", data)
	}
	// The unselected agent must be left untouched.
	data, err = os.ReadFile(codexConfig)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != originalCodex {
		t.Errorf("Codex config was modified although not selected:\n%s", data)
	}
}

// TestConfigureAgentsOpencodeV2 pins the v2 config shape: providers.<name>.
// settings.baseURL selected by the prefix of "model".
func TestConfigureAgentsOpencodeV2(t *testing.T) {
	home := t.TempDir()
	ocDir := filepath.Join(home, ".config", "opencode")
	if err := os.MkdirAll(ocDir, 0755); err != nil {
		t.Fatal(err)
	}
	ocConfig := filepath.Join(ocDir, "opencode.json")
	const original = `{
  "$schema": "https://opencode.ai/config.json",
  "model": "xylem/xylem-auto-1.1",
  "providers": {
    "xylem": {
      "name": "Xylem",
      "package": "@opencode/ai/providers/openai-compatible",
      "settings": {
        "apiKey": "sk-keep",
        "baseURL": "http://127.0.0.1:10178/v1"
      },
      "models": {
        "xylem-auto-1.1": {
          "name": "xylem-auto-1.1"
        }
      }
    },
    "other": {
      "settings": {
        "baseURL": "https://example.invalid/v1"
      }
    }
  }
}
`
	if err := os.WriteFile(ocConfig, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")

	updated, skipped, err := configureAgents("http://127.0.0.1:20188", []string{"opencode"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 1 || len(skipped) != 0 {
		t.Fatalf("updated = %v skipped = %v, want 1 updated and 0 skipped", updated, skipped)
	}

	data, err := os.ReadFile(ocConfig)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !contains(text, `"baseURL": "http://127.0.0.1:20188/v1"`) {
		t.Errorf("opencode config not updated:\n%s", text)
	}
	if !contains(text, `"apiKey": "sk-keep"`) {
		t.Error("opencode settings lost apiKey")
	}
	// The inactive provider must be untouched.
	if !contains(text, `"baseURL": "https://example.invalid/v1"`) {
		t.Error("inactive opencode provider baseURL was modified")
	}
}

// TestConfigureAgentsOpencodeV1 pins the v1 config shape: provider.<name>.
// options.baseURL.
func TestConfigureAgentsOpencodeV1(t *testing.T) {
	home := t.TempDir()
	ocDir := filepath.Join(home, ".config", "opencode")
	if err := os.MkdirAll(ocDir, 0755); err != nil {
		t.Fatal(err)
	}
	ocConfig := filepath.Join(ocDir, "opencode.json")
	const original = `{
  "model": "local/gpt-5",
  "provider": {
    "local": {
      "npm": "@ai-sdk/openai-compatible",
      "options": {
        "baseURL": "http://old.local/v1"
      }
    }
  }
}
`
	if err := os.WriteFile(ocConfig, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")

	updated, skipped, err := configureAgents("http://127.0.0.1:20188", []string{"opencode"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 1 || len(skipped) != 0 {
		t.Fatalf("updated = %v skipped = %v, want 1 updated and 0 skipped", updated, skipped)
	}
	data, err := os.ReadFile(ocConfig)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(string(data), `"baseURL": "http://127.0.0.1:20188/v1"`) {
		t.Errorf("v1 opencode config not updated:\n%s", data)
	}
}

// TestConfigureAgentsOpencodeSkipsWhenUnconfigured covers missing file and a
// model that names no provider.
func TestConfigureAgentsOpencodeSkipsWhenUnconfigured(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")

	_, skipped, err := configureAgents("http://127.0.0.1:20188", []string{"opencode"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(skipped) != 1 {
		t.Fatalf("skipped = %v, want 1 entry when opencode.json is missing", skipped)
	}

	// File exists but model has no "<provider>/" prefix.
	ocDir := filepath.Join(home, ".config", "opencode")
	if err := os.MkdirAll(ocDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ocDir, "opencode.json"), []byte(`{"model":"bare-model","providers":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	_, skipped, err = configureAgents("http://127.0.0.1:20188", []string{"opencode"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(skipped) != 1 {
		t.Fatalf("skipped = %v, want 1 entry for a model without provider prefix", skipped)
	}
}

// TestConfigureAgentsQoderCN pins the Qoder CN CLI settings shape:
// providers.<name>.baseUrl selected by the prefix of model.name.
func TestConfigureAgentsQoderCN(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QODER_CONFIG_DIR", "")
	qDir := filepath.Join(home, ".qoder-cn")
	if err := os.MkdirAll(qDir, 0755); err != nil {
		t.Fatal(err)
	}
	qConfig := filepath.Join(qDir, "settings.json")
	const original = `{
  "model": {
    "name": "xylem/xylem-auto-1.1"
  },
  "providers": {
    "xylem": {
      "protocol": "openai",
      "baseUrl": "http://127.0.0.1:10178/v1",
      "apiKey": "sk-keep",
      "model": "xylem-auto-1.1",
      "models": [
        {
          "model": "xylem-auto-1.1"
        }
      ]
    },
    "other": {
      "baseUrl": "https://example.invalid/v1"
    }
  }
}
`
	if err := os.WriteFile(qConfig, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}

	updated, skipped, err := configureAgents("http://127.0.0.1:20188", []string{"qodercn"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 1 || len(skipped) != 0 {
		t.Fatalf("updated = %v skipped = %v, want 1 updated and 0 skipped", updated, skipped)
	}

	data, err := os.ReadFile(qConfig)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !contains(text, `"baseUrl": "http://127.0.0.1:20188/v1"`) {
		t.Errorf("qodercn config not updated:\n%s", text)
	}
	if !contains(text, `"apiKey": "sk-keep"`) {
		t.Error("qodercn provider lost apiKey")
	}
	if !contains(text, `"model": "xylem-auto-1.1"`) {
		t.Error("qodercn provider lost model")
	}
	if !contains(text, `"baseUrl": "https://example.invalid/v1"`) {
		t.Error("inactive qodercn provider baseUrl was modified")
	}
}

// TestConfigureAgentsQoderCNSingleProvider covers selecting the only provider
// when model.name is absent, and skipping when settings.json is missing.
func TestConfigureAgentsQoderCNSingleProvider(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QODER_CONFIG_DIR", "")

	_, skipped, err := configureAgents("http://127.0.0.1:20188", []string{"qodercn"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(skipped) != 1 {
		t.Fatalf("skipped = %v, want 1 entry when settings.json is missing", skipped)
	}

	qDir := filepath.Join(home, ".qoder-cn")
	if err := os.MkdirAll(qDir, 0755); err != nil {
		t.Fatal(err)
	}
	qConfig := filepath.Join(qDir, "settings.json")
	if err := os.WriteFile(qConfig, []byte(`{"providers":{"local":{"baseUrl":"http://old/v1"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	updated, skipped, err := configureAgents("http://127.0.0.1:20188", []string{"qodercn"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 1 || len(skipped) != 0 {
		t.Fatalf("updated = %v skipped = %v, want 1 updated and 0 skipped", updated, skipped)
	}
	data, err := os.ReadFile(qConfig)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(string(data), `"baseUrl": "http://127.0.0.1:20188/v1"`) {
		t.Errorf("qodercn single provider not updated:\n%s", data)
	}
}

// TestConfigureAgentsQoderCNCreatesProvider covers a settings.json that has
// no providers yet: setup must create and select a local provider so the CLI
// accepts the custom model.
func TestConfigureAgentsQoderCNCreatesProvider(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QODER_CONFIG_DIR", "")
	t.Setenv("SILPHIUM_MODEL", "")

	qDir := filepath.Join(home, ".qoder-cn")
	if err := os.MkdirAll(qDir, 0755); err != nil {
		t.Fatal(err)
	}
	qConfig := filepath.Join(qDir, "settings.json")
	const original = `{
  "security": {
    "auth": {
      "selectedType": "qoder-browser"
    }
  },
  "permissions": {
    "trustDirectories": [
      "/data/code/github/eomecon/silphium"
    ]
  }
}
`
	if err := os.WriteFile(qConfig, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}

	updated, skipped, err := configureAgents("http://127.0.0.1:20188", []string{"qodercn"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 1 || len(skipped) != 0 {
		t.Fatalf("updated = %v skipped = %v, want 1 updated and 0 skipped", updated, skipped)
	}

	data, err := os.ReadFile(qConfig)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		`"providers"`,
		`"xylem"`,
		`"baseUrl": "http://127.0.0.1:20188/v1"`,
		`"model": "xylem-auto-1.1"`,
		`"name": "xylem/xylem-auto-1.1"`,
		`"selectedType": "openai"`,
		`"/data/code/github/eomecon/silphium"`,
	} {
		if !contains(text, want) {
			t.Errorf("qodercn config missing %s:\n%s", want, text)
		}
	}
}

// TestConfigureAgentsQoderCNUsesConfiguredModel covers SILPHIUM_MODEL
// selecting the created provider's model id.
func TestConfigureAgentsQoderCNUsesConfiguredModel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QODER_CONFIG_DIR", "")
	t.Setenv("SILPHIUM_MODEL", "qwen/deepseek-v4.1-flash")

	qDir := filepath.Join(home, ".qoder-cn")
	if err := os.MkdirAll(qDir, 0755); err != nil {
		t.Fatal(err)
	}
	qConfig := filepath.Join(qDir, "settings.json")
	if err := os.WriteFile(qConfig, []byte(`{"security":{"auth":{"selectedType":"qoder-browser"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := configureAgents("http://127.0.0.1:20188", []string{"qodercn"}); err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	data, err := os.ReadFile(qConfig)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !contains(text, `"model": "qwen/deepseek-v4.1-flash"`) || !contains(text, `"name": "xylem/qwen/deepseek-v4.1-flash"`) {
		t.Errorf("qodercn config did not use SILPHIUM_MODEL:\n%s", text)
	}
}

func TestAgentFlagParse(t *testing.T) {
	var a agentFlag
	if err := a.Set("claude-code, CODEX"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if err := a.Set("claude"); err != nil {
		t.Fatalf("Set duplicate: %v", err)
	}
	got := a.names
	want := []string{"claude", "codex"}
	// opencode is a supported name too.
	var oc agentFlag
	if err := oc.Set("opencode"); err != nil {
		t.Fatalf("opencode should be a supported agent: %v", err)
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("names = %v, want %v", got, want)
	}

	var bad agentFlag
	if err := bad.Set("claude,nope"); err == nil {
		t.Error("unknown agent should be rejected")
	}
}

func TestSetupFlagValidationFailsBeforeSideEffects(t *testing.T) {
	if err := runSetup([]string{"--no-agents", "--agent", "claude"}); err == nil {
		t.Error("--no-agents with --agent should be rejected")
	}
	if err := runSetup([]string{"--agent", "nope"}); err == nil {
		t.Error("unknown --agent value should be rejected")
	}
}

func TestConfigureAgentsUnknownName(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, _, err := configureAgents("http://127.0.0.1:20188", []string{"unknown"}); err == nil {
		t.Error("unknown agent should return an error")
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
