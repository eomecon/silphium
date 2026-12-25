package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/eomecon/silphium/internal/service"
)

func runGatewayProviders(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: silphium gateway providers <list|set|remove>")
	}
	switch args[0] {
	case "list", "ls":
		return listGatewayProviders()
	case "set", "add":
		return setGatewayProvider(args[1:])
	case "remove", "rm", "delete":
		return removeGatewayProvider(args[1:])
	default:
		return fmt.Errorf("unknown providers command: %s (usage: silphium gateway providers <list|set|remove>)", args[0])
	}
}

func listGatewayProviders() error {
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if len(cfg.Gateway.Providers) == 0 {
		fmt.Println("no providers configured")
		return nil
	}
	for _, raw := range cfg.Gateway.Providers {
		p := raw.Normalized()
		models := "-"
		if len(p.Models) > 0 {
			models = strings.Join(p.Models, ",")
		}
		key := "not set"
		if p.APIKey != "" {
			key = "set"
		}
		fmt.Printf("%-16s %-9s %-44s models=%s key=%s\n", p.Name, p.APIType, p.BaseURL, models, key)
	}
	return nil
}

func setGatewayProvider(args []string) error {
	fs := flag.NewFlagSet("gateway providers set", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	baseURL := fs.String("base-url", "", "provider API base URL")
	apiKey := fs.String("api-key", "", "provider API key")
	apiType := fs.String("api-type", "", "openai or anthropic")
	modelsRaw := fs.String("models", "", "comma-separated model names")

	var name string
	var flagArgs []string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name = strings.TrimSpace(args[0])
		flagArgs = args[1:]
	} else {
		flagArgs = args
	}
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	if name == "" {
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: silphium gateway providers set [--base-url URL] [--api-key KEY] [--api-type openai|anthropic] [--models m1,m2] <name>")
		}
		name = strings.TrimSpace(fs.Arg(0))
	} else if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	if name == "" {
		return fmt.Errorf("provider name is required")
	}

	apiKeySet, modelsSet := false, false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "api-key":
			apiKeySet = true
		case "models":
			modelsSet = true
		}
	})

	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	idx := -1
	for i := range cfg.Gateway.Providers {
		if cfg.Gateway.Providers[i].Normalized().Name == name {
			idx = i
			break
		}
	}
	var p service.ProviderConfig
	if idx >= 0 {
		p = cfg.Gateway.Providers[idx].Normalized()
	} else {
		p = service.ProviderConfig{Name: name, APIType: "openai"}
	}
	if *baseURL != "" {
		p.BaseURL = strings.TrimSpace(*baseURL)
	}
	if apiKeySet {
		p.APIKey = strings.TrimSpace(*apiKey)
	}
	if *apiType != "" {
		p.APIType = strings.ToLower(strings.TrimSpace(*apiType))
	}
	if modelsSet {
		p.Models = splitProviderModels(*modelsRaw)
	}
	if p.BaseURL == "" && service.IsBailianTokenPlanKey(p.APIKey) {
		p.BaseURL = service.BailianTokenPlanBaseURL
	}
	p = p.Normalized()

	if idx >= 0 {
		cfg.Gateway.Providers[idx] = p
	} else {
		cfg.Gateway.Providers = append(cfg.Gateway.Providers, p)
	}
	if err := cfg.Gateway.Validate(); err != nil {
		return err
	}
	if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	fmt.Printf("✓ provider %s -> %s (api_type=%s, models=%s)\n", p.Name, p.BaseURL, p.APIType, strings.Join(p.Models, ","))
	fmt.Println("Run `silphium gateway reload` to apply changes to a running gateway")
	return nil
}

func removeGatewayProvider(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: silphium gateway providers remove <name>")
	}
	name := strings.TrimSpace(args[0])
	if name == "" {
		return fmt.Errorf("provider name is required")
	}
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	out := make([]service.ProviderConfig, 0, len(cfg.Gateway.Providers))
	removed := false
	for _, p := range cfg.Gateway.Providers {
		if p.Normalized().Name == name {
			removed = true
			continue
		}
		out = append(out, p)
	}
	if !removed {
		return fmt.Errorf("provider not found: %s", name)
	}
	cfg.Gateway.Providers = out
	if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	fmt.Printf("✓ removed provider %s\n", name)
	fmt.Println("Run `silphium gateway reload` to apply changes to a running gateway")
	return nil
}

func splitProviderModels(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if m := strings.TrimSpace(part); m != "" {
			out = append(out, m)
		}
	}
	return out
}
