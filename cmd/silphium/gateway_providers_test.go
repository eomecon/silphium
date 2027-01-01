package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/service"
)

func TestGatewayProvidersCLI(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	if err := runGatewayProviders(nil); err == nil {
		t.Error("missing providers subcommand should error")
	}
	if err := runGatewayProviders([]string{"list"}); err != nil {
		t.Fatalf("list empty: %v", err)
	}

	// Positional name before flags.
	if err := runGatewayProviders([]string{
		"set", "alpha",
		"--base-url", "https://api.example.com/v1/",
		"--api-key", "key-1",
		"--models", "m1, m2",
	}); err != nil {
		t.Fatalf("set alpha: %v", err)
	}
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(cfg.Gateway.Providers) != 1 {
		t.Fatalf("providers = %+v, want 1", cfg.Gateway.Providers)
	}
	p := cfg.Gateway.Providers[0]
	if p.Name != "alpha" || p.BaseURL != "https://api.example.com/v1" ||
		p.APIKey != "key-1" || p.APIType != "openai" ||
		!reflect.DeepEqual(p.Models, []string{"m1", "m2"}) {
		t.Errorf("provider = %+v", p)
	}

	// Update only api-key (flags before positional name) keeps base URL/models.
	if err := runGatewayProviders([]string{"set", "--api-key", "key-2", "alpha"}); err != nil {
		t.Fatalf("set alpha key only: %v", err)
	}
	cfg, err = service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	p = cfg.Gateway.Providers[0]
	if p.APIKey != "key-2" || p.BaseURL != "https://api.example.com/v1" ||
		!reflect.DeepEqual(p.Models, []string{"m1", "m2"}) {
		t.Errorf("provider after key update = %+v", p)
	}

	if err := runGatewayProviders([]string{"list"}); err != nil {
		t.Fatalf("list: %v", err)
	}

	// Duplicate model across providers is rejected.
	if err := runGatewayProviders([]string{
		"set", "beta", "--base-url", "https://b.example/v1", "--models", "m1",
	}); err == nil {
		t.Error("duplicate model across providers should error")
	}
	if err := runGatewayProviders([]string{
		"set", "alpha", "--api-type", "bogus",
	}); err == nil {
		t.Error("invalid api-type should error")
	}
	if err := runGatewayProviders([]string{"set", "empty"}); err == nil {
		t.Error("missing base-url for a new provider should error")
	}

	if err := runGatewayProviders([]string{"remove", "missing"}); err == nil {
		t.Error("removing a missing provider should error")
	}
	if err := runGatewayProviders([]string{"remove", "alpha"}); err != nil {
		t.Fatalf("remove alpha: %v", err)
	}
	cfg, err = service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig after remove: %v", err)
	}
	if len(cfg.Gateway.Providers) != 0 {
		t.Errorf("providers after remove = %+v, want empty", cfg.Gateway.Providers)
	}
}

func TestGatewayProvidersCLIBailianAutoFill(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	if err := runGatewayProviders([]string{
		"set", "token-bailian",
		"--api-key", "sk-sp-example",
	}); err != nil {
		t.Fatalf("set token-bailian: %v", err)
	}
	p := savedGatewayProvider(t, "token-bailian")
	if p == nil || p.BaseURL != service.BailianTokenPlanBaseURL || p.APIKey != "sk-sp-example" {
		t.Fatalf("provider = %+v, want auto-filled Bailian Token Plan URL", p)
	}
	if p.Billing != service.BillingPostpaid {
		t.Errorf("billing = %q, want postpaid (Bailian token plan is postpaid)", p.Billing)
	}

	if err := runGatewayProviders([]string{
		"set", "custom-bailian",
		"--base-url", "https://custom.example.com/v1",
		"--api-key", "sk-sp-example",
	}); err != nil {
		t.Fatalf("set custom-bailian: %v", err)
	}
	p = savedGatewayProvider(t, "custom-bailian")
	if p == nil || p.BaseURL != "https://custom.example.com/v1" {
		t.Fatalf("provider = %+v, want explicit base URL preserved", p)
	}
}

