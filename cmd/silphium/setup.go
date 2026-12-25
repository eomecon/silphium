package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *skipAgents && len(agents.names) > 0 {
		return fmt.Errorf("--no-agents 与 --agent 不能同时使用")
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

	// 5. Gateway service.
	gwSvc := service.NewGatewayService(cfg)
	if gwSvc.IsRunning() {
		fmt.Printf("✓ gateway: already running\n")
	} else {
		if err := gwSvc.Start(ctx); err != nil {
			return fmt.Errorf("start gateway: %w", err)
		}
		fmt.Printf("✓ gateway: started on port %d\n", cfg.Gateway.Port)
	}

	// 6. Agent config files.
	if !*skipAgents {
		gwURL := fmt.Sprintf("http://%s:%d", cfg.Gateway.Host, cfg.Gateway.Port)
		updated, skipped, err := configureAgents(gwURL, selected)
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
	fmt.Printf("Dashboard: http://%s:%d/ui\n", cfg.Gateway.Host, cfg.Gateway.Port)
	return nil
}

// configureAgents points the selected agents that exist on this machine at the
// gateway. It rewrites only the base URL field in each agent's own config file
// and leaves every other setting untouched. An agent whose config file is
// missing is reported as skipped, not created from scratch.
func configureAgents(gwURL string, agents []string) (updated, skipped []string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil, err
	}

	for _, agent := range agents {
		switch agent {
		case "claude":
			u, s, err := configureClaude(home, gwURL)
			if err != nil {
				return nil, nil, err
			}
			if u != "" {
				updated = append(updated, u)
			} else {
				skipped = append(skipped, s)
			}
		case "codex":
			u, s, err := configureCodex(home, gwURL)
			if err != nil {
				return nil, nil, err
			}
			if u != "" {
				updated = append(updated, u)
			} else {
				skipped = append(skipped, s)
			}
		case "opencode":
			u, s, err := configureOpencode(home, gwURL)
			if err != nil {
				return nil, nil, err
			}
			if u != "" {
				updated = append(updated, u)
			} else {
				skipped = append(skipped, s)
			}
		case "qodercn":
			u, s, err := configureQodercn(home, gwURL)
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

// configureClaude sets env.ANTHROPIC_BASE_URL in ~/.claude/settings.json.
// It returns an updated message, a skipped message, or an error; never both.
func configureClaude(home, gwURL string) (updated, skipped string, err error) {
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
	if err := writeJSON(claudePath, doc); err != nil {
		return "", "", err
	}
	return "Claude Code: ANTHROPIC_BASE_URL -> " + gwURL, "", nil
}

// configureCodex rewrites [model_providers.<current>].base_url in
// ~/.codex/config.toml. It returns an updated message, a skipped message, or an
// error; never both.
func configureCodex(home, gwURL string) (updated, skipped string, err error) {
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
func configureOpencode(home, gwURL string) (updated, skipped string, err error) {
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
func configureQodercn(home, gwURL string) (updated, skipped string, err error) {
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
	providers[qodercnProviderID] = map[string]interface{}{
		"type":        "openai-compatible",
		"protocol":    "openai",
		"authType":    "bearer",
		"baseUrl":     newBaseURL,
		"apiKey":      qodercnAPIKey,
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
