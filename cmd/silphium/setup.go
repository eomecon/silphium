package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/eomecon/silphium/internal/service"
	"github.com/eomecon/silphium/internal/store"
)

// supportedAgents are the agents `silphium setup` can point at the gateway, in
// the order they are configured by default.
var supportedAgents = []string{"claude", "codex", "opencode", "qodercn"}

// agentFlag collects --agent values. The flag is repeatable and each value may
// also be a comma-separated list, e.g. `--agent claude,codex`.
type agentFlag struct {
	names []string
}

// String implements flag.Value. The zero value means "not set" (all agents).
func (a *agentFlag) String() string { return strings.Join(a.names, ",") }

// Set implements flag.Value. Names are case-insensitive and normalized to the
// canonical form used by supportedAgents; an unknown name is rejected here,
// before setup starts any service.
func (a *agentFlag) Set(raw string) error {
	for _, part := range strings.Split(raw, ",") {
		name := strings.ToLower(strings.TrimSpace(part))
		if name == "" {
			continue
		}
		if name == "claude-code" {
			name = "claude"
		}
		if name == "qoder-cn" {
			name = "qodercn"
		}
		if !isSupportedAgent(name) {
			return fmt.Errorf("未知 agent %q（可选：%s）", strings.TrimSpace(part), strings.Join(supportedAgents, "、"))
		}
		if !hasString(a.names, name) {
			a.names = append(a.names, name)
		}
	}
	return nil
}

func isSupportedAgent(name string) bool {
	for _, s := range supportedAgents {
		if s == name {
			return true
		}
	}
	return false
}