func TestGatewayProvidersCLIBillingAndModelMeta(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	cfg := service.DefaultConfig()
	cfg.Gateway.Providers = []service.ProviderConfig{{
		Name:    "alpha",
		BaseURL: "https://alpha.example/v1",
		APIType: "openai",
		Models:  []string{"m1", "m2"},
		Billing: service.BillingCodingPlan,
		ModelMeta: map[string]service.ModelMetadata{
			"m1": {Capabilities: []string{service.CapabilityCode}, Quality: 4},
			"m2": {Billing: service.BillingPostpaid},
		},
	}}
	if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	if err := runGatewayProviders([]string{"set", "alpha", "--billing", "pay-as-you-go"}); err != nil {
		t.Fatalf("set billing: %v", err)
	}
	p := savedGatewayProvider(t, "alpha")
	if p == nil || p.Billing != service.BillingPostpaid {
		t.Fatalf("provider after billing update = %+v", p)
	}
	if len(p.ModelMeta) != 2 {
		t.Fatalf("model_meta lost on billing update: %+v", p.ModelMeta)
	}

	if err := runGatewayProviders([]string{"set", "alpha", "--billing", "bogus"}); err == nil {
		t.Error("invalid billing should error")
	}
	if p = savedGatewayProvider(t, "alpha"); p == nil || p.Billing != service.BillingPostpaid {
		t.Fatalf("provider changed after invalid billing: %+v", p)
	}

	// Narrowing --models prunes metadata for removed models and keeps the rest.
	if err := runGatewayProviders([]string{"set", "alpha", "--models", "m1"}); err != nil {
		t.Fatalf("set models: %v", err)
	}
	p = savedGatewayProvider(t, "alpha")
	if p == nil || !reflect.DeepEqual(p.Models, []string{"m1"}) {
		t.Fatalf("provider models = %+v", p)
	}
	if len(p.ModelMeta) != 1 || p.ModelMeta["m1"].Quality != 4 {
		t.Fatalf("model_meta after narrowing = %+v, want only m1", p.ModelMeta)
	}
	if _, ok := p.ModelMeta["m2"]; ok {
		t.Error("removed model m2 kept stale metadata")
	}
}

func savedGatewayProvider(t *testing.T, name string) *service.ProviderConfig {
	t.Helper()
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	for _, p := range cfg.Gateway.Providers {
		if p.Name == name {
			return &p
		}
	}
	return nil
}

func TestSetupModelNameResolution(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SILPHIUM_MODEL", "")

	if got := setupModelName(); got != service.GatewayVirtualModel {
		t.Fatalf("setupModelName() = %q, want virtual model %q", got, service.GatewayVirtualModel)
	}

	cfg := service.DefaultConfig()
	cfg.Gateway.DefaultModel = "provider/model"
	if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	if got := setupModelName(); got != service.GatewayVirtualModel {
		t.Errorf("setupModelName() = %q, want virtual model regardless of gateway.default_model", got)
	}

	t.Setenv("SILPHIUM_MODEL", "env-model")
	if got := setupModelName(); got != "env-model" {
		t.Errorf("setupModelName() = %q, want env-model", got)
	}
}

