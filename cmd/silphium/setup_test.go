package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/service"
)

func TestPointCodexProviderAt(t *testing.T) {
	text := `model = 'test-model'
model_provider = 'silphium'

[model_providers.custom]
base_url = 'https://opencode.ai/zen/go/v1'

[model_providers.silphium]
name = 'silphium'
base_url = 'http://127.0.0.1:18080/v1'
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
	if err := os.WriteFile(claudeSettings, []byte(`{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:18080","ANTHROPIC_MODEL":"x"}}`), 0600); err != nil {
		t.Fatal(err)
	}

	// Codex config
	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0755); err != nil {
		t.Fatal(err)
	}
	codexConfig := filepath.Join(codexDir, "config.toml")
	if err := os.WriteFile(codexConfig, []byte("model_provider = 'silphium'\n[model_providers.silphium]\nbase_url = 'http://127.0.0.1:18080/v1'\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// configureAgents uses os.UserHomeDir (and XDG_CONFIG_HOME for opencode),
	// so isolate both in the temp dir.
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("QODER_CONFIG_DIR", "")
	t.Setenv("HERMES_HOME", "")
	t.Setenv("DSH_HOME", "")
	t.Setenv("SILPHIUM_MODEL", "")

	updated, skipped, err := configureAgents("http://127.0.0.1:20188", "", supportedAgents)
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
	if !contains(string(data), `"ANTHROPIC_MODEL": "silphium"`) {
		t.Errorf("Claude settings model not switched to virtual model:\n%s", data)
	}
	if !contains(string(data), `"ANTHROPIC_DEFAULT_HAIKU_MODEL": "silphium"`) {
		t.Errorf("Claude settings default model env not switched to virtual model:\n%s", data)
	}

	// Verify Codex config points at the gateway /v1 with the virtual model.
	data, err = os.ReadFile(codexConfig)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(string(data), "base_url = 'http://127.0.0.1:20188/v1'") {
		t.Errorf("Codex config not updated:\n%s", data)
	}
	if !contains(string(data), "model = 'silphium'") {
		t.Errorf("Codex config model not switched to virtual model:\n%s", data)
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
	if err := os.WriteFile(claudeSettings, []byte(`{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:18080"}}`), 0600); err != nil {
		t.Fatal(err)
	}

	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0755); err != nil {
		t.Fatal(err)
	}
	codexConfig := filepath.Join(codexDir, "config.toml")
	const originalCodex = "model_provider = 'silphium'\n[model_providers.silphium]\nbase_url = 'http://127.0.0.1:18080/v1'\n"
	if err := os.WriteFile(codexConfig, []byte(originalCodex), 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("DSH_HOME", "")

	updated, skipped, err := configureAgents("http://127.0.0.1:20188", "", []string{"claude"})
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
  "model": "silphium/test-model",
  "providers": {
    "silphium": {
      "name": "Silphium",
      "package": "@opencode/ai/providers/openai-compatible",
      "settings": {
        "apiKey": "sk-keep",
        "baseURL": "http://127.0.0.1:18080/v1"
      },
      "models": {
        "test-model": {
          "name": "test-model"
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
	t.Setenv("SILPHIUM_MODEL", "")

	updated, skipped, err := configureAgents("http://127.0.0.1:20188", "", []string{"opencode"})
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
	if !contains(text, `"model": "silphium/silphium"`) {
		t.Errorf("opencode active model not switched to virtual model:\n%s", text)
	}
	if !contains(text, `"name": "silphium"`) {
		t.Errorf("opencode provider missing virtual model entry:\n%s", text)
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
	t.Setenv("SILPHIUM_MODEL", "")

	updated, skipped, err := configureAgents("http://127.0.0.1:20188", "", []string{"opencode"})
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
	if !contains(string(data), `"model": "local/silphium"`) {
		t.Errorf("v1 opencode active model not switched to virtual model:\n%s", data)
	}
	if !contains(string(data), `"name": "silphium"`) {
		t.Errorf("v1 opencode provider missing virtual model entry:\n%s", data)
	}
}

func TestConfigureAgentsOpencodeJSONC(t *testing.T) {
	home := t.TempDir()
	ocDir := filepath.Join(home, ".config", "opencode")
	if err := os.MkdirAll(ocDir, 0755); err != nil {
		t.Fatal(err)
	}
	ocConfig := filepath.Join(ocDir, "opencode.jsonc")
	const original = `{
  "model": "silphium/old-model",
  "providers": {
    "silphium": {
      "settings": {
        "baseURL": "http://old/v1"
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
	t.Setenv("SILPHIUM_MODEL", "")

	updated, skipped, err := configureAgents("http://127.0.0.1:20188", "", []string{"opencode"})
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
		t.Errorf("jsonc opencode config not updated:\n%s", text)
	}
	if !contains(text, `"model": "silphium/silphium"`) {
		t.Errorf("jsonc opencode active model not switched to virtual model:\n%s", text)
	}
}

// TestConfigureAgentsOpencodeSkipsWhenUnconfigured covers missing file and a
// model that names no provider.
func TestConfigureAgentsOpencodeSkipsWhenUnconfigured(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")

	_, skipped, err := configureAgents("http://127.0.0.1:20188", "", []string{"opencode"})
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
	_, skipped, err = configureAgents("http://127.0.0.1:20188", "", []string{"opencode"})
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
	t.Setenv("SILPHIUM_MODEL", "")
	const gwURL = "http://127.0.0.1:20188"
	qDir := filepath.Join(home, ".qoder-cn")
	if err := os.MkdirAll(qDir, 0755); err != nil {
		t.Fatal(err)
	}
	qConfig := filepath.Join(qDir, "settings.json")
	const original = `{
  "model": {
    "name": "silphium/test-model"
  },
  "providers": {
    "silphium": {
      "protocol": "openai",
      "baseUrl": "http://127.0.0.1:18080/v1",
      "apiKey": "sk-keep",
      "model": "test-model",
      "models": [
        {
          "model": "test-model"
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

	updated, skipped, err := configureAgents(gwURL, "", []string{"qodercn"})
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
	if !contains(text, `"baseUrl": "`+gwURL+`/v1"`) {
		t.Errorf("qodercn config not updated:\n%s", text)
	}
	if !contains(text, `"apiKey": "sk-keep"`) {
		t.Error("qodercn provider lost apiKey")
	}
	if !contains(text, `"model": "silphium"`) || !contains(text, `"name": "silphium/silphium"`) {
		t.Errorf("qodercn config did not use the virtual model alias:\n%s", text)
	}
	if contains(text, `"model": "test-model"`) {
		t.Errorf("qodercn config kept stale model entry:\n%s", text)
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
	t.Setenv("SILPHIUM_MODEL", "")

	_, skipped, err := configureAgents("http://127.0.0.1:20188", "", []string{"qodercn"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(skipped) != 1 {
		t.Fatalf("skipped = %v, want 1 entry when settings.json is missing", skipped)
	}

	const gwURL = "http://127.0.0.1:20188"
	qDir := filepath.Join(home, ".qoder-cn")
	if err := os.MkdirAll(qDir, 0755); err != nil {
		t.Fatal(err)
	}
	qConfig := filepath.Join(qDir, "settings.json")
	if err := os.WriteFile(qConfig, []byte(`{"providers":{"local":{"baseUrl":"http://old/v1"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	updated, skipped, err := configureAgents(gwURL, "", []string{"qodercn"})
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
	if !contains(text, `"baseUrl": "`+gwURL+`/v1"`) {
		t.Errorf("qodercn single provider not updated:\n%s", text)
	}
	if !contains(text, `"model": "silphium"`) || !contains(text, `"name": "local/silphium"`) {
		t.Errorf("qodercn single provider did not select the virtual model alias:\n%s", text)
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
	const gwURL = "http://127.0.0.1:20188"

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

	updated, skipped, err := configureAgents(gwURL, "", []string{"qodercn"})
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
		`"silphium"`,
		`"baseUrl": "` + gwURL + `/v1"`,
		`"model": "silphium"`,
		`"name": "silphium/silphium"`,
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
	const gwURL = "http://127.0.0.1:20188"

	qDir := filepath.Join(home, ".qoder-cn")
	if err := os.MkdirAll(qDir, 0755); err != nil {
		t.Fatal(err)
	}
	qConfig := filepath.Join(qDir, "settings.json")
	if err := os.WriteFile(qConfig, []byte(`{"security":{"auth":{"selectedType":"qoder-browser"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := configureAgents(gwURL, "", []string{"qodercn"}); err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	data, err := os.ReadFile(qConfig)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !contains(text, `"model": "qwen/deepseek-v4.1-flash"`) || !contains(text, `"name": "silphium/qwen/deepseek-v4.1-flash"`) {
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
	var h agentFlag
	if err := h.Set("Hermes-Agent, HERMES"); err != nil {
		t.Fatalf("hermes should be a supported agent: %v", err)
	}
	if len(h.names) != 1 || h.names[0] != "hermes" {
		t.Errorf("hermes names = %v, want [hermes]", h.names)
	}
	var d agentFlag
	if err := d.Set("DSH"); err != nil {
		t.Fatalf("dsh should be a supported agent: %v", err)
	}
	if len(d.names) != 1 || d.names[0] != "dsh" {
		t.Errorf("dsh names = %v, want [dsh]", d.names)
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
	t.Setenv("HOME", t.TempDir())
	if err := runSetup([]string{"--no-agents", "--agent", "claude"}); err == nil {
		t.Error("--no-agents with --agent should be rejected")
	}
	if err := runSetup([]string{"--agent", "nope"}); err == nil {
		t.Error("unknown --agent value should be rejected")
	}
	if err := runSetup([]string{"--gateway", "ftp://192.168.1.10:20188"}); err == nil {
		t.Error("non-http --gateway should be rejected")
	}
	if err := runSetup([]string{"--gateway-host", "   "}); err == nil {
		t.Error("blank --gateway-host should be rejected")
	}
	if err := runSetup([]string{"--gateway-host", "bad host"}); err == nil {
		t.Error("--gateway-host with whitespace should be rejected")
	}
	if err := runSetup([]string{"--gateway-host", "0.0.0.0:20188"}); err == nil {
		t.Error("--gateway-host with port should be rejected")
	}
	if err := runSetup([]string{"--gateway-auth", "bogus"}); err == nil {
		t.Error("unknown --gateway-auth value should be rejected")
	}
}

func TestSetupRemoteGatewaySkipsLocalDatabase(t *testing.T) {
	// A client pointed at a shared gateway must never install SurrealDB or
	// start a local DB/gateway: the remote host owns those. SILPHIUM_NO_INSTALL
	// turns any accidental EnsureSurrealBin call into a loud error.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/status" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"auth_required":false,"device_login":true}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SILPHIUM_NO_INSTALL", "1")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("QODER_CONFIG_DIR", "")
	t.Setenv("HERMES_HOME", "")
	t.Setenv("DSH_HOME", "")

	if err := runSetup([]string{"--gateway", ts.URL, "--no-agents"}); err != nil {
		t.Fatalf("runSetup remote gateway: %v", err)
	}
	// Re-running setup with a stored gateway.url stays in remote mode and is
	// just as free of local DB side effects.
	if err := runSetup([]string{"--no-agents"}); err != nil {
		t.Fatalf("second runSetup remote gateway: %v", err)
	}

	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if cfg.Gateway.URL != ts.URL {
		t.Errorf("gateway.url = %q, want %q", cfg.Gateway.URL, ts.URL)
	}
	for _, path := range []string{
		filepath.Join(home, ".silphium", "db"),
		filepath.Join(home, ".silphium", "gateway"),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s should not be created in remote gateway mode (stat err = %v)", path, err)
		}
	}
}

func TestValidateGatewayHost(t *testing.T) {
	good := []string{"0.0.0.0", "127.0.0.1", "::", "::1", "[::1]", "192.168.1.10", "gw.lan", "my-host.local"}
	for _, h := range good {
		if err := validateGatewayHost(h); err != nil {
			t.Errorf("validateGatewayHost(%q) = %v, want nil", h, err)
		}
	}
	bad := []string{"", " ", "bad host", "0.0.0.0:20188", "a/b", "-bad.lan", "bad-.lan", "a..b", "exa mple.com"}
	for _, h := range bad {
		if err := validateGatewayHost(h); err == nil {
			t.Errorf("validateGatewayHost(%q) = nil, want error", h)
		}
	}
}

func TestNormalizeGatewayURL(t *testing.T) {
	cases := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{"http://192.168.1.10:20188", "http://192.168.1.10:20188", false},
		{"192.168.1.10:20188/", "http://192.168.1.10:20188", false},
		{"https://gw.example.com/", "https://gw.example.com", false},
		{"http://", "", true},
		{"ftp://192.168.1.10:20188", "", true},
		{"http://user:pass@192.168.1.10:20188", "", true},
		{"http://192.168.1.10:20188/?token=x", "", true},
		{"http://192.168.1.10:20188/#frag", "", true},
	}
	for _, tc := range cases {
		got, err := normalizeGatewayURL(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Errorf("normalizeGatewayURL(%q) should fail, got %q", tc.raw, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("normalizeGatewayURL(%q) error: %v", tc.raw, err)
			continue
		}
		if got != tc.want {
			t.Errorf("normalizeGatewayURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestApplySetupGatewayFlags(t *testing.T) {
	// --gateway-host persists the listen address and keeps a local gateway.
	cfg := service.DefaultConfig()
	change := applySetupGatewayFlags(cfg, "0.0.0.0", "", "", "", false, false)
	if !change.hostChanged || change.urlChanged || change.remoteGateway {
		t.Fatalf("host change = %+v, want hostChanged only", change)
	}
	if cfg.Gateway.Host != "0.0.0.0" || cfg.Gateway.BaseURL() != "http://127.0.0.1:20188" {
		t.Errorf("cfg = host %q base %q, want 0.0.0.0 / http://127.0.0.1:20188", cfg.Gateway.Host, cfg.Gateway.BaseURL())
	}

	// A shared gateway URL is persisted and switches to remote mode.
	shared := applySetupGatewayFlags(cfg, "", "http://192.168.1.10:20188", "", "", false, false)
	if shared.hostChanged || !shared.urlChanged || !shared.remoteGateway {
		t.Fatalf("shared change = %+v, want urlChanged + remoteGateway", shared)
	}
	if cfg.Gateway.URL != "http://192.168.1.10:20188" || cfg.Gateway.BaseURL() != "http://192.168.1.10:20188" {
		t.Errorf("cfg = url %q base %q, want shared URL", cfg.Gateway.URL, cfg.Gateway.BaseURL())
	}
	// Repeating the same shared URL is a no-op.
	again := applySetupGatewayFlags(cfg, "", "http://192.168.1.10:20188", "", "", false, false)
	if again.urlChanged || !again.remoteGateway {
		t.Errorf("repeat change = %+v, want no change but still remote", again)
	}

	// A local gateway URL clears the shared setting and returns to local mode.
	back := applySetupGatewayFlags(cfg, "", "http://127.0.0.1:20188", "", "", false, false)
	if !back.urlChanged || back.remoteGateway {
		t.Fatalf("back change = %+v, want urlChanged and local mode", back)
	}
	if cfg.Gateway.URL != "" {
		t.Errorf("Gateway.URL = %q, want cleared", cfg.Gateway.URL)
	}

	// Explicit --gateway-host forces local gateway mode even with a shared URL.
	cfg2 := service.DefaultConfig()
	both := applySetupGatewayFlags(cfg2, "0.0.0.0", "http://192.168.1.10:20188", "", "", false, false)
	if !both.hostChanged || !both.urlChanged || both.remoteGateway {
		t.Errorf("both change = %+v, want host+url change and local mode", both)
	}
	if cfg2.Gateway.BaseURL() != "http://192.168.1.10:20188" {
		t.Errorf("BaseURL = %q, want shared URL for clients", cfg2.Gateway.BaseURL())
	}
}

func TestApplySetupGatewayFlagsAuth(t *testing.T) {
	cfg := service.DefaultConfig()
	set := applySetupGatewayFlags(cfg, "", "", "", "device", false, true)
	if !set.authChanged || cfg.Gateway.Auth != "device" || !cfg.Gateway.AuthRequired() {
		t.Fatalf("auth set = %+v auth=%q, want device", set, cfg.Gateway.Auth)
	}
	// Same value is a no-op.
	same := applySetupGatewayFlags(cfg, "", "", "", "device", false, true)
	if same.authChanged {
		t.Errorf("same auth change = %+v, want no change", same)
	}
	// Not passing the flag keeps the stored value.
	unset := applySetupGatewayFlags(cfg, "", "", "", "", false, false)
	if unset.authChanged || cfg.Gateway.Auth != "device" {
		t.Errorf("unset auth change = %+v auth=%q, want untouched", unset, cfg.Gateway.Auth)
	}
	// Explicit none clears it.
	cleared := applySetupGatewayFlags(cfg, "", "", "", "", false, true)
	if !cleared.authChanged || cfg.Gateway.Auth != "" || cfg.Gateway.AuthRequired() {
		t.Errorf("cleared auth change = %+v auth=%q, want disabled", cleared, cfg.Gateway.Auth)
	}
}

func TestNormalizeGatewayAuth(t *testing.T) {
	good := map[string]string{
		"":              "",
		"none":          "",
		"off":           "",
		"device":        "device",
		"Device":        "device",
		"device_code":   "device",
		" device-code ": "device",
	}
	for raw, want := range good {
		got, err := normalizeGatewayAuth(raw)
		if err != nil || got != want {
			t.Errorf("normalizeGatewayAuth(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"token", "oauth", "true"} {
		if _, err := normalizeGatewayAuth(raw); err == nil {
			t.Errorf("normalizeGatewayAuth(%q) should error", raw)
		}
	}
}

func TestValidateGatewayToken(t *testing.T) {
	for _, tok := range []string{"s3cret-token", "abcdefgh", "sk-1234567890_ABCDEF", "a+b/c=d:e@f"} {
		if err := validateGatewayToken(tok); err != nil {
			t.Errorf("validateGatewayToken(%q) = %v, want nil", tok, err)
		}
	}
	for _, tok := range []string{"short", "has space", "has'quote", "has\"quote", "back\\slash", "line\nbreak", strings.Repeat("a", 257)} {
		if err := validateGatewayToken(tok); err == nil {
			t.Errorf("validateGatewayToken(%q) = nil, want error", tok)
		}
	}
}

func TestApplySetupGatewayFlagsToken(t *testing.T) {
	cfg := service.DefaultConfig()
	set := applySetupGatewayFlags(cfg, "", "", "s3cret-token", "", true, false)
	if !set.tokenChanged || cfg.Gateway.Token != "s3cret-token" {
		t.Fatalf("set change = %+v token=%q, want tokenChanged", set, cfg.Gateway.Token)
	}
	// Passing the same token is a no-op.
	same := applySetupGatewayFlags(cfg, "", "", "s3cret-token", "", true, false)
	if same.tokenChanged {
		t.Errorf("same token change = %+v, want no change", same)
	}
	// Not passing the flag keeps the stored token.
	unset := applySetupGatewayFlags(cfg, "", "", "", "", false, false)
	if unset.tokenChanged || cfg.Gateway.Token != "s3cret-token" {
		t.Errorf("unset change = %+v token=%q, want untouched", unset, cfg.Gateway.Token)
	}
	// Explicit empty string clears the token.
	cleared := applySetupGatewayFlags(cfg, "", "", "", "", true, false)
	if !cleared.tokenChanged || cfg.Gateway.Token != "" {
		t.Errorf("clear change = %+v token=%q, want cleared", cleared, cfg.Gateway.Token)
	}
}

func TestConfigureAgentsWithToken(t *testing.T) {
	home := t.TempDir()

	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0755); err != nil {
		t.Fatal(err)
	}
	claudeSettings := filepath.Join(claudeDir, "settings.json")
	if err := os.WriteFile(claudeSettings, []byte(`{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:18080"}}`), 0600); err != nil {
		t.Fatal(err)
	}

	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0755); err != nil {
		t.Fatal(err)
	}
	codexConfig := filepath.Join(codexDir, "config.toml")
	if err := os.WriteFile(codexConfig, []byte("model_provider = 'silphium'\n[model_providers.silphium]\nbase_url = 'http://127.0.0.1:18080/v1'\n"), 0600); err != nil {
		t.Fatal(err)
	}

	opencodeDir := filepath.Join(home, ".config", "opencode")
	if err := os.MkdirAll(opencodeDir, 0755); err != nil {
		t.Fatal(err)
	}
	opencodePath := filepath.Join(opencodeDir, "opencode.json")
	if err := os.WriteFile(opencodePath, []byte(`{"model":"silphium/m","providers":{"silphium":{"settings":{"baseURL":"http://old/v1"}}}}`), 0600); err != nil {
		t.Fatal(err)
	}

	qoderDir := filepath.Join(home, ".qoder-cn")
	if err := os.MkdirAll(qoderDir, 0755); err != nil {
		t.Fatal(err)
	}
	qoderPath := filepath.Join(qoderDir, "settings.json")
	if err := os.WriteFile(qoderPath, []byte(`{"model":{"name":"silphium/m"},"providers":{"silphium":{"baseUrl":"http://old/v1","apiKey":"old"}}}`), 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("QODER_CONFIG_DIR", "")
	t.Setenv("HERMES_HOME", "")
	t.Setenv("DSH_HOME", "")
	t.Setenv("SILPHIUM_MODEL", "")

	const token = "s3cret-token"
	const gwURL = "http://127.0.0.1:20188"
	if _, _, err := configureAgents(gwURL, token, supportedAgents); err != nil {
		t.Fatalf("configureAgents: %v", err)
	}

	data, _ := os.ReadFile(claudeSettings)
	if !contains(string(data), `"ANTHROPIC_AUTH_TOKEN": "`+token+`"`) {
		t.Errorf("Claude settings missing token:\n%s", data)
	}
	data, _ = os.ReadFile(codexConfig)
	if !contains(string(data), "experimental_bearer_token = '"+token+"'") {
		t.Errorf("Codex config missing bearer token:\n%s", data)
	}
	data, _ = os.ReadFile(opencodePath)
	if !contains(string(data), `"apiKey": "`+token+`"`) {
		t.Errorf("opencode config missing apiKey:\n%s", data)
	}
	data, _ = os.ReadFile(qoderPath)
	if !contains(string(data), `"apiKey": "`+token+`"`) {
		t.Errorf("Qoder CN config missing apiKey:\n%s", data)
	}
}

func TestSetCodexProviderFieldPreservesOtherSections(t *testing.T) {
	text := `model_provider = 'silphium'

[model_providers.custom]
base_url = 'https://example.com/v1'

[model_providers.silphium]
base_url = 'http://127.0.0.1:20188/v1'
wire_api = 'responses'

[other]
key = 'value'
`
	got := setCodexProviderField(text, "experimental_bearer_token", "s3cret-token")
	if !contains(got, "base_url = 'http://127.0.0.1:20188/v1'\nexperimental_bearer_token = 's3cret-token'\nwire_api = 'responses'") {
		t.Errorf("field not inserted in active provider section:\n%s", got)
	}
	if !contains(got, "[other]\nkey = 'value'") || !contains(got, "base_url = 'https://example.com/v1'") {
		t.Errorf("other sections changed:\n%s", got)
	}
	// Re-running replaces the existing value instead of duplicating it.
	again := setCodexProviderField(got, "experimental_bearer_token", "new-token")
	if contains(again, "s3cret-token") {
		t.Errorf("old token still present:\n%s", again)
	}
	if strings.Count(again, "experimental_bearer_token") != 1 {
		t.Errorf("duplicate field lines:\n%s", again)
	}
}

func TestConfigureHermesNamedProvider(t *testing.T) {
	home := t.TempDir()
	hermesDir := filepath.Join(home, ".hermes")
	if err := os.MkdirAll(hermesDir, 0755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(hermesDir, "config.yaml")
	config := `model:
  default: test-model
  provider: silphium
  base_url: http://127.0.0.1:18080/v1
  api_mode: chat_completions
  api_key: ${SILPHIUM_GATEWAY_KEY}

smart_model_routing:
  cheap_model:
    base_url: https://openrouter.ai/api/v1
    api_key: keep-me

providers:
  opencode:
    api_key: oc_sk_dummy
    api: https://opencode.ai/zen/go/v1
  silphium:
    api: http://127.0.0.1:18080/v1
    key_env: SILPHIUM_GATEWAY_KEY
    extra_headers:
      User-Agent: hermes-agent
    session_affinity_header: x-opencode-session
`
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(hermesDir, ".env")
	if err := os.WriteFile(envPath, []byte("OTHER=keep\nSILPHIUM_GATEWAY_KEY=old-token\nexport EXTRA=1\n"), 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("HERMES_HOME", "")
	t.Setenv("SILPHIUM_MODEL", "")
	token := "sph_test_token_123"
	updated, skipped, err := configureAgents("http://127.0.0.1:20188/", token, []string{"hermes"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 1 || len(skipped) != 0 {
		t.Fatalf("updated = %v, skipped = %v", updated, skipped)
	}
	if !contains(updated[0], "silphium") || !contains(updated[0], "http://127.0.0.1:20188/v1") {
		t.Errorf("updated message = %q", updated[0])
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, want := range []string{
		"  default: silphium\n",
		"  provider: silphium\n",
		"  base_url: http://127.0.0.1:20188/v1\n",
		"  api_mode: chat_completions\n",
		"  api_key: ${SILPHIUM_GATEWAY_KEY}\n",
		"    api: http://127.0.0.1:20188/v1\n",
		"    key_env: SILPHIUM_GATEWAY_KEY\n",
		"      User-Agent: hermes-agent\n",
		"    session_affinity_header: x-opencode-session\n",
		"  opencode:\n    api_key: oc_sk_dummy\n    api: https://opencode.ai/zen/go/v1\n",
		"    base_url: https://openrouter.ai/api/v1\n    api_key: keep-me\n",
	} {
		if !contains(got, want) {
			t.Errorf("config missing %q:\n%s", want, got)
		}
	}
	if contains(got, "18080") {
		t.Errorf("old gateway URL still present:\n%s", got)
	}

	envData, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	envGot := string(envData)
	for _, want := range []string{"OTHER=keep\n", "SILPHIUM_GATEWAY_KEY=" + token + "\n", "export EXTRA=1\n"} {
		if !contains(envGot, want) {
			t.Errorf(".env missing %q:\n%s", want, envGot)
		}
	}
	if contains(envGot, "old-token") || strings.Count(envGot, "SILPHIUM_GATEWAY_KEY") != 1 {
		t.Errorf("unexpected .env:\n%s", envGot)
	}
	info, err := os.Stat(envPath)
	if err != nil {
		t.Fatalf(".env stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Errorf(".env mode = %v", perm)
	}

	if _, _, err := configureAgents("http://127.0.0.1:20188/", token, []string{"hermes"}); err != nil {
		t.Fatalf("configureAgents rerun: %v", err)
	}
	dataAgain, _ := os.ReadFile(configPath)
	envAgain, _ := os.ReadFile(envPath)
	if string(dataAgain) != got || string(envAgain) != envGot {
		t.Errorf("hermes configuration is not idempotent:\nconfig:\n%s\n.env:\n%s", dataAgain, envAgain)
	}
}

func TestConfigureHermesCustomModelProvider(t *testing.T) {
	home := t.TempDir()
	hermesDir := filepath.Join(home, ".hermes")
	if err := os.MkdirAll(hermesDir, 0755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(hermesDir, "config.yaml")
	config := `model:
  default: anthropic/claude-opus-4.6
  provider: auto
  base_url: https://openrouter.ai/api/v1
  # api_key: "your-key-here"

providers:
  other:
    api: https://example.com/v1
`
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("HERMES_HOME", "")
	t.Setenv("SILPHIUM_MODEL", "")
	token := "sph_custom_token_456"
	updated, skipped, err := configureAgents("http://127.0.0.1:20188", token, []string{"hermes"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 1 || len(skipped) != 0 || !contains(updated[0], "http://127.0.0.1:20188/v1") {
		t.Fatalf("updated = %v, skipped = %v", updated, skipped)
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, want := range []string{
		"  default: silphium\n",
		"  provider: custom\n",
		"  base_url: http://127.0.0.1:20188/v1\n",
		"  api_key: ${SILPHIUM_GATEWAY_KEY}\n",
		"  # api_key: \"your-key-here\"\n",
		"  other:\n    api: https://example.com/v1\n",
	} {
		if !contains(got, want) {
			t.Errorf("config missing %q:\n%s", want, got)
		}
	}
	if contains(got, "openrouter.ai") || strings.Count(got, "api_key:") != 2 {
		t.Errorf("unexpected config:\n%s", got)
	}

	envPath := filepath.Join(hermesDir, ".env")
	envData, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(envData) != "SILPHIUM_GATEWAY_KEY="+token+"\n" {
		t.Errorf(".env = %q", envData)
	}

	if _, _, err := configureAgents("http://127.0.0.1:20188", token, []string{"hermes"}); err != nil {
		t.Fatalf("configureAgents rerun: %v", err)
	}
	dataAgain, _ := os.ReadFile(configPath)
	envAgain, _ := os.ReadFile(envPath)
	if string(dataAgain) != got || string(envAgain) != string(envData) {
		t.Errorf("hermes configuration is not idempotent:\nconfig:\n%s\n.env:\n%s", dataAgain, envAgain)
	}
}

func TestConfigureHermesNamedProviderBaseURLAndLiteralKey(t *testing.T) {
	home := t.TempDir()
	hermesDir := filepath.Join(home, ".hermes")
	if err := os.MkdirAll(hermesDir, 0755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(hermesDir, "config.yaml")
	config := `model:
  provider: Work-Provider
providers:
  work-provider:
    base_url: http://127.0.0.1:18080/v1
    url: http://127.0.0.1:18081/v1
    api_key: old-literal-key
`
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("HERMES_HOME", "")
	token := "sph_literal_token_789"
	updated, skipped, err := configureAgents("http://127.0.0.1:20188", token, []string{"hermes"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 1 || len(skipped) != 0 {
		t.Fatalf("updated = %v, skipped = %v", updated, skipped)
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, want := range []string{
		"  provider: Work-Provider\n",
		"    base_url: http://127.0.0.1:20188/v1\n",
		"    url: http://127.0.0.1:20188/v1\n",
		"    api_key: 'sph_literal_token_789'\n",
	} {
		if !contains(got, want) {
			t.Errorf("config missing %q:\n%s", want, got)
		}
	}
	if contains(got, "18080") || contains(got, "18081") || contains(got, "old-literal-key") || contains(got, "\n    api:") {
		t.Errorf("unexpected config:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(hermesDir, ".env")); !os.IsNotExist(err) {
		t.Errorf(".env should not be created for literal api_key, err = %v", err)
	}
}

func TestConfigureHermesAlternateProviderAlias(t *testing.T) {
	home := t.TempDir()
	hermesDir := filepath.Join(home, ".hermes")
	if err := os.MkdirAll(hermesDir, 0755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(hermesDir, "config.yaml")
	config := `model:
  provider: ollama
  base_url: http://127.0.0.1:18080/v1
  api_key: old-secret
`
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("HERMES_HOME", "")
	token := "sph_alias_token_000"
	updated, skipped, err := configureAgents("http://127.0.0.1:20188", token, []string{"hermes"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 1 || len(skipped) != 0 {
		t.Fatalf("updated = %v, skipped = %v", updated, skipped)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, want := range []string{
		"  provider: ollama\n",
		"  base_url: http://127.0.0.1:20188/v1\n",
		"  api_key: 'sph_alias_token_000'\n",
	} {
		if !contains(got, want) {
			t.Errorf("config missing %q:\n%s", want, got)
		}
	}
	if contains(got, "old-secret") || contains(got, "18080") {
		t.Errorf("unexpected config:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(hermesDir, ".env")); !os.IsNotExist(err) {
		t.Errorf(".env should not be created when replacing literal api_key, err = %v", err)
	}
}

func TestConfigureHermesSkipAndHomeOverride(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("HERMES_HOME", "")
	updated, skipped, err := configureAgents("http://127.0.0.1:20188", "", []string{"hermes"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 0 || len(skipped) != 1 || !contains(skipped[0], "Hermes: no ") {
		t.Fatalf("updated = %v, skipped = %v", updated, skipped)
	}

	// A built-in provider without a matching providers: entry is left alone.
	hermesDir := filepath.Join(home, ".hermes")
	if err := os.MkdirAll(hermesDir, 0755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(hermesDir, "config.yaml")
	original := "model:\n  provider: openrouter\n  base_url: https://openrouter.ai/api/v1\n"
	if err := os.WriteFile(configPath, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	updated, skipped, err = configureAgents("http://127.0.0.1:20188", "", []string{"hermes"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 0 || len(skipped) != 1 || !contains(skipped[0], "no matching providers entry") {
		t.Fatalf("updated = %v, skipped = %v", updated, skipped)
	}
	data, _ := os.ReadFile(configPath)
	if string(data) != original {
		t.Errorf("unsupported provider config was modified:\n%s", data)
	}

	// HERMES_HOME redirects setup away from ~/.hermes.
	customHome := t.TempDir()
	customConfig := filepath.Join(customHome, "config.yaml")
	if err := os.WriteFile(customConfig, []byte("model:\n  provider: custom\n  base_url: http://old/v1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HERMES_HOME", customHome)
	updated, skipped, err = configureAgents("http://127.0.0.1:20188", "", []string{"hermes"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 1 || len(skipped) != 0 {
		t.Fatalf("updated = %v, skipped = %v", updated, skipped)
	}
	data, _ = os.ReadFile(customConfig)
	if !contains(string(data), "base_url: http://127.0.0.1:20188/v1") {
		t.Errorf("HERMES_HOME config not updated:\n%s", data)
	}
	data, _ = os.ReadFile(configPath)
	if string(data) != original {
		t.Errorf("default home config was modified while HERMES_HOME was set:\n%s", data)
	}
}

func TestConfigureAgentsUnknownName(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, _, err := configureAgents("http://127.0.0.1:20188", "", []string{"unknown"}); err == nil {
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