func hasString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// runSetup brings a fresh machine to a working state in one command:
//
//  1. write ~/.silphium/config.toml with defaults if missing
//  2. install surreal if it is missing
//  3. start DB (if not already running)
//  4. apply schema (embedded migrations)
//  5. start Gateway (which also ensures DB)
//  6. point Claude Code, Codex and opencode config files at the Gateway
//
// It is idempotent: every step checks the current state first.
func runSetup(args []string) error {
	fs := newFlagSet("setup")
	skipAgents := fs.Bool("no-agents", false, "skip updating Claude Code / Codex / opencode / Qoder CN config files")
	var agents agentFlag
	fs.Var(&agents, "agent", "only configure these agents: claude, codex, opencode, qodercn (repeatable or comma-separated)")
	gatewayHost := fs.String("gateway-host", "", "Gateway 监听地址写入配置，远程访问用 0.0.0.0")
	gatewayFlag := fs.String("gateway", "", "Gateway 地址；多台电脑共享远程 Gateway 时指定（如 http://192.168.1.10:20188），本机地址则恢复本地 Gateway")
	gatewayToken := fs.String("gateway-token", "", "Gateway 共享访问 token；服务端与客户端填同一个即可，显式传空字符串可清除")
	gatewayAuth := fs.String("gateway-auth", "", "Gateway 认证模式：device 启用 device_code 登录并要求远程请求带 token；none 关闭")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *skipAgents && len(agents.names) > 0 {
		return fmt.Errorf("--no-agents 与 --agent 不能同时使用")
	}
	tokenSet, authSet := false, false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "gateway-token":
			tokenSet = true
		case "gateway-auth":
			authSet = true
		}
	})
	// Validate the gateway flags before any side effect so a typo does not leave
	// a half-initialised machine behind.
	var newGatewayURL string
	if *gatewayFlag != "" {
		norm, err := normalizeGatewayURL(*gatewayFlag)
		if err != nil {
			return err
		}
		newGatewayURL = norm
	}
	newGatewayToken := strings.TrimSpace(*gatewayToken)
	if tokenSet && newGatewayToken != "" {
		if err := validateGatewayToken(newGatewayToken); err != nil {
			return err
		}
	}
	newGatewayAuth := ""
	if authSet {
		auth, err := normalizeGatewayAuth(*gatewayAuth)
		if err != nil {
			return err
		}
		newGatewayAuth = auth
	}
	newGatewayHost := strings.TrimSpace(*gatewayHost)
	if *gatewayHost != "" {
		if err := validateGatewayHost(newGatewayHost); err != nil {
			return err
		}
	}
	selected := supportedAgents
	if len(agents.names) > 0 {
		selected = agents.names
	}

	// 1. Config file (LoadConfig writes defaults when missing).
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	gatewayChange := applySetupGatewayFlags(cfg, newGatewayHost, newGatewayURL, newGatewayToken, newGatewayAuth, tokenSet, authSet)
	if gatewayChange.hostChanged || gatewayChange.urlChanged || gatewayChange.tokenChanged || gatewayChange.authChanged {
		if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
			return fmt.Errorf("save config: %w", err)
		}
		if gatewayChange.hostChanged {
			fmt.Printf("✓ config: gateway.host -> %s\n", cfg.Gateway.Host)
		}
		if gatewayChange.urlChanged {
			if cfg.Gateway.URL != "" {
				fmt.Printf("✓ config: gateway.url -> %s\n", cfg.Gateway.URL)
			} else {
				fmt.Printf("✓ config: gateway.url cleared (use local gateway)\n")
			}
		}
		if gatewayChange.tokenChanged {
			if cfg.Gateway.Token != "" {
				fmt.Printf("✓ config: gateway.token set\n")
			} else {
				fmt.Printf("✓ config: gateway.token cleared\n")
			}
		}
		if gatewayChange.authChanged {
			if cfg.Gateway.Auth == "" {
				fmt.Printf("✓ config: gateway.auth -> none\n")
			} else {
				fmt.Printf("✓ config: gateway.auth -> %s\n", cfg.Gateway.Auth)
			}
		}
	}
	fmt.Printf("✓ config: %s\n", service.ConfigPath())

	// 2. surreal binary.
	if _, err := service.EnsureSurrealBin(func(format string, args ...any) {
		fmt.Printf("  "+format+"\n", args...)
	}); err != nil {
		return fmt.Errorf("surreal: %w", err)
	}

	ctx := context.Background()

	// 3. DB service.
	dbSvc := service.NewDBService(&cfg.DB)
	if dbSvc.IsRunning() {
		fmt.Printf("✓ DB: already running\n")
	} else {
		if err := dbSvc.Start(ctx); err != nil {
			return fmt.Errorf("start DB: %w", err)
		}
		fmt.Printf("✓ DB: started on %s\n", cfg.DB.Bind)
	}

	// 4. Schema.
	scfg := store.Config{
		Endpoint:  "ws://" + cfg.DB.Bind,
		Username:  cfg.DB.User,
		Password:  cfg.DB.Pass,
		Namespace: cfg.DB.NS,
		Database:  cfg.DB.DB,
	}
	s, err := store.Open(ctx, scfg)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	applied, err := s.ApplySchema(ctx)
	_ = s.Close(ctx)
	if err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	fmt.Printf("✓ schema: applied (%d statements)\n", applied)

	// 5. Gateway service. A shared (remote) gateway is used as-is; only a local
	// gateway is started and managed here.
	remoteGateway := gatewayChange.remoteGateway
	gwSvc := service.NewGatewayService(cfg)
	switch {
	case remoteGateway:
		if gwSvc.IsRunning() {
			fmt.Printf("✓ gateway: local gateway running, clients use shared %s\n", cfg.Gateway.URL)
		} else {
			fmt.Printf("- gateway: using shared %s (local gateway not started)\n", cfg.Gateway.URL)
		}
		tokenChanged, err := resolveRemoteGatewayToken(ctx, cfg, cfg.Gateway.URL, "", os.Stdout)
		if err != nil {
			return err
		}
		if tokenChanged {
			if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
				return fmt.Errorf("save config: %w", err)
			}
			gatewayChange.tokenChanged = true
			fmt.Printf("✓ config: gateway.token <- device_code 登录签发（已保存）\n")
		}
	case gwSvc.IsRunning():
		if gatewayChange.hostChanged || gatewayChange.tokenChanged || gatewayChange.authChanged {
			if err := gwSvc.Restart(ctx); err != nil {
				return fmt.Errorf("restart gateway: %w", err)
			}
			fmt.Printf("✓ gateway: restarted on %s\n", cfg.Gateway.ListenAddr())
		} else {
			fmt.Printf("✓ gateway: already running\n")
		}
	default:
		if err := gwSvc.Start(ctx); err != nil {
			return fmt.Errorf("start gateway: %w", err)
		}
		fmt.Printf("✓ gateway: started on %s\n", cfg.Gateway.ListenAddr())
	}

	// 6. Agent config files.
	gwURL := cfg.Gateway.BaseURL()
	if !*skipAgents {
		updated, skipped, err := configureAgents(gwURL, cfg.Gateway.Token, selected)
		if err != nil {
			return fmt.Errorf("configure agents: %w", err)
		}
		for _, u := range updated {
			fmt.Printf("✓ %s\n", u)
		}
		for _, s := range skipped {
			fmt.Printf("- %s\n", s)
		}
	}

	fmt.Println()
	fmt.Println("Ready. Try: silphium chat")
	fmt.Printf("Dashboard: %s/ui\n", strings.TrimRight(gwURL, "/"))
	if !remoteGateway && service.IsWildcardHost(cfg.Gateway.Host) {
		switch {
		case cfg.Gateway.AuthRequired() && cfg.Gateway.Token == "":
			fmt.Printf("Remote access: gateway listening on %s with auth required; other machines run "+
				"`silphium setup --gateway http://<this-machine-ip>:%d` and approve the device_code login in a browser "+
				"(token is issued automatically)\n",
				cfg.Gateway.ListenAddr(), cfg.Gateway.Port)
		case cfg.Gateway.Token != "":
			fmt.Printf("Remote access: gateway listening on %s with token auth; other machines can run "+
				"`silphium setup --gateway http://<this-machine-ip>:%d` (device_code login) or pass --gateway-token <token>\n",
				cfg.Gateway.ListenAddr(), cfg.Gateway.Port)
		default:
			fmt.Printf("Remote access: gateway listening on %s WITHOUT auth; other machines can run "+
				"`silphium setup --gateway http://<this-machine-ip>:%d` (set --gateway-auth device to require device_code login, "+
				"or --gateway-token to require a shared token)\n",
				cfg.Gateway.ListenAddr(), cfg.Gateway.Port)
		}
	}
	return nil
}

