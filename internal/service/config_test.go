package service

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	// Check DB defaults
	if cfg.DB.Bind != "127.0.0.1:20180" {
		t.Errorf("DB.Bind = %s, want 127.0.0.1:20180", cfg.DB.Bind)
	}
	if cfg.DB.User != "root" {
		t.Errorf("DB.User = %s, want root", cfg.DB.User)
	}
	if cfg.DB.Pass != "root" {
		t.Errorf("DB.Pass = %s, want root", cfg.DB.Pass)
	}
	if cfg.DB.NS != "silphium" {
		t.Errorf("DB.NS = %s, want silphium", cfg.DB.NS)
	}
	if cfg.DB.DB != "main" {
		t.Errorf("DB.DB = %s, want main", cfg.DB.DB)
	}

	// Check Gateway defaults
	if cfg.Gateway.Port != 20188 {
		t.Errorf("Gateway.Port = %d, want 20188", cfg.Gateway.Port)
	}
	if cfg.Gateway.DefaultModel != "" {
		t.Errorf("Gateway.DefaultModel = %q, want empty", cfg.Gateway.DefaultModel)
	}
	if len(cfg.Gateway.Providers) != 0 {
		t.Errorf("Gateway.Providers = %v, want empty", cfg.Gateway.Providers)
	}
	if cfg.Gateway.Host != "127.0.0.1" {
		t.Errorf("Gateway.Host = %s, want 127.0.0.1", cfg.Gateway.Host)
	}
	if !cfg.Gateway.Compress {
		t.Error("Gateway.Compress = false, want true")
	}
	if cfg.Gateway.CompressMin != 1500 {
		t.Errorf("Gateway.CompressMin = %d, want 1500", cfg.Gateway.CompressMin)
	}
	if cfg.Gateway.CompressKeep != 4 {
		t.Errorf("Gateway.CompressKeep = %d, want 4", cfg.Gateway.CompressKeep)
	}
	if cfg.Gateway.URL != "" {
		t.Errorf("Gateway.URL = %q, want empty", cfg.Gateway.URL)
	}
}

