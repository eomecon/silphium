package main

import (
	"context"
	"fmt"
	"os"

	"github.com/eomecon/silphium/internal/service"
)

// runLogin authenticates this machine against a (usually remote) Silphium
// Gateway using the OAuth 2.0 Device Authorization Grant flow. The user opens
// the verification URL in a browser, approves the user code, and the gateway
// issues a token which is saved to ~/.silphium/config.toml and written into
// the configured agent files (unless --no-agents).
func runLogin(args []string) error {
	fs := newFlagSet("login")
	gatewayFlag := fs.String("gateway", "", "Gateway 地址（如 http://192.168.1.10:20188）；默认使用配置里的 gateway.url")
	deviceName := fs.String("name", "", "设备名称，显示在服务端 token 列表中（默认主机名）")
	noAgents := fs.Bool("no-agents", false, "只保存 token，不修改 Claude Code / Codex / opencode / Qoder CN / Hermes / dsh / omp 配置")
	var agents agentFlag
	fs.Var(&agents, "agent", "只配置这些 agent：claude、codex、opencode、qodercn、hermes、dsh、omp（可重复或逗号分隔）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *noAgents && len(agents.names) > 0 {
		return fmt.Errorf("--no-agents 与 --agent 不能同时使用")
	}

	normalizedURL := ""
	if *gatewayFlag != "" {
		norm, err := normalizeGatewayURL(*gatewayFlag)
		if err != nil {
			return err
		}
		normalizedURL = norm
	}

	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	gwURL := normalizedURL
	if gwURL == "" {
		if cfg.Gateway.URL == "" {
			return fmt.Errorf("请用 --gateway 指定 Gateway 地址（如 http://192.168.1.10:20188）")
		}
		gwURL = cfg.Gateway.URL
	}

	if *gatewayFlag != "" {
		if isLocalGatewayURL(gwURL, cfg) {
			if cfg.Gateway.URL != "" {
				cfg.Gateway.URL = ""
				fmt.Println("✓ config: gateway.url cleared (use local gateway)")
			}
		} else if cfg.Gateway.URL != gwURL {
			cfg.Gateway.URL = gwURL
			fmt.Printf("✓ config: gateway.url -> %s\n", gwURL)
		}
	}

	token, err := deviceLogin(context.Background(), gwURL, *deviceName, os.Stdout)
	if err != nil {
		return err
	}
	cfg.Gateway.Token = token
	if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	fmt.Println("✓ config: gateway.token <- device_code 登录签发（已保存）")
	fmt.Printf("✓ config: %s\n", service.ConfigPath())

	if !*noAgents {
		selected := supportedAgents
		if len(agents.names) > 0 {
			selected = agents.names
		}
		updated, skipped, err := configureAgents(gwURL, token, selected)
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
	fmt.Printf("Dashboard: %s/ui\n", gwURL)
	return nil
}