// setupGatewayChange reports how setup's gateway flags changed the config.
type setupGatewayChange struct {
	hostChanged   bool
	urlChanged    bool
	tokenChanged  bool
	authChanged   bool
	remoteGateway bool
}

// applySetupGatewayFlags applies --gateway-host / --gateway / --gateway-token
// / --gateway-auth to cfg. A local --gateway URL clears the shared gateway
// setting, so the machine falls back to its own gateway. A shared gateway
// skips local gateway startup unless --gateway-host was given explicitly (the
// machine is serving that gateway).
func applySetupGatewayFlags(cfg *service.Config, newGatewayHost, newGatewayURL, newGatewayToken, newGatewayAuth string, tokenSet, authSet bool) setupGatewayChange {
	change := setupGatewayChange{}
	if newGatewayHost != "" && cfg.Gateway.Host != newGatewayHost {
		cfg.Gateway.Host = newGatewayHost
		change.hostChanged = true
	}
	if newGatewayURL != "" {
		if isLocalGatewayURL(newGatewayURL, cfg) {
			if cfg.Gateway.URL != "" {
				cfg.Gateway.URL = ""
				change.urlChanged = true
			}
		} else if cfg.Gateway.URL != newGatewayURL {
			cfg.Gateway.URL = newGatewayURL
			change.urlChanged = true
		}
	}
	if tokenSet && cfg.Gateway.Token != newGatewayToken {
		cfg.Gateway.Token = newGatewayToken
		change.tokenChanged = true
	}
	if authSet && cfg.Gateway.Auth != newGatewayAuth {
		cfg.Gateway.Auth = newGatewayAuth
		change.authChanged = true
	}
	change.remoteGateway = cfg.Gateway.URL != "" && newGatewayHost == ""
	return change
}

// normalizeGatewayAuth maps --gateway-auth values to the stored form:
// "device" enables device_code login auth, "none" (or empty) disables it.
func normalizeGatewayAuth(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "none", "off":
		return "", nil
	case "device", "device_code", "device-code":
		return "device", nil
	default:
		return "", fmt.Errorf("--gateway-auth 只支持 device 或 none，收到 %q", raw)
	}
}

