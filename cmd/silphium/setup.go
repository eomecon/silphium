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
	"sort"
	"strconv"
	"strings"

	"github.com/eomecon/silphium/internal/service"
	"github.com/eomecon/silphium/internal/store"
)

// supportedAgents are the agents `silphium setup` can point at the gateway, in
// the order they are configured by default.
var supportedAgents = []string{"claude", "codex", "opencode", "qodercn", "hermes", "dsh", "omp"}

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
		if name == "hermes-agent" {
			name = "hermes"
		}
		if name == "oh-my-pi" {
			name = "omp"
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
//  2. install surreal if it is missing (local gateway mode only)
//  3. start DB (if not already running; local gateway mode only)
//  4. apply schema (embedded migrations; local gateway mode only)
//  5. start Gateway (which also ensures DB; skipped for a shared gateway)
//  6. point Claude Code, Codex, opencode, Qoder CN, Hermes, dsh and omp config files at the Gateway
//
// When the machine is configured to use a shared/remote gateway (gateway.url),
// steps 2-4 are skipped: the remote gateway owns its database and schema, so
// this machine never downloads SurrealDB or starts a local DB or gateway.
// It is idempotent: every step checks the current state first.
func runSetup(args []string) error {
	fs := newFlagSet("setup")
	skipAgents := fs.Bool("no-agents", false, "skip updating Claude Code / Codex / opencode / Qoder CN / Hermes / dsh / omp config files")
	var agents agentFlag
	fs.Var(&agents, "agent", "only configure these agents: claude, codex, opencode, qodercn, hermes, dsh, omp (repeatable or comma-separated)")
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

	// A shared (remote) gateway is used as-is: the remote host owns the DB and
	// schema, so this machine needs neither SurrealDB nor a local database.
	remoteGateway := gatewayChange.remoteGateway
	ctx := context.Background()
	if remoteGateway {
		fmt.Printf("✓ remote gateway: %s (local SurrealDB, DB and schema skipped)\n", cfg.Gateway.URL)
	} else {
		// 2. surreal binary.
		if _, err := service.EnsureSurrealBin(func(format string, args ...any) {
			fmt.Printf("  "+format+"\n", args...)
		}); err != nil {
			return fmt.Errorf("surreal: %w", err)
		}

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
	}

	// 5. Gateway service. A shared (remote) gateway is used as-is; only a local
	// gateway is started and managed here.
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

	if !remoteGateway && len(cfg.Gateway.Providers) == 0 {
		fmt.Println()
		fmt.Println("Models: no gateway provider configured yet.")
		fmt.Println("  Configure: silphium gateway providers set <name> --base-url <url> --api-key <key> --models <model>")
		fmt.Println("  Apply:     silphium gateway reload")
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
// opencode/Qoder apiKey, Hermes key_env/api_key with ~/.hermes/.env, dsh
// apiKeyEnv with ~/.dsh/.credentials.yaml, omp apiKey in ~/.omp/agent/models.yml).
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
		case "hermes":
			u, s, err := configureHermes(home, gwURL, token)
			if err != nil {
				return nil, nil, err
			}
			if u != "" {
				updated = append(updated, u)
			} else {
				skipped = append(skipped, s)
			}
		case "dsh":
			u, s, err := configureDsh(home, gwURL, token)
			if err != nil {
				return nil, nil, err
			}
			if u != "" {
				updated = append(updated, u)
			} else {
				skipped = append(skipped, s)
			}
		case "omp":
			u, s, err := configureOmp(home, gwURL, token)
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

// configureClaude sets env.ANTHROPIC_BASE_URL, env.ANTHROPIC_AUTH_TOKEN (when a
// gateway token is configured), and the model env vars in
// ~/.claude/settings.json. Model env vars point at the gateway virtual model
// (or SILPHIUM_MODEL override) so changing the upstream model needs no Claude
// Code changes. It returns an updated message, a skipped message, or an error;
// never both.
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
	model := setupModelName()
	env["ANTHROPIC_MODEL"] = model
	env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = model
	env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = model
	env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = model
	for _, key := range []string{"ANTHROPIC_CUSTOM_MODEL_OPTION", "ANTHROPIC_SMALL_FAST_MODEL"} {
		if _, ok := env[key]; ok {
			env[key] = model
		}
	}
	if err := writeJSON(claudePath, doc); err != nil {
		return "", "", err
	}
	return "Claude Code: ANTHROPIC_BASE_URL -> " + gwURL, "", nil
}

// configureCodex sets the top-level model to the gateway virtual model (or
// SILPHIUM_MODEL override) and rewrites [model_providers.<current>].base_url
// (and, when a gateway token is configured, experimental_bearer_token) in
// ~/.codex/config.toml. It returns an updated message, a skipped message, or
// an error; never both.
func configureCodex(home, gwURL, token string) (updated, skipped string, err error) {
	codexPath := filepath.Join(home, ".codex", "config.toml")
	data, readErr := os.ReadFile(codexPath)
	if readErr != nil {
		return "", "Codex: no ~/.codex/config.toml", nil
	}
	text := string(data)
	newText := setCodexModel(text, setupModelName())
	newText, changed := pointCodexProviderAt(newText, gwURL+"/v1")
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

// configureOpencode rewrites the active provider's baseURL and model in
// ~/.config/opencode/opencode.json or opencode.jsonc (or under
// $XDG_CONFIG_HOME/opencode). It supports both config shapes seen in the wild:
//
//	v2: {"providers": {"<name>": {"settings": {"baseURL": ...}}}, "model": "<name>/<model>"}
//	v1: {"provider":  {"<name>": {"options":  {"baseURL": ...}}}, "model": "<name>/<model>"}
//
// The active provider is the prefix of "model"; the model is pointed at the
// gateway virtual model (or SILPHIUM_MODEL override) and registered in the
// provider's models. Other providers and settings are left untouched. It
// returns an updated message, a skipped message, or an error; never both.
func configureOpencode(home, gwURL, token string) (updated, skipped string, err error) {
	configDir := filepath.Join(home, ".config", "opencode")
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		configDir = filepath.Join(xdg, "opencode")
	}
	path := filepath.Join(configDir, "opencode.json")
	if _, statErr := os.Stat(path); statErr != nil {
		alt := filepath.Join(configDir, "opencode.jsonc")
		if _, altErr := os.Stat(alt); altErr == nil {
			path = alt
		}
	}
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
	model := setupModelName()
	doc["model"] = provider + "/" + model
	ensureOpencodeProviderModel(prov, model)
	if err := writeJSON(path, doc); err != nil {
		return "", "", err
	}
	return fmt.Sprintf("opencode: provider %s baseURL -> %s (model %s)", provider, newBaseURL, model), "", nil
}

func ensureOpencodeProviderModel(prov map[string]interface{}, model string) {
	models, _ := prov["models"].(map[string]interface{})
	if models == nil {
		models = map[string]interface{}{}
		prov["models"] = models
	}
	if _, ok := models[model]; !ok {
		models[model] = map[string]interface{}{"name": model}
	}
}

// Qoder CN defaults for the custom provider silphium setup creates when the
// user has no providers configured yet.
const (
	qodercnProviderID = "silphium"
	qodercnAPIKey     = "sk-silphium"
)

// setupModelName returns the model id written into agent configs: the gateway
// virtual model, which the gateway maps to gateway.default_model, unless
// SILPHIUM_MODEL overrides it.
func setupModelName() string {
	if model := strings.TrimSpace(os.Getenv("SILPHIUM_MODEL")); model != "" {
		return model
	}
	return service.GatewayVirtualModel
}

func setQodercnProviderModels(doc, prov map[string]interface{}, provider string, modelIDs []string, selected string) {
	displayNames := map[string]string{}
	if existing, ok := prov["models"].([]interface{}); ok {
		for _, raw := range existing {
			entry, _ := raw.(map[string]interface{})
			id, _ := entry["model"].(string)
			name, _ := entry["displayName"].(string)
			if id != "" && name != "" {
				displayNames[id] = name
			}
		}
	}
	entries := make([]interface{}, 0, len(modelIDs))
	for _, id := range modelIDs {
		displayName := displayNames[id]
		if displayName == "" {
			displayName = id
		}
		entries = append(entries, map[string]interface{}{
			"model":       id,
			"displayName": displayName,
		})
	}
	model, _ := doc["model"].(map[string]interface{})
	if model == nil {
		model = map[string]interface{}{}
		doc["model"] = model
	}
	model["name"] = provider + "/" + selected
	prov["model"] = selected
	prov["models"] = entries
}

// configureQodercn points Qoder CN CLI's active custom provider at the
// gateway in settings.json ($QODER_CONFIG_DIR/settings.json, default
// ~/.qoder-cn). The active provider is the prefix of model.name
// ("<provider>/<model>"); when model.name is absent and exactly one provider
// is configured, that provider is used. Qoder CN is configured with the
// gateway's virtual model id ("silphium"), which the gateway maps to
// gateway.default_model, so changing the upstream model does not require
// updating Qoder CN. SILPHIUM_MODEL overrides the configured model id. When no
// provider is configured yet, a local OpenAI-compatible provider is created
// and selected, because the CLI validates that providers exist before
// accepting custom models. Other providers, provider fields, and unrelated
// settings are left untouched.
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
	if provider == "" && len(providers) > 1 {
		return "", "Qoder CN: no model.name '<provider>/<model>' to locate the active provider", nil
	}
	if provider != "" {
		if prov, _ := providers[provider].(map[string]interface{}); prov == nil {
			return "", fmt.Sprintf("Qoder CN: provider %q not found in providers", provider), nil
		}
	}

	modelID := strings.TrimSpace(os.Getenv("SILPHIUM_MODEL"))
	if modelID == "" {
		modelID = service.GatewayVirtualModel
	}
	modelIDs := []string{modelID}

	if provider != "" {
		prov, _ := providers[provider].(map[string]interface{})
		prov["baseUrl"] = newBaseURL
		if token != "" {
			prov["apiKey"] = token
		}
		setQodercnProviderModels(doc, prov, provider, modelIDs, modelID)
		doc["providers"] = providers
		if err := writeJSON(path, doc); err != nil {
			return "", "", err
		}
		return fmt.Sprintf("Qoder CN: provider %s baseUrl -> %s (model %s)", provider, newBaseURL, modelID), "", nil
	}

	apiKey := qodercnAPIKey
	if token != "" {
		apiKey = token
	}
	prov := map[string]interface{}{
		"type":        "openai-compatible",
		"protocol":    "openai",
		"authType":    "bearer",
		"baseUrl":     newBaseURL,
		"apiKey":      apiKey,
		"displayName": "Silphium",
	}
	providers[qodercnProviderID] = prov
	setQodercnProviderModels(doc, prov, qodercnProviderID, modelIDs, modelID)
	doc["providers"] = providers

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

const hermesTokenEnv = "SILPHIUM_GATEWAY_KEY"

// configureHermes points Hermes Agent's active model provider at the gateway
// in <hermes_home>/config.yaml ($HERMES_HOME, default ~/.hermes). When
// model.provider names a custom provider entry under providers:, that entry is
// updated; otherwise model's base_url is updated and auto/empty provider is
// switched to custom. When token is non-empty it is written to the referenced
// key_env/api_key env var in <hermes_home>/.env, or model.api_key/key_env is
// added. Comments and unrelated sections are left untouched.
func configureHermes(home, gwURL, token string) (updated, skipped string, err error) {
	hermesDir := filepath.Join(home, ".hermes")
	if h := strings.TrimSpace(os.Getenv("HERMES_HOME")); h != "" {
		hermesDir = h
	}
	path := filepath.Join(hermesDir, "config.yaml")
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		return "", "Hermes: no " + path, nil
	}
	newBaseURL := strings.TrimRight(gwURL, "/") + "/v1"
	e := &yamlEditor{lines: strings.Split(string(data), "\n")}
	mStart, mEnd, mIndent, hasModel := e.section("model")
	if !hasModel {
		return "", "Hermes: no model section in " + path, nil
	}
	provider := strings.TrimSpace(e.fieldValue(mStart, mEnd, mIndent, "provider"))
	envVars := map[string]bool{}

	if provider != "" {
		if pStart, pEnd, pIndent, hasProviders := e.section("providers"); hasProviders {
			if cStart, cEnd, cIndent, named := e.child(pStart, pEnd, pIndent, provider); named {
				if !e.replaceFields(cStart, cEnd, cIndent, []string{"api", "base_url", "url", "baseUrl", "baseURL"}, newBaseURL) {
					e.insertField(cStart, cIndent, "api", newBaseURL)
				}
				if ms, me, mi, ok := e.section("model"); ok {
					e.replaceFields(ms, me, mi, []string{"base_url", "baseUrl"}, newBaseURL)
				}
				if token != "" {
					if ms, me, mi, ok := e.section("model"); ok {
						updateHermesCredentials(e, ms, me, mi, token, envVars, "")
					}
					if ps, pe, pi, ok := e.section("providers"); ok {
						if cs, ce, ci, ok := e.child(ps, pe, pi, provider); ok {
							updateHermesCredentials(e, cs, ce, ci, token, envVars, "key_env")
						}
					}
				}
				setHermesModelDefault(e, setupModelName())
				if err := os.WriteFile(path, []byte(strings.Join(e.lines, "\n")), 0600); err != nil {
					return "", "", err
				}
				if err := writeHermesEnv(hermesDir, envVars, token); err != nil {
					return "", "", err
				}
				return fmt.Sprintf("Hermes: provider %s base_url -> %s (model %s)", provider, newBaseURL, setupModelName()), "", nil
			}
		}
	}

	switch strings.ToLower(provider) {
	case "", "auto":
		if !e.replaceFields(mStart, mEnd, mIndent, []string{"provider"}, "custom") {
			e.insertField(mStart, mIndent, "provider", "custom")
		}
	case "custom", "ollama", "vllm", "llamacpp":
		// Hermes treats these aliases as the custom OpenAI-compatible provider.
	default:
		return "", fmt.Sprintf("Hermes: model provider %q has no matching providers entry", provider), nil
	}

	mStart, mEnd, mIndent, hasModel = e.section("model")
	if !hasModel {
		return "", "Hermes: no model section in " + path, nil
	}
	if !e.replaceFields(mStart, mEnd, mIndent, []string{"base_url", "baseUrl", "api_base"}, newBaseURL) {
		e.insertField(mStart, mIndent, "base_url", newBaseURL)
	}
	if token != "" {
		mStart, mEnd, mIndent, _ = e.section("model")
		updateHermesCredentials(e, mStart, mEnd, mIndent, token, envVars, "api_key")
	}
	setHermesModelDefault(e, setupModelName())
	if err := os.WriteFile(path, []byte(strings.Join(e.lines, "\n")), 0600); err != nil {
		return "", "", err
	}
	if err := writeHermesEnv(hermesDir, envVars, token); err != nil {
		return "", "", err
	}
	return "Hermes: active model provider base_url -> " + newBaseURL, "", nil
}

func setHermesModelDefault(e *yamlEditor, model string) {
	mStart, mEnd, mIndent, ok := e.section("model")
	if !ok {
		return
	}
	value := model
	if strings.ContainsAny(model, " \t:#'\"") {
		value = hermesYAMLQuote(model)
	}
	if !e.replaceFields(mStart, mEnd, mIndent, []string{"default"}, value) {
		e.insertField(mStart, mIndent, "default", value)
	}
}

func updateHermesCredentials(e *yamlEditor, start, end, fieldIndent int, token string, envVars map[string]bool, addField string) {
	envFields := e.fields(start, end, fieldIndent, "key_env", "api_key_env", "keyEnv", "apiKeyEnv")
	apiFields := e.fields(start, end, fieldIndent, "api_key", "apiKey")
	found := false
	for _, f := range envFields {
		found = true
		varName := f.value
		if !isHermesEnvName(varName) {
			varName = hermesTokenEnv
			e.lines[f.index] = strings.Repeat(" ", f.indent) + f.key + ": " + varName
		}
		envVars[varName] = true
	}
	for _, f := range apiFields {
		found = true
		if ref, ok := hermesEnvRef(f.value); ok {
			envVars[ref] = true
			continue
		}
		e.lines[f.index] = strings.Repeat(" ", f.indent) + f.key + ": " + hermesYAMLQuote(token)
	}
	if found || addField == "" {
		return
	}
	switch addField {
	case "key_env":
		e.insertField(start, fieldIndent, "key_env", hermesTokenEnv)
	case "api_key":
		e.insertField(start, fieldIndent, "api_key", "${"+hermesTokenEnv+"}")
	}
	envVars[hermesTokenEnv] = true
}

func writeHermesEnv(hermesDir string, envVars map[string]bool, token string) error {
	if len(envVars) == 0 {
		return nil
	}
	path := filepath.Join(hermesDir, ".env")
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var lines []string
	if len(raw) > 0 {
		lines = strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	}
	names := make([]string, 0, len(envVars))
	for name := range envVars {
		names = append(names, name)
	}
	sort.Strings(names)
	done := map[string]bool{}
	out := make([]string, 0, len(lines)+len(names))
	for _, line := range lines {
		if key, ok := hermesEnvLineKey(line); ok {
			if envVars[key] {
				if !done[key] {
					out = append(out, key+"="+token)
					done[key] = true
				}
				continue
			}
		}
		out = append(out, line)
	}
	for _, name := range names {
		if !done[name] {
			out = append(out, name+"="+token)
			done[name] = true
		}
	}
	return os.WriteFile(path, []byte(strings.Join(out, "\n")+"\n"), 0600)
}

func hermesEnvLineKey(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return "", false
	}
	if strings.HasPrefix(trimmed, "export ") {
		trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "export "))
	}
	eq := strings.IndexByte(trimmed, '=')
	if eq <= 0 {
		return "", false
	}
	name := strings.TrimSpace(trimmed[:eq])
	if !isHermesEnvName(name) {
		return "", false
	}
	return name, true
}