func TestConfigureQodercnUsesVirtualModelWithoutConfiguredModel(t *testing.T) {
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
	if err := os.WriteFile(qConfig, []byte(`{"security":{"auth":{"selectedType":"qoder-browser"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	updated, skipped, err := configureQodercn(home, gwURL, "")
	if err != nil {
		t.Fatalf("configureQodercn: %v", err)
	}
	if updated == "" || skipped != "" {
		t.Fatalf("updated=%q skipped=%q, want created provider with virtual model", updated, skipped)
	}
	data, err := os.ReadFile(qConfig)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse settings: %v", err)
	}
	model, _ := doc["model"].(map[string]interface{})
	if got := model["name"]; got != "silphium/silphium" {
		t.Errorf("model.name = %v, want silphium/silphium", got)
	}
	providers, _ := doc["providers"].(map[string]interface{})
	prov, _ := providers["silphium"].(map[string]interface{})
	if got := prov["model"]; got != "silphium" {
		t.Errorf("provider model = %v, want silphium", got)
	}
	if got := prov["baseUrl"]; got != gwURL+"/v1" {
		t.Errorf("provider baseUrl = %v, want %s/v1", got, gwURL)
	}
	entries, _ := prov["models"].([]interface{})
	if len(entries) != 1 {
		t.Fatalf("provider models = %v, want 1 entry", prov["models"])
	}
	entry, _ := entries[0].(map[string]interface{})
	if entry["model"] != "silphium" || entry["displayName"] != "silphium" {
		t.Errorf("model entry = %v, want silphium", entry)
	}
	security, _ := doc["security"].(map[string]interface{})
	auth, _ := security["auth"].(map[string]interface{})
	if got := auth["selectedType"]; got != "openai" {
		t.Errorf("auth.selectedType = %v, want openai", got)
	}
}

func TestConfigureQodercnDoesNotRequireGatewayModelsEndpoint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QODER_CONFIG_DIR", "")
	t.Setenv("SILPHIUM_MODEL", "")

	const gwURL = "http://127.0.0.1:1"

	qDir := filepath.Join(home, ".qoder-cn")
	if err := os.MkdirAll(qDir, 0755); err != nil {
		t.Fatal(err)
	}
	qConfig := filepath.Join(qDir, "settings.json")
	if err := os.WriteFile(qConfig, []byte(`{"security":{"auth":{"selectedType":"qoder-browser"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	updated, skipped, err := configureQodercn(home, gwURL, "")
	if err != nil {
		t.Fatalf("configureQodercn: %v", err)
	}
	if updated == "" || skipped != "" {
		t.Errorf("updated=%q skipped=%q, want virtual model configured without contacting gateway", updated, skipped)
	}
	data, err := os.ReadFile(qConfig)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse settings: %v", err)
	}
	model, _ := doc["model"].(map[string]interface{})
	if got := model["name"]; got != "silphium/silphium" {
		t.Errorf("model.name = %v, want silphium/silphium", got)
	}
}

func TestConfigureQodercnReconcilesStaleModel(t *testing.T) {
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
	original := `{
  "model": {"name": "xylem/xylem-auto-1.1"},
  "providers": {
    "xylem": {
      "protocol": "openai",
      "baseUrl": "http://old/v1",
      "apiKey": "sk-keep",
      "model": "xylem-auto-1.1",
      "models": [{"model": "xylem-auto-1.1", "displayName": "xylem-auto-1.1"}]
    }
  }
}`
	if err := os.WriteFile(qConfig, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}

	updated, skipped, err := configureQodercn(home, gwURL, "")
	if err != nil {
		t.Fatalf("configureQodercn: %v", err)
	}
	if updated == "" || skipped != "" {
		t.Fatalf("updated=%q skipped=%q, want updated config", updated, skipped)
	}
	data, err := os.ReadFile(qConfig)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse settings: %v", err)
	}
	model, _ := doc["model"].(map[string]interface{})
	if got := model["name"]; got != "xylem/silphium" {
		t.Errorf("model.name = %v, want xylem/silphium", got)
	}
	providers, _ := doc["providers"].(map[string]interface{})
	prov, _ := providers["xylem"].(map[string]interface{})
	if got := prov["model"]; got != "silphium" {
		t.Errorf("provider model = %v, want silphium", got)
	}
	if got := prov["apiKey"]; got != "sk-keep" {
		t.Errorf("provider apiKey = %v, want preserved key", got)
	}
	if got := prov["baseUrl"]; got != gwURL+"/v1" {
		t.Errorf("provider baseUrl = %v, want %s/v1", got, gwURL)
	}
	entries, _ := prov["models"].([]interface{})
	if len(entries) != 1 {
		t.Fatalf("provider models = %v, want 1 virtual model", prov["models"])
	}
	entry, _ := entries[0].(map[string]interface{})
	if entry["model"] != "silphium" || entry["displayName"] != "silphium" {
		t.Errorf("model entry = %v, want silphium", entry)
	}
	if strings.Contains(string(data), "xylem-auto-1.1") {
		t.Errorf("stale model still present:\n%s", data)
	}
}

func TestConfigureQodercnMigratesConfiguredModelToVirtualAlias(t *testing.T) {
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
	original := `{
  "model": {"name": "local/second-model"},
  "providers": {
    "local": {
      "baseUrl": "http://old/v1",
      "model": "second-model",
      "models": [{"model": "second-model", "displayName": "second-model"}]
    }
  }
}`
	if err := os.WriteFile(qConfig, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}

	updated, skipped, err := configureQodercn(home, gwURL, "")
	if err != nil {
		t.Fatalf("configureQodercn: %v", err)
	}
	if updated == "" || skipped != "" {
		t.Fatalf("updated=%q skipped=%q, want updated config", updated, skipped)
	}
	data, err := os.ReadFile(qConfig)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse settings: %v", err)
	}
	model, _ := doc["model"].(map[string]interface{})
	if got := model["name"]; got != "local/silphium" {
		t.Errorf("model.name = %v, want local/silphium", got)
	}
	providers, _ := doc["providers"].(map[string]interface{})
	prov, _ := providers["local"].(map[string]interface{})
	if got := prov["model"]; got != "silphium" {
		t.Errorf("provider model = %v, want silphium", got)
	}
	if got := prov["baseUrl"]; got != gwURL+"/v1" {
		t.Errorf("provider baseUrl = %v, want %s/v1", got, gwURL)
	}
	entries, _ := prov["models"].([]interface{})
	if len(entries) != 1 {
		t.Fatalf("provider models = %v, want 1 virtual model", prov["models"])
	}
	entry, _ := entries[0].(map[string]interface{})
	if entry["model"] != "silphium" || entry["displayName"] != "silphium" {
		t.Errorf("model entry = %v, want silphium", entry)
	}
	if strings.Contains(string(data), "second-model") {
		t.Errorf("old concrete model still present:\n%s", data)
	}
}

func TestGatewayProvidersCLIUsageSecretRef(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const ref = "cmdb://service:aliyun-yitushenghua/aliyun_aksk_b"
	if err := runGatewayProviders([]string{
		"set", "token-bailian",
		"--base-url", service.BailianTokenPlanBaseURL,
		"--api-key", "sk-sp-a",
		"--usage-secret-ref", ref,
	}); err != nil {
		t.Fatalf("set with usage-secret-ref: %v", err)
	}
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(cfg.Gateway.Providers) != 1 || cfg.Gateway.Providers[0].UsageSecretRef != ref {
		t.Fatalf("providers = %+v, want usage_secret_ref %s", cfg.Gateway.Providers, ref)
	}

	// A malformed reference is rejected and leaves the stored value untouched.
	if err := runGatewayProviders([]string{
		"set", "token-bailian", "--usage-secret-ref", "env://ALIYUN_AK",
	}); err == nil {
		t.Error("invalid usage-secret-ref should error")
	}
	cfg, err = service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig after rejected ref: %v", err)
	}
	if cfg.Gateway.Providers[0].UsageSecretRef != ref {
		t.Errorf("usage_secret_ref after rejection = %q, want %q", cfg.Gateway.Providers[0].UsageSecretRef, ref)
	}

	// Passing an empty value clears the per-provider ref (back to the gateway default).
	if err := runGatewayProviders([]string{
		"set", "token-bailian", "--usage-secret-ref", "",
	}); err != nil {
		t.Fatalf("clear usage-secret-ref: %v", err)
	}
	cfg, err = service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig after clear: %v", err)
	}
	if cfg.Gateway.Providers[0].UsageSecretRef != "" {
		t.Errorf("usage_secret_ref after clear = %q, want empty", cfg.Gateway.Providers[0].UsageSecretRef)
	}
}