// validateGatewayToken checks that token is a usable shared secret: long
// enough not to be guessed, and restricted to characters that are safe in
// shells, JSON and TOML without escaping.
func validateGatewayToken(token string) error {
	if len(token) < 8 {
		return fmt.Errorf("--gateway-token 至少需要 8 个字符")
	}
	if len(token) > 256 {
		return fmt.Errorf("--gateway-token 过长（最多 256 个字符）")
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		switch {
		case isAlnum:
		case strings.ContainsRune("-._~+/=:@", rune(c)):
		default:
			return fmt.Errorf("--gateway-token 只能包含字母、数字和 -._~+/=:@（发现非法字符）")
		}
	}
	return nil
}

// validateGatewayHost checks that host is a bare IP address or DNS hostname,
// not something that would produce an unbindable or surprising listen address.
func validateGatewayHost(host string) error {
	if host == "" {
		return fmt.Errorf("--gateway-host 不能为空")
	}
	bare := strings.Trim(host, "[]")
	if net.ParseIP(bare) != nil {
		return nil
	}
	if len(bare) > 253 {
		return fmt.Errorf("--gateway-host 主机名过长: %q", host)
	}
	// A DNS hostname: dot-separated labels of letters, digits, hyphen and
	// underscore, not starting or ending with a hyphen.
	for _, label := range strings.Split(bare, ".") {
		if label == "" || len(label) > 63 {
			return fmt.Errorf("--gateway-host 不是合法的 IP 或主机名: %q", host)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("--gateway-host 不是合法的 IP 或主机名: %q", host)
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			isAlnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
			if !isAlnum && c != '-' && c != '_' {
				return fmt.Errorf("--gateway-host 不是合法的 IP 或主机名: %q", host)
			}
		}
	}
	return nil
}

// normalizeGatewayURL turns a user-supplied gateway address into an http(s)
// base URL without a trailing slash. A bare host:port defaults to http.
func normalizeGatewayURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("无效的 --gateway 地址 %q: %w", raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("--gateway 只支持 http/https 地址，收到 %q", raw)
	}
	if u.Host == "" {
		return "", fmt.Errorf("--gateway 缺少主机名: %q", raw)
	}
	// Credentials in a shared config file are a leak with no upside: the model
	// API key is configured separately, and client auth can come from the
	// environment.
	if u.User != nil {
		return "", fmt.Errorf("--gateway 地址不要包含用户名/密码: %q", raw)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("--gateway 地址不要包含查询参数或片段: %q", raw)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return strings.TrimRight(u.String(), "/"), nil
}

// isLocalGatewayURL reports whether raw points at this machine's gateway
// (same host and port as the configured listener).
func isLocalGatewayURL(raw string, cfg *service.Config) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		host = "127.0.0.1"
	}
	wantHost := strings.Trim(service.ConnectHost(cfg.Gateway.Host), "[]")
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return strings.EqualFold(strings.Trim(host, "[]"), wantHost) &&
		port == strconv.Itoa(cfg.Gateway.Port)
}

// configureAgents points the selected agents that exist on this machine at the
// gateway. It rewrites only the base URL field in each agent's own config file
// and leaves every other setting untouched. An agent whose config file is
// missing is reported as skipped, not created from scratch.
// When token is non-empty the agent is also configured to present it to the
// gateway (Claude ANTHROPIC_AUTH_TOKEN, Codex experimental_bearer_token,
// opencode/Qoder apiKey).
func configureAgents(gwURL, token string, agents []string) (updated, skipped []string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil, err
	}

	for _, agent := range agents {
		switch agent {
		case "claude":
			u, s, err := configureClaude(home, gwURL, token)
			if err != nil {
				return nil, nil, err
			}
			if u != "" {
				updated = append(updated, u)
			} else {
				skipped = append(skipped, s)
			}
		case "codex":
			u, s, err := configureCodex(home, gwURL, token)
			if err != nil {
				return nil, nil, err
			}
			if u != "" {
				updated = append(updated, u)
			} else {
				skipped = append(skipped, s)
			}
		case "opencode":
			u, s, err := configureOpencode(home, gwURL, token)
			if err != nil {
				return nil, nil, err
			}
			if u != "" {
				updated = append(updated, u)
			} else {
				skipped = append(skipped, s)
			}
		case "qodercn":
			u, s, err := configureQodercn(home, gwURL, token)
			if err != nil {
				return nil, nil, err
			}
			if u != "" {
				updated = append(updated, u)
			} else {
				skipped = append(skipped, s)
			}
		default:
			return nil, nil, fmt.Errorf("未知 agent %q", agent)
		}
	}
	return updated, skipped, nil
}