func TestConnectHost(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1": "127.0.0.1",
		"0.0.0.0":   "127.0.0.1",
		"::":        "127.0.0.1",
		"":          "127.0.0.1",
		"10.0.0.5":  "10.0.0.5",
		"::1":       "[::1]",
	}
	for host, want := range cases {
		if got := ConnectHost(host); got != want {
			t.Errorf("ConnectHost(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestGatewayAuthRequired(t *testing.T) {
	cases := []struct {
		name string
		cfg  GatewayConfig
		want bool
	}{
		{"default", GatewayConfig{}, false},
		{"auth none", GatewayConfig{Auth: "none"}, false},
		{"auth device", GatewayConfig{Auth: "device"}, true},
		{"auth device case", GatewayConfig{Auth: " Device "}, true},
		{"static token", GatewayConfig{Token: "s3cret-token"}, true},
		{"token wins over none", GatewayConfig{Token: "s3cret-token", Auth: "none"}, true},
	}
	for _, tc := range cases {
		if got := tc.cfg.AuthRequired(); got != tc.want {
			t.Errorf("%s: AuthRequired() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestGatewayTokensPath(t *testing.T) {
	path := GatewayTokensPath()
	if filepath.Base(path) != "tokens.json" || filepath.Base(filepath.Dir(path)) != "gateway" {
		t.Errorf("GatewayTokensPath() = %q, want .../gateway/tokens.json", path)
	}
}

func TestGatewayConfigValidateProviders(t *testing.T) {
	valid := GatewayConfig{
		Providers: []ProviderConfig{{
			Name:    " alpha ",
			BaseURL: "https://api.example.com/v1/",
			APIType: "",
			Models:  []string{" alpha "},
		}},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	bad := []GatewayConfig{
		{Providers: []ProviderConfig{{Name: "", BaseURL: "https://example.com"}}},
		{Providers: []ProviderConfig{{Name: "a/b", BaseURL: "https://example.com"}}},
		{Providers: []ProviderConfig{{Name: "a", BaseURL: "not-a-url"}}},
		{Providers: []ProviderConfig{{Name: "a", BaseURL: "https://example.com", APIType: "bogus"}}},
		{
			Providers: []ProviderConfig{
				{Name: "a", BaseURL: "https://a.example", Models: []string{"m"}},
				{Name: "b", BaseURL: "https://b.example", Models: []string{"m"}},
			},
		},
		{
			Providers: []ProviderConfig{
				{Name: "a", BaseURL: "https://a.example"},
				{Name: "a", BaseURL: "https://b.example"},
			},
		},
		{DefaultModel: GatewayVirtualModel},
		{Providers: []ProviderConfig{{Name: "a", BaseURL: "https://a.example", Models: []string{GatewayVirtualModel}}}},
		{Providers: []ProviderConfig{{Name: "a", BaseURL: "https://a.example", Vendor: "bogus"}}},
		{Providers: []ProviderConfig{{Name: "a", BaseURL: "https://a.example", Models: []string{"m"}, ModelVendors: map[string]string{"m": "bogus"}}}},
		{Providers: []ProviderConfig{{Name: "a", BaseURL: "https://a.example", Models: []string{"m"}, ModelVendors: map[string]string{"other": "bailian"}}}},
	}
	for i, cfg := range bad {
		if err := cfg.Validate(); err == nil {
			t.Errorf("bad config %d accepted: %+v", i, cfg)
		}
	}
}

func TestGatewayConfigValidateBailianUsageSecretRef(t *testing.T) {
	ok := GatewayConfig{BailianUsageSecretRef: " cmdb://service:aliyun-yitushenghua/aliyun_aksk "}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid cmdb ref rejected: %v", err)
	}
	for _, ref := range []string{
		"env://ALIYUN_AK",
		"cmdb://only-ci",
		"cmdb://service/",
		"cmdb:///name",
		"service/name",
	} {
		if err := (GatewayConfig{BailianUsageSecretRef: ref}).Validate(); err == nil {
			t.Errorf("ref %q accepted, want validation error", ref)
		}
	}
	// The field must survive a TOML round trip and stay ahead of providers.
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := DefaultConfig()
	cfg.Gateway.BailianUsageSecretRef = "cmdb://service:aliyun-yitushenghua/aliyun_aksk"
	cfg.Gateway.Providers = []ProviderConfig{{Name: "p", BaseURL: "https://api.example.com/v1", APIType: "openai"}}
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if loaded.Gateway.BailianUsageSecretRef != cfg.Gateway.BailianUsageSecretRef {
		t.Errorf("round trip ref = %q, want %q", loaded.Gateway.BailianUsageSecretRef, cfg.Gateway.BailianUsageSecretRef)
	}
}

func TestGatewayConfigValidateProviderUsageSecretRef(t *testing.T) {
	ok := GatewayConfig{Providers: []ProviderConfig{{
		Name:           "token-bailian",
		BaseURL:        "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1",
		APIType:        "openai",
		UsageSecretRef: " cmdb://service:aliyun-yitushenghua/aliyun_aksk_b ",
	}}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid provider usage_secret_ref rejected: %v", err)
	}
	if got := ok.Providers[0].Normalized().UsageSecretRef; got != "cmdb://service:aliyun-yitushenghua/aliyun_aksk_b" {
		t.Errorf("Normalized().UsageSecretRef = %q", got)
	}
	for _, ref := range []string{
		"env://ALIYUN_AK",
		"cmdb://only-ci",
		"cmdb://service/",
		"cmdb:///name",
		"service/name",
	} {
		cfg := GatewayConfig{Providers: []ProviderConfig{{
			Name:           "token-bailian",
			BaseURL:        "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1",
			APIType:        "openai",
			UsageSecretRef: ref,
		}}}
		if err := cfg.Validate(); err == nil {
			t.Errorf("usage_secret_ref %q accepted, want validation error", ref)
		}
	}
	// The field must survive a TOML round trip under [[gateway.providers]].
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := DefaultConfig()
	cfg.Gateway.Providers = []ProviderConfig{{
		Name:           "token-bailian",
		BaseURL:        "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1",
		APIType:        "openai",
		UsageSecretRef: "cmdb://service:aliyun-yitushenghua/aliyun_aksk",
	}}
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(loaded.Gateway.Providers) != 1 || loaded.Gateway.Providers[0].UsageSecretRef != cfg.Gateway.Providers[0].UsageSecretRef {
		t.Errorf("round trip providers = %+v", loaded.Gateway.Providers)
	}
}

func TestProviderConfigNormalized(t *testing.T) {
	got := ProviderConfig{
		Name:    " alpha ",
		BaseURL: "https://api.example.com/v1/",
		APIKey:  " key ",
		APIType: " ",
		Vendor:  " Bailian ",
		ModelVendors: map[string]string{
			"m1":    "BAILIAN",
			" m2 ":  " DeepSeek ",
			"":      "moonshot",
			"m3":    "",
			"extra": "zhipu",
		},
		Models: []string{" m1 ", "m2", "m1", ""},
	}.Normalized()
	if got.Name != "alpha" ||
		got.BaseURL != "https://api.example.com/v1" ||
		got.APIKey != "key" ||
		got.APIType != "openai" ||
		got.Vendor != "bailian" ||
		!reflect.DeepEqual(got.Models, []string{"m1", "m2"}) {
		t.Errorf("Normalized() = %+v", got)
	}
	wantVendors := map[string]string{"m2": "deepseek", "m3": "auto", "extra": "zhipu"}
	if !reflect.DeepEqual(got.ModelVendors, wantVendors) {
		t.Errorf("ModelVendors = %+v, want %+v", got.ModelVendors, wantVendors)
	}

	defaulted := ProviderConfig{Name: "a", BaseURL: "https://a.example", Vendor: "  "}.Normalized()
	if defaulted.Vendor != "auto" || defaulted.ModelVendors != nil {
		t.Errorf("defaulted = %+v", defaulted)
	}
	redundant := ProviderConfig{
		Name:         "a",
		BaseURL:      "https://a.example",
		Vendor:       "bailian",
		ModelVendors: map[string]string{"m1": "bailian"},
		Models:       []string{"m1"},
	}.Normalized()
	if redundant.ModelVendors != nil {
		t.Errorf("redundant overrides kept: %+v", redundant.ModelVendors)
	}
}

func TestProviderConfigVendorRoundTrip(t *testing.T) {
	const name = "transparent-proxy"
	cfg := &Config{
		Gateway: GatewayConfig{
			Providers: []ProviderConfig{{
				Name:         name,
				BaseURL:      "https://llm-proxy.corp.example/v1",
				APIType:      "openai",
				Vendor:       "bailian",
				ModelVendors: map[string]string{"deepseek-v4.1-flash": "deepseek"},
				Models:       []string{"qwen3.7-plus", "deepseek-v4.1-flash"},
			}},
		},
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(loaded.Gateway.Providers) != 1 {
		t.Fatalf("providers = %+v", loaded.Gateway.Providers)
	}
	got := loaded.Gateway.Providers[0].Normalized()
	if got.Name != name || got.Vendor != "bailian" || got.ModelVendors["deepseek-v4.1-flash"] != "deepseek" {
		t.Fatalf("round-tripped provider = %+v", got)
	}
	if err := loaded.Gateway.Validate(); err != nil {
		t.Fatalf("Validate round-tripped config: %v", err)
	}
}

func TestGatewayConfigURLs(t *testing.T) {
	local := GatewayConfig{Host: "127.0.0.1", Port: 20188}
	if got, want := local.ListenAddr(), "127.0.0.1:20188"; got != want {
		t.Errorf("ListenAddr = %q, want %q", got, want)
	}
	if got, want := local.LocalBaseURL(), "http://127.0.0.1:20188"; got != want {
		t.Errorf("LocalBaseURL = %q, want %q", got, want)
	}
	if got, want := local.BaseURL(), "http://127.0.0.1:20188"; got != want {
		t.Errorf("BaseURL = %q, want %q", got, want)
	}

	// Wildcard listen host still yields a dialable local URL.
	wild := GatewayConfig{Host: "0.0.0.0", Port: 20188}
	if got, want := wild.ListenAddr(), "0.0.0.0:20188"; got != want {
		t.Errorf("ListenAddr = %q, want %q", got, want)
	}
	if got, want := wild.LocalBaseURL(), "http://127.0.0.1:20188"; got != want {
		t.Errorf("LocalBaseURL = %q, want %q", got, want)
	}

	// An explicit shared URL wins over the local listen address.
	shared := GatewayConfig{Host: "127.0.0.1", Port: 20188, URL: "http://192.168.1.10:20188/"}
	if got, want := shared.BaseURL(), "http://192.168.1.10:20188"; got != want {
		t.Errorf("BaseURL = %q, want %q", got, want)
	}
	if got, want := shared.LocalBaseURL(), "http://127.0.0.1:20188"; got != want {
		t.Errorf("LocalBaseURL = %q, want %q", got, want)
	}
}

func TestLoadConfigNonExistent(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "nonexistent.toml")

	cfg, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	// Should return default config
	if cfg.DB.Bind != "127.0.0.1:20180" {
		t.Errorf("DB.Bind = %s, want default 127.0.0.1:20180", cfg.DB.Bind)
	}

	// The default config file should have been created so the user can edit it.
	if _, err := os.Stat(configPath); err != nil {
		t.Fatalf("default config file was not created: %v", err)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read created config: %v", err)
	}
	if len(data) == 0 {
		t.Error("created config file is empty")
	}
}

func TestSaveAndLoadConfig(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")

	// Create custom config
	cfg := &Config{
		DB: DBConfig{
			Bind:    "127.0.0.1:9999",
			User:    "testuser",
			Pass:    "testpass",
			NS:      "testns",
			DB:      "testdb",
			DataDir: "/tmp/testdata",
			LogFile: "/tmp/test.log",
		},
		Gateway: GatewayConfig{
			Port:         9999,
			DefaultModel: "test/model",
			Host:         "0.0.0.0",
			URL:          "http://192.168.1.10:20188",
			Token:        "s3cret-token",
			Compress:     false,
			CompressMin:  2000,
			CompressKeep: 10,
			LogFile:      "/tmp/gateway.log",
			Providers: []ProviderConfig{
				{
					Name:    "test",
					BaseURL: "https://api.example.com/v1",
					APIKey:  "key-1",
					APIType: "openai",
					Models:  []string{"test/model"},
				},
			},
		},
	}

	// Save config
	if err := SaveConfig(configPath, cfg); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}

	// Verify file exists
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		t.Fatal("Config file was not created")
	}

	// Load config
	loaded, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	// Verify DB config
	if loaded.DB.Bind != cfg.DB.Bind {
		t.Errorf("DB.Bind = %s, want %s", loaded.DB.Bind, cfg.DB.Bind)
	}
	if loaded.DB.User != cfg.DB.User {
		t.Errorf("DB.User = %s, want %s", loaded.DB.User, cfg.DB.User)
	}
	if loaded.DB.Pass != cfg.DB.Pass {
		t.Errorf("DB.Pass = %s, want %s", loaded.DB.Pass, cfg.DB.Pass)
	}
	if loaded.DB.NS != cfg.DB.NS {
		t.Errorf("DB.NS = %s, want %s", loaded.DB.NS, cfg.DB.NS)
	}
	if loaded.DB.DB != cfg.DB.DB {
		t.Errorf("DB.DB = %s, want %s", loaded.DB.DB, cfg.DB.DB)
	}

	// Verify Gateway config
	if loaded.Gateway.Port != cfg.Gateway.Port {
		t.Errorf("Gateway.Port = %d, want %d", loaded.Gateway.Port, cfg.Gateway.Port)
	}
	if loaded.Gateway.DefaultModel != cfg.Gateway.DefaultModel {
		t.Errorf("Gateway.DefaultModel = %q, want %q", loaded.Gateway.DefaultModel, cfg.Gateway.DefaultModel)
	}
	if !reflect.DeepEqual(loaded.Gateway.Providers, cfg.Gateway.Providers) {
		t.Errorf("Gateway.Providers = %+v, want %+v", loaded.Gateway.Providers, cfg.Gateway.Providers)
	}
	if loaded.Gateway.Host != cfg.Gateway.Host {
		t.Errorf("Gateway.Host = %s, want %s", loaded.Gateway.Host, cfg.Gateway.Host)
	}
	if loaded.Gateway.URL != cfg.Gateway.URL {
		t.Errorf("Gateway.URL = %s, want %s", loaded.Gateway.URL, cfg.Gateway.URL)
	}
	if loaded.Gateway.Compress != cfg.Gateway.Compress {
		t.Errorf("Gateway.Compress = %v, want %v", loaded.Gateway.Compress, cfg.Gateway.Compress)
	}
	if loaded.Gateway.CompressMin != cfg.Gateway.CompressMin {
		t.Errorf("Gateway.CompressMin = %d, want %d", loaded.Gateway.CompressMin, cfg.Gateway.CompressMin)
	}
	if loaded.Gateway.CompressKeep != cfg.Gateway.CompressKeep {
		t.Errorf("Gateway.CompressKeep = %d, want %d", loaded.Gateway.CompressKeep, cfg.Gateway.CompressKeep)
	}
}

func TestSaveConfigOwnerOnlyPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	// Simulate a world-readable config left behind by an older build.
	if err := os.WriteFile(path, []byte("old = true\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.Gateway.Token = "s3cret-token"
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Errorf("config mode = %o, want 0600", perm)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Gateway.Token != "s3cret-token" {
		t.Errorf("loaded token = %q, want s3cret-token", loaded.Gateway.Token)
	}
}

func TestIsLoopbackHost(t *testing.T) {
	loopback := []string{"127.0.0.1", "127.0.0.2", "::1", "[::1]", "localhost"}
	for _, h := range loopback {
		if !IsLoopbackHost(h) {
			t.Errorf("IsLoopbackHost(%q) = false, want true", h)
		}
	}
	remote := []string{"0.0.0.0", "::", "", "192.168.1.10", "10.0.0.1", "example.com"}
	for _, h := range remote {
		if IsLoopbackHost(h) {
			t.Errorf("IsLoopbackHost(%q) = true, want false", h)
		}
	}
}

func TestHomeDir(t *testing.T) {
	home := HomeDir()
	if home == "" {
		t.Error("HomeDir returned empty string")
	}

	// Should be able to stat the directory
	if _, err := os.Stat(home); os.IsNotExist(err) {
		t.Errorf("HomeDir returned non-existent path: %s", home)
	}
}

func TestConfigPath(t *testing.T) {
	path := ConfigPath()
	if path == "" {
		t.Error("ConfigPath returned empty string")
	}

	// Should end with config.toml
	if filepath.Base(path) != "config.toml" {
		t.Errorf("ConfigPath = %s, want filename config.toml", path)
	}

	// Should be in .silphium directory
	if filepath.Base(filepath.Dir(path)) != ".silphium" {
		t.Errorf("ConfigPath parent = %s, want .silphium", filepath.Dir(path))
	}
}

func TestRepoConfigValidate(t *testing.T) {
	if err := (RepoConfig{}).Validate(); err != nil {
		t.Errorf("empty repo config should be valid: %v", err)
	}
	tooMany := make([]string, 11)
	for i := range tooMany {
		tooMany[i] = "/tmp/p"
	}
	if err := (RepoConfig{ScanRoots: tooMany}).Validate(); err == nil {
		t.Errorf("11 scan_roots should be rejected")
	}
	if err := (RepoConfig{ScanRoots: []string{"~/code", "  "}}).Validate(); err == nil {
		t.Errorf("blank scan_root should be rejected")
	}
	if err := (RepoConfig{ScanRoots: make([]string, 10)}).Validate(); err == nil {
		t.Errorf("blank scan_roots should be rejected")
	}
	ten := make([]string, 10)
	for i := range ten {
		ten[i] = "/tmp/p"
	}
	if err := (RepoConfig{ScanRoots: ten}).Validate(); err != nil {
		t.Errorf("10 scan_roots should be valid: %v", err)
	}
}

func TestRepoConfigNormalized(t *testing.T) {
	cases := []struct {
		in    RepoConfig
		depth int
		roots []string
	}{
		{RepoConfig{}, 2, nil},
		{RepoConfig{ScanDepth: 1}, 1, nil},
		{RepoConfig{ScanDepth: -3}, 1, nil},
		{RepoConfig{ScanDepth: 9}, 4, nil},
		{RepoConfig{ScanRoots: []string{" ~/code ", "", "  ", "/tmp/x"}, ScanDepth: 3}, 3, []string{"~/code", "/tmp/x"}},
	}
	for _, c := range cases {
		got := c.in.Normalized()
		if got.ScanDepth != c.depth {
			t.Errorf("%+v: depth = %d, want %d", c.in, got.ScanDepth, c.depth)
		}
		if !reflect.DeepEqual(got.ScanRoots, c.roots) {
			t.Errorf("%+v: roots = %v, want %v", c.in, got.ScanRoots, c.roots)
		}
	}
}

func TestLoadConfigRepoSection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	body := "[repo]\nscan_roots = [\"~/code/github/eomecon\"]\nscan_depth = 3\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(cfg.Repo.ScanRoots) != 1 || cfg.Repo.ScanRoots[0] != "~/code/github/eomecon" || cfg.Repo.ScanDepth != 3 {
		t.Errorf("Repo = %+v", cfg.Repo)
	}
	bad := "[repo]\nscan_roots = [\"\"]\n"
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(path); err == nil {
		t.Errorf("LoadConfig should reject blank scan_root")
	}
}
