package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupOmpAgent(t *testing.T, configContent, modelsContent string) (home, agentDir string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	agentDir = filepath.Join(home, ".omp", "agent")
	if err := os.MkdirAll(agentDir, 0755); err != nil {
		t.Fatal(err)
	}
	if configContent != "" {
		if err := os.WriteFile(filepath.Join(agentDir, "config.yml"), []byte(configContent), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if modelsContent != "" {
		if err := os.WriteFile(filepath.Join(agentDir, "models.yml"), []byte(modelsContent), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return home, agentDir
}

func TestConfigureOmpSkipsWhenConfigMissing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("SILPHIUM_MODEL", "")

	updated, skipped, err := configureAgents("http://127.0.0.1:20188", "", []string{"omp"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	wantSkip := "omp: no " + filepath.Join(home, ".omp", "agent", "config.yml")
	if len(updated) != 0 || len(skipped) != 1 || skipped[0] != wantSkip {
		t.Fatalf("updated=%v skipped=%v, want skipped %q", updated, skipped, wantSkip)
	}
	if _, err := os.Stat(filepath.Join(home, ".omp")); !os.IsNotExist(err) {
		t.Fatalf("~/.omp should not be created (err=%v)", err)
	}
}

func TestConfigureOmpWritesProviderAndDefaultRole(t *testing.T) {
	_, agentDir := setupOmpAgent(t, "composer:\n    shape: band\nmemory:\n    backend: local\n", "")
	t.Setenv("SILPHIUM_MODEL", "")

	updated, skipped, err := configureAgents("http://127.0.0.1:20188/", "", []string{"omp"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 1 || len(skipped) != 0 {
		t.Fatalf("updated=%v skipped=%v, want 1 updated", updated, skipped)
	}

	configData, err := os.ReadFile(filepath.Join(agentDir, "config.yml"))
	if err != nil {
		t.Fatal(err)
	}
	configText := string(configData)
	if !contains(configText, "modelRoles:\n  default: silphium/silphium\n") {
		t.Errorf("config.yml missing default role:\n%s", configText)
	}
	if !contains(configText, "    shape: band") || !contains(configText, "    backend: local") {
		t.Errorf("unrelated config.yml settings were lost:\n%s", configText)
	}

	modelsData, err := os.ReadFile(filepath.Join(agentDir, "models.yml"))
	if err != nil {
		t.Fatalf("models.yml should be created when config.yml exists: %v", err)
	}
	wantModels := `providers:
  silphium:
    api: openai-completions
    apiKey: sk-silphium
    baseUrl: http://127.0.0.1:20188/v1
    models:
      - id: silphium
        name: silphium
        reasoning: false
`
	if string(modelsData) != wantModels {
		t.Errorf("models.yml =\n%s\nwant:\n%s", modelsData, wantModels)
	}
}

func TestConfigureOmpUpdatesExistingAndPreservesOthers(t *testing.T) {
	config := `composer:
    shape: band
modelRoles:
    smol: xylem/auto
    default: xylem/xylem-auto-1.1
memory:
    backend: local
`
	models := `providers:
    xylem:
        api: openai-completions
        apiKey: keep-xylem-key
        baseUrl: http://127.0.0.1:8787/v1
        models:
            - id: xylem-auto-1.1
              name: xylem-auto-1.1
              reasoning: false
    silphium:
        api: openai-completions
        apiKey: old-token
        baseUrl: http://old:20188/v1
        extra: stale
        models:
            - id: old-model
              name: old-model
    opencode:
        api: openai-completions
        apiKey: sk-e2e
        baseUrl: http://127.0.0.1:18100/v1
        models:
            - id: deepseek-v4.1-flash
`
	_, agentDir := setupOmpAgent(t, config, models)
	t.Setenv("SILPHIUM_MODEL", "deepseek-v4.1-flash")

	const token = "s3cret-token"
	updated, skipped, err := configureAgents("http://127.0.0.1:20188", token, []string{"omp"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 1 || len(skipped) != 0 {
		t.Fatalf("updated=%v skipped=%v, want 1 updated", updated, skipped)
	}

	configData, _ := os.ReadFile(filepath.Join(agentDir, "config.yml"))
	configText := string(configData)
	if !contains(configText, "    default: silphium/deepseek-v4.1-flash\n") {
		t.Errorf("config.yml default role not updated:\n%s", configText)
	}
	if !contains(configText, "    smol: xylem/auto\n") {
		t.Errorf("config.yml other role lost:\n%s", configText)
	}

	modelsData, _ := os.ReadFile(filepath.Join(agentDir, "models.yml"))
	modelsText := string(modelsData)
	if strings.Count(modelsText, "silphium:") != 1 {
		t.Errorf("silphium provider duplicated:\n%s", modelsText)
	}
	if contains(modelsText, "old-model") || contains(modelsText, "http://old:20188/v1") || contains(modelsText, "extra: stale") {
		t.Errorf("stale silphium provider fields remain:\n%s", modelsText)
	}
	wantBlock := `    silphium:
        api: openai-completions
        apiKey: s3cret-token
        baseUrl: http://127.0.0.1:20188/v1
        models:
            - id: deepseek-v4.1-flash
              name: deepseek-v4.1-flash
              reasoning: false
`
	if !contains(modelsText, wantBlock) {
		t.Errorf("silphium provider not rewritten in 4-space style:\n%s", modelsText)
	}
	if !contains(modelsText, "        apiKey: keep-xylem-key") || !contains(modelsText, "        apiKey: sk-e2e") {
		t.Errorf("other providers were modified:\n%s", modelsText)
	}
	if strings.Count(modelsText, "providers:") != 1 {
		t.Errorf("providers section duplicated:\n%s", modelsText)
	}

	// Re-running is idempotent.
	before := modelsText
	configBefore := configText
	if _, _, err := configureAgents("http://127.0.0.1:20188", token, []string{"omp"}); err != nil {
		t.Fatalf("configureAgents rerun: %v", err)
	}
	againModels, _ := os.ReadFile(filepath.Join(agentDir, "models.yml"))
	againConfig, _ := os.ReadFile(filepath.Join(agentDir, "config.yml"))
	if string(againModels) != before {
		t.Errorf("models.yml changed on rerun:\nbefore:\n%s\nafter:\n%s", before, againModels)
	}
	if string(againConfig) != configBefore {
		t.Errorf("config.yml changed on rerun:\nbefore:\n%s\nafter:\n%s", configBefore, againConfig)
	}
}

func TestConfigureOmpAppendsProviderToExistingProviders(t *testing.T) {
	config := `modelRoles:
  default: xylem/auto
`
	models := `providers:
  xylem:
    api: openai-completions
    apiKey: keep
    baseUrl: http://127.0.0.1:8787/v1
    models:
      - id: auto
        name: auto
  opencode:
    api: openai-completions
    baseUrl: http://127.0.0.1:18100/v1
`
	_, agentDir := setupOmpAgent(t, config, models)
	t.Setenv("SILPHIUM_MODEL", "")

	if _, _, err := configureAgents("http://127.0.0.1:20188", "tok-123", []string{"omp"}); err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(agentDir, "models.yml"))
	text := string(data)
	wantBlock := `  silphium:
    api: openai-completions
    apiKey: tok-123
    baseUrl: http://127.0.0.1:20188/v1
    models:
      - id: silphium
        name: silphium
        reasoning: false
`
	if !contains(text, wantBlock) {
		t.Errorf("silphium provider not appended in 2-space style:\n%s", text)
	}
	if !contains(text, "  xylem:") || !contains(text, "  opencode:") {
		t.Errorf("existing providers lost:\n%s", text)
	}
}

func TestConfigureOmpCreatesModelRolesSection(t *testing.T) {
	_, agentDir := setupOmpAgent(t, "composer:\n  shape: band\n", "providers: {}\n")
	t.Setenv("SILPHIUM_MODEL", "custom-model")

	if _, _, err := configureAgents("http://127.0.0.1:20188", "", []string{"omp"}); err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	configData, _ := os.ReadFile(filepath.Join(agentDir, "config.yml"))
	configText := string(configData)
	if !contains(configText, "modelRoles:\n  default: silphium/custom-model\n") {
		t.Errorf("modelRoles section not created:\n%s", configText)
	}
	if strings.Count(configText, "composer:") != 1 || !contains(configText, "  shape: band") {
		t.Errorf("unrelated settings changed:\n%s", configText)
	}

	modelsData, _ := os.ReadFile(filepath.Join(agentDir, "models.yml"))
	modelsText := string(modelsData)
	if !contains(modelsText, "providers:\n  silphium:\n") {
		t.Errorf("inline empty providers not expanded:\n%s", modelsText)
	}
	if !contains(modelsText, "- id: custom-model\n        name: custom-model\n        reasoning: false") {
		t.Errorf("model id not written:\n%s", modelsText)
	}
}

func TestConfigureOmpRejectsMalformedModels(t *testing.T) {
	_, agentDir := setupOmpAgent(t, "composer:\n  shape: band\n", "- not-a-mapping\n")
	t.Setenv("SILPHIUM_MODEL", "")

	_, _, err := configureAgents("http://127.0.0.1:20188", "", []string{"omp"})
	if err == nil || !strings.Contains(err.Error(), "expected a YAML mapping") {
		t.Fatalf("err = %v, want YAML mapping error", err)
	}
	// Neither file is rewritten when models.yml fails validation.
	data, _ := os.ReadFile(filepath.Join(agentDir, "models.yml"))
	if string(data) != "- not-a-mapping\n" {
		t.Errorf("malformed models.yml was modified:\n%s", data)
	}
	configData, _ := os.ReadFile(filepath.Join(agentDir, "config.yml"))
	if string(configData) != "composer:\n  shape: band\n" {
		t.Errorf("config.yml modified despite models.yml error:\n%s", configData)
	}
}

func TestConfigureOmpEnvDir(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "custom-omp")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte("composer:\n  shape: band\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	t.Setenv("SILPHIUM_MODEL", "")

	updated, skipped, err := configureAgents("http://127.0.0.1:20188", "", []string{"omp"})
	if err != nil {
		t.Fatalf("configureAgents: %v", err)
	}
	if len(updated) != 1 || len(skipped) != 0 {
		t.Fatalf("updated=%v skipped=%v, want 1 updated", updated, skipped)
	}
	if _, err := os.Stat(filepath.Join(dir, "models.yml")); err != nil {
		t.Errorf("models.yml not written under PI_CODING_AGENT_DIR: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".omp")); !os.IsNotExist(err) {
		t.Errorf("default ~/.omp should stay absent when PI_CODING_AGENT_DIR is set")
	}
}

func TestAgentFlagOmpAlias(t *testing.T) {
	var a agentFlag
	if err := a.Set("OMP, oh-my-pi"); err != nil {
		t.Fatalf("omp should be a supported agent: %v", err)
	}
	if len(a.names) != 1 || a.names[0] != "omp" {
		t.Errorf("names = %v, want [omp]", a.names)
	}
}