// configureClaude sets env.ANTHROPIC_BASE_URL (and, when a gateway token is
// configured, env.ANTHROPIC_AUTH_TOKEN) in ~/.claude/settings.json.
// It returns an updated message, a skipped message, or an error; never both.
func configureClaude(home, gwURL, token string) (updated, skipped string, err error) {
	claudePath := filepath.Join(home, ".claude", "settings.json")
	if _, statErr := os.Stat(claudePath); statErr != nil {
		return "", "Claude Code: no ~/.claude/settings.json", nil
	}
	data, err := os.ReadFile(claudePath)
	if err != nil {
		return "", "", err
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", "", fmt.Errorf("parse %s: %w", claudePath, err)
	}
	env, _ := doc["env"].(map[string]interface{})
	if env == nil {
		env = map[string]interface{}{}
		doc["env"] = env
	}
	env["ANTHROPIC_BASE_URL"] = gwURL
	if token != "" {
		env["ANTHROPIC_AUTH_TOKEN"] = token
	}
	if err := writeJSON(claudePath, doc); err != nil {
		return "", "", err
	}
	return "Claude Code: ANTHROPIC_BASE_URL -> " + gwURL, "", nil
}

// configureCodex rewrites [model_providers.<current>].base_url (and, when a
// gateway token is configured, experimental_bearer_token) in
// ~/.codex/config.toml. It returns an updated message, a skipped message, or an
// error; never both.
func configureCodex(home, gwURL, token string) (updated, skipped string, err error) {
	codexPath := filepath.Join(home, ".codex", "config.toml")
	data, readErr := os.ReadFile(codexPath)
	if readErr != nil {
		return "", "Codex: no ~/.codex/config.toml", nil
	}
	text := string(data)
	newText, changed := pointCodexProviderAt(text, gwURL+"/v1")
	if !changed {
		return "", "Codex: no matching provider base_url found", nil
	}
	if token != "" {
		newText = setCodexProviderField(newText, "experimental_bearer_token", token)
	}
	if writeErr := os.WriteFile(codexPath, []byte(newText), 0600); writeErr != nil {
		return "", "", writeErr
	}
	return "Codex: active model provider base_url -> " + gwURL + "/v1", "", nil
}

// configureOpencode rewrites the active provider's baseURL in
// ~/.config/opencode/opencode.json (or $XDG_CONFIG_HOME/opencode/opencode.json).
// It supports both config shapes seen in the wild:
//
//	v2: {"providers": {"<name>": {"settings": {"baseURL": ...}}}, "model": "<name>/<model>"}
//	v1: {"provider":  {"<name>": {"options":  {"baseURL": ...}}}, "model": "<name>/<model>"}
//
// The active provider is the prefix of "model"; other providers and settings
// are left untouched. It returns an updated message, a skipped message, or an
// error; never both.
func configureOpencode(home, gwURL, token string) (updated, skipped string, err error) {
	configDir := filepath.Join(home, ".config", "opencode")
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		configDir = filepath.Join(xdg, "opencode")
	}
	path := filepath.Join(configDir, "opencode.json")
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		return "", "opencode: no " + path, nil
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", "", fmt.Errorf("parse %s: %w", path, err)
	}

	provider := ""
	if m, ok := doc["model"].(string); ok {
		if i := strings.Index(m, "/"); i > 0 {
			provider = m[:i]
		}
	}
	if provider == "" {
		return "", "opencode: no model '<provider>/<model>' to locate the active provider", nil
	}

	containerKey, optionsKey := "providers", "settings"
	if _, ok := doc[containerKey]; !ok {
		if _, ok := doc["provider"]; ok {
			containerKey, optionsKey = "provider", "options"
		}
	}
	container, _ := doc[containerKey].(map[string]interface{})
	if container == nil {
		return "", "opencode: no " + containerKey + " section", nil
	}
	prov, _ := container[provider].(map[string]interface{})
	if prov == nil {
		return "", fmt.Sprintf("opencode: provider %q not found in %s", provider, containerKey), nil
	}
	opts, _ := prov[optionsKey].(map[string]interface{})
	if opts == nil {
		opts = map[string]interface{}{}
		prov[optionsKey] = opts
	}
	newBaseURL := strings.TrimRight(gwURL, "/") + "/v1"
	opts["baseURL"] = newBaseURL
	if token != "" {
		opts["apiKey"] = token
	}
	if err := writeJSON(path, doc); err != nil {
		return "", "", err
	}
	return fmt.Sprintf("opencode: provider %s baseURL -> %s", provider, newBaseURL), "", nil
}