func isHermesEnvName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		letter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		digit := c >= '0' && c <= '9'
		if i == 0 {
			if !letter {
				return false
			}
		} else if !letter && !digit {
			return false
		}
	}
	return true
}

func hermesEnvRef(value string) (string, bool) {
	if !strings.HasPrefix(value, "${") || !strings.HasSuffix(value, "}") {
		return "", false
	}
	inner := strings.TrimSpace(value[2 : len(value)-1])
	if strings.HasPrefix(inner, "env:") {
		inner = strings.TrimSpace(strings.TrimPrefix(inner, "env:"))
	}
	if !isHermesEnvName(inner) {
		return "", false
	}
	return inner, true
}

func hermesYAMLQuote(v string) string {
	return "'" + strings.ReplaceAll(v, "'", "''") + "'"
}

type yamlField struct {
	index  int
	indent int
	key    string
	value  string
}

type yamlEditor struct {
	lines []string
}

func (e *yamlEditor) section(name string) (start, end, fieldIndent int, ok bool) {
	for i, line := range e.lines {
		indent, key, _, okLine := yamlParseLine(line)
		if !okLine || indent != 0 || key != name {
			continue
		}
		end = len(e.lines)
		for j := i + 1; j < len(e.lines); j++ {
			ind, _, _, okNext := yamlParseLine(e.lines[j])
			if okNext && ind == 0 {
				end = j
				break
			}
		}
		return i, end, yamlBlockIndent(e.lines, i, end, 2), true
	}
	return 0, 0, 0, false
}

