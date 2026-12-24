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

// runSetup brings a fresh machine to a working state in one command:
//
//  1. write ~/.silphium/config.toml with defaults if missing
//  2. install surreal if it is missing
//  3. start DB (if not already running)
//  4. apply schema (embedded migrations)
//  5. start Gateway (which also ensures DB)
//  6. point Claude Code and Codex config files at the Gateway
//
// It is idempotent: every step checks the current state first.
func runSetup(args []string) error {
	fs := newFlagSet("setup")
	skipAgents := fs.Bool("no-agents", false, "skip updating Claude Code / Codex config files")
	if err := fs.Parse(args); err != nil {
		return err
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
		updated, skipped, err := configureAgents(gwURL)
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

// configureAgents points the agents that exist on this machine at the gateway.
// It rewrites only the base URL field in each agent's own config file and
// leaves every other setting untouched.
func configureAgents(gwURL string) (updated, skipped []string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil, err
	}

	// Claude Code: ~/.claude/settings.json  -> env.ANTHROPIC_BASE_URL
	claudePath := filepath.Join(home, ".claude", "settings.json")
	if _, statErr := os.Stat(claudePath); statErr == nil {
		data, readErr := os.ReadFile(claudePath)
		if readErr != nil {
			return nil, nil, readErr
		}
		var doc map[string]interface{}
		if jsonErr := json.Unmarshal(data, &doc); jsonErr != nil {
			return nil, nil, fmt.Errorf("parse %s: %w", claudePath, jsonErr)
		}
		env, _ := doc["env"].(map[string]interface{})
		if env == nil {
			env = map[string]interface{}{}
			doc["env"] = env
		}
		env["ANTHROPIC_BASE_URL"] = gwURL
		if writeErr := writeJSON(claudePath, doc); writeErr != nil {
			return nil, nil, writeErr
		}
		updated = append(updated, "Claude Code: ANTHROPIC_BASE_URL -> "+gwURL)
	} else {
		skipped = append(skipped, "Claude Code: no ~/.claude/settings.json")
	}

	// Codex: ~/.codex/config.toml -> [model_providers.<current>].base_url
	codexPath := filepath.Join(home, ".codex", "config.toml")
	if data, readErr := os.ReadFile(codexPath); readErr == nil {
		text := string(data)
		newText, changed := pointCodexProviderAt(text, gwURL+"/v1")
		if changed {
			if writeErr := os.WriteFile(codexPath, []byte(newText), 0600); writeErr != nil {
				return nil, nil, writeErr
			}
			updated = append(updated, "Codex: active model provider base_url -> "+gwURL+"/v1")
		} else {
			skipped = append(skipped, "Codex: no matching provider base_url found")
		}
	} else {
		skipped = append(skipped, "Codex: no ~/.codex/config.toml")
	}

	return updated, skipped, nil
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