// Qoder CN defaults for the custom provider silphium setup creates when the
// user has no providers configured yet.
const (
	qodercnProviderID   = "xylem"
	qodercnDefaultModel = "xylem-auto-1.1"
	qodercnAPIKey       = "sk-silphium"
)

// configureQodercn points Qoder CN CLI's active custom provider at the
// gateway in settings.json ($QODER_CONFIG_DIR/settings.json, default
// ~/.qoder-cn). The active provider is the prefix of model.name
// ("<provider>/<model>"); when model.name is absent and exactly one provider
// is configured, that provider is used. When no provider is configured yet,
// a local OpenAI-compatible provider is created and selected, because the
// CLI validates that providers exist before accepting custom models. Other
// providers, provider fields, and unrelated settings are left untouched.
func configureQodercn(home, gwURL, token string) (updated, skipped string, err error) {
	configDir := os.Getenv("QODER_CONFIG_DIR")
	if configDir == "" {
		configDir = filepath.Join(home, ".qoder-cn")
	}
	path := filepath.Join(configDir, "settings.json")
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		return "", "Qoder CN: no " + path, nil
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", "", fmt.Errorf("parse %s: %w", path, err)
	}
	if doc == nil {
		doc = map[string]interface{}{}
	}
	newBaseURL := strings.TrimRight(gwURL, "/") + "/v1"
	providers, _ := doc["providers"].(map[string]interface{})
	if providers == nil {
		providers = map[string]interface{}{}
	}

	provider := ""
	if model, ok := doc["model"].(map[string]interface{}); ok {
		if name, ok := model["name"].(string); ok {
			if i := strings.Index(name, "/"); i > 0 {
				provider = name[:i]
			}
		}
	}
	if provider == "" && len(providers) == 1 {
		for name := range providers {
			provider = name
		}
	}

	if provider != "" {
		prov, _ := providers[provider].(map[string]interface{})
		if prov == nil {
			return "", fmt.Sprintf("Qoder CN: provider %q not found in providers", provider), nil
		}
		prov["baseUrl"] = newBaseURL
		if token != "" {
			prov["apiKey"] = token
		}
		doc["providers"] = providers
		if err := writeJSON(path, doc); err != nil {
			return "", "", err
		}
		return fmt.Sprintf("Qoder CN: provider %s baseUrl -> %s", provider, newBaseURL), "", nil
	}

	if len(providers) > 1 {
		return "", "Qoder CN: no model.name '<provider>/<model>' to locate the active provider", nil
	}

	modelID := strings.TrimSpace(os.Getenv("SILPHIUM_MODEL"))
	if modelID == "" {
		modelID = qodercnDefaultModel
	}
	apiKey := qodercnAPIKey
	if token != "" {
		apiKey = token
	}
	providers[qodercnProviderID] = map[string]interface{}{
		"type":        "openai-compatible",
		"protocol":    "openai",
		"authType":    "bearer",
		"baseUrl":     newBaseURL,
		"apiKey":      apiKey,
		"displayName": "Xylem",
		"model":       modelID,
		"models": []interface{}{
			map[string]interface{}{
				"model":       modelID,
				"displayName": modelID,
			},
		},
	}
	doc["providers"] = providers

	model, _ := doc["model"].(map[string]interface{})
	if model == nil {
		model = map[string]interface{}{}
		doc["model"] = model
	}
	model["name"] = qodercnProviderID + "/" + modelID

	security, _ := doc["security"].(map[string]interface{})
	if security == nil {
		security = map[string]interface{}{}
		doc["security"] = security
	}
	auth, _ := security["auth"].(map[string]interface{})
	if auth == nil {
		auth = map[string]interface{}{}
		security["auth"] = auth
	}
	if existing, _ := auth["selectedType"].(string); existing == "" || strings.HasPrefix(existing, "qoder") {
		auth["selectedType"] = "openai"
	}

	if err := writeJSON(path, doc); err != nil {
		return "", "", err
	}
	return fmt.Sprintf("Qoder CN: created provider %s -> %s (model %s)", qodercnProviderID, newBaseURL, modelID), "", nil
}