func (e *yamlEditor) child(parentStart, parentEnd, childIndent int, name string) (start, end, fieldIndent int, ok bool) {
	for i := parentStart + 1; i < parentEnd; i++ {
		indent, key, _, okLine := yamlParseLine(e.lines[i])
		if !okLine || indent != childIndent || !strings.EqualFold(key, name) {
			continue
		}
		end = parentEnd
		for j := i + 1; j < parentEnd; j++ {
			ind, _, _, okNext := yamlParseLine(e.lines[j])
			if okNext && ind <= childIndent {
				end = j
				break
			}
		}
		return i, end, yamlBlockIndent(e.lines, i, end, childIndent+2), true
	}
	return 0, 0, 0, false
}

func yamlBlockIndent(lines []string, start, end, fallback int) int {
	for j := start + 1; j < end; j++ {
		ind, _, _, ok := yamlParseLine(lines[j])
		if ok {
			return ind
		}
	}
	return fallback
}

func (e *yamlEditor) fieldValue(start, end, fieldIndent int, names ...string) string {
	fields := e.fields(start, end, fieldIndent, names...)
	if len(fields) == 0 {
		return ""
	}
	return fields[0].value
}

func (e *yamlEditor) fields(start, end, fieldIndent int, names ...string) []yamlField {
	var out []yamlField
	for i := start + 1; i < end; i++ {
		ind, key, value, ok := yamlParseLine(e.lines[i])
		if !ok || ind != fieldIndent || !yamlNameIn(key, names) {
			continue
		}
		out = append(out, yamlField{index: i, indent: ind, key: key, value: value})
	}
	return out
}

func (e *yamlEditor) replaceFields(start, end, fieldIndent int, names []string, value string) bool {
	changed := false
	for i := start + 1; i < end; i++ {
		ind, key, _, ok := yamlParseLine(e.lines[i])
		if !ok || ind != fieldIndent || !yamlNameIn(key, names) {
			continue
		}
		e.lines[i] = strings.Repeat(" ", ind) + key + ": " + value
		changed = true
	}
	return changed
}

func (e *yamlEditor) insertField(start, fieldIndent int, key, value string) {
	line := strings.Repeat(" ", fieldIndent) + key + ": " + value
	i := start + 1
	e.lines = append(e.lines[:i], append([]string{line}, e.lines[i:]...)...)
}

func yamlNameIn(key string, names []string) bool {
	for _, name := range names {
		if key == name {
			return true
		}
	}
	return false
}

func yamlParseLine(line string) (indent int, key, value string, ok bool) {
	trimmed := strings.TrimLeft(line, " \t")
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
		return 0, "", "", false
	}
	indent = len(line) - len(trimmed)
	colon := strings.IndexByte(trimmed, ':')
	if colon <= 0 {
		return 0, "", "", false
	}
	key = strings.Trim(strings.TrimSpace(trimmed[:colon]), `"'`)
	if key == "" {
		return 0, "", "", false
	}
	value = yamlUnquote(strings.TrimSpace(yamlStripComment(trimmed[colon+1:])))
	return indent, key, value, true
}