// writeJSON writes JSON with a stable 2-space indent and preserves file mode.
func writeJSON(path string, doc interface{}) error {
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0600)
}

// pointCodexProviderAt rewrites the base_url of the provider named by
// `model_provider` in a Codex config.toml. It returns the new text and whether
// anything changed. The edit is line-based to keep the rest of the file
// (comments, ordering) intact.
func pointCodexProviderAt(text, newBaseURL string) (string, bool) {
	// Find model_provider = 'xylem'
	provider := ""
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "model_provider") && strings.Contains(t, "=") {
			provider = strings.Trim(strings.TrimSpace(strings.SplitN(t, "=", 2)[1]), `'"`)
			break
		}
	}
	if provider == "" {
		return text, false
	}

	wantHeader := "[model_providers." + provider + "]"
	inSection := false
	lines := strings.Split(text, "\n")
	changed := false
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			inSection = t == wantHeader
			continue
		}
		if inSection && strings.HasPrefix(strings.TrimSpace(line), "base_url") && strings.Contains(line, "=") {
			indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
			lines[i] = fmt.Sprintf("%sbase_url = '%s'", indent, newBaseURL)
			changed = true
			break
		}
	}
	if !changed {
		return text, false
	}
	return strings.Join(lines, "\n"), true
}

// setCodexProviderField sets key = '<value>' inside the active
// [model_providers.<provider>] section, replacing an existing key or inserting
// it right after base_url. The caller must have validated value so it contains
// no single quote or newline.
func setCodexProviderField(text, key, value string) string {
	provider := ""
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "model_provider") && strings.Contains(t, "=") {
			provider = strings.Trim(strings.TrimSpace(strings.SplitN(t, "=", 2)[1]), `'"`)
			break
		}
	}
	if provider == "" {
		return text
	}
	wantHeader := "[model_providers." + provider + "]"
	lines := strings.Split(text, "\n")
	inSection := false
	sectionStart, sectionEnd, baseURLIdx := -1, len(lines), -1
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			if inSection {
				sectionEnd = i
				break
			}
			if t == wantHeader {
				inSection = true
				sectionStart = i
			}
			continue
		}
		if !inSection {
			continue
		}
		if strings.HasPrefix(t, "base_url") && strings.Contains(line, "=") {
			baseURLIdx = i
		}
		if strings.HasPrefix(t, key) && strings.Contains(line, "=") {
			indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
			lines[i] = fmt.Sprintf("%s%s = '%s'", indent, key, value)
			return strings.Join(lines, "\n")
		}
	}
	if sectionStart < 0 {
		return text
	}
	indent := ""
	if baseURLIdx >= 0 {
		indent = lines[baseURLIdx][:len(lines[baseURLIdx])-len(strings.TrimLeft(lines[baseURLIdx], " \t"))]
	}
	newLine := fmt.Sprintf("%s%s = '%s'", indent, key, value)
	insertAt := sectionEnd
	if baseURLIdx >= 0 {
		insertAt = baseURLIdx + 1
	}
	lines = append(lines, "")
	copy(lines[insertAt+1:], lines[insertAt:])
	lines[insertAt] = newLine
	return strings.Join(lines, "\n")
}