func yamlStripComment(s string) string {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				if quote == '\'' && i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				quote = 0
				continue
			}
			if quote == '"' && c == '\\' && i+1 < len(s) {
				i++
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return strings.TrimRight(s[:i], " \t")
		}
	}
	return s
}

func yamlUnquote(v string) string {
	if len(v) < 2 || v[0] != v[len(v)-1] || (v[0] != '\'' && v[0] != '"') {
		return v
	}
	if v[0] == '\'' {
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
	}
	if unquoted, err := strconv.Unquote(v); err == nil {
		return unquoted
	}
	return v[1 : len(v)-1]
}

// writeJSON writes JSON with a stable 2-space indent and preserves file mode.
func writeJSON(path string, doc interface{}) error {
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0600)
}

// setCodexModel replaces or inserts the top-level Codex model field. The edit
// is line-based to keep comments and provider sections intact.
func setCodexModel(text, model string) string {
	quoted := "'" + model + "'"
	if strings.ContainsAny(model, "'\r\n") {
		quoted = strconv.Quote(model)
	}
	newLine := "model = " + quoted
	lines := strings.Split(text, "\n")
	insertAt := -1
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if insertAt < 0 {
			insertAt = i
		}
		if strings.HasPrefix(t, "[") {
			break
		}
		eq := strings.Index(t, "=")
		if eq < 0 || strings.TrimSpace(t[:eq]) != "model" {
			continue
		}
		indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		lines[i] = indent + newLine
		return strings.Join(lines, "\n")
	}
	if insertAt < 0 {
		insertAt = len(lines)
	}
	lines = append(lines, "")
	copy(lines[insertAt+1:], lines[insertAt:])
	lines[insertAt] = newLine
	return strings.Join(lines, "\n")
}

// pointCodexProviderAt rewrites the base_url of the provider named by
// `model_provider` in a Codex config.toml. It returns the new text and whether
// anything changed. The edit is line-based to keep the rest of the file
// (comments, ordering) intact.
func pointCodexProviderAt(text, newBaseURL string) (string, bool) {
	// Find model_provider in active configuration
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
