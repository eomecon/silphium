package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/kb"
	"github.com/eomecon/silphium/internal/service"
	"github.com/eomecon/silphium/internal/store"
)

// runMCP serves built-in MCP servers over stdio: `kb` for the knowledge base,
// `ops` for the ops orchestration summary envelope, `access` for the access
// broker, `cmdb` for the read-only configuration-item ledger, `repo` for the
// read-only repository map and `db` for CMDB-registered database queries.
func runMCP(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: silphium mcp <kb|ops|access|cmdb|repo|db> [--endpoint ...]")
	}
	switch args[0] {
	case "kb":
		return runKBMCP(args[1:])
	case "ops":
		return runOpsMCP(args[1:])
	case "access":
		return runAccessMCP(args[1:])
	case "cmdb":
		return runCMDBMCP(args[1:])
	case "repo":
		return runRepoMCP(args[1:])
	case "db":
		return runDBMCP(args[1:])
	default:
		return fmt.Errorf("usage: silphium mcp <kb|ops|access|cmdb|repo|db> [--endpoint ...]")
	}
}

func runKBMCP(args []string) error {
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	fs := newFlagSet("mcp kb")
	dbFlags := registerDBFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("未知参数: %s", strings.Join(fs.Args(), " "))
	}

	storeCfg := dbFlags.config()
	if storeCfg.Endpoint == "" || storeCfg.Endpoint == envOr("SILPHIUM_ENDPOINT", "ws://127.0.0.1:20180") {
		storeCfg = store.Config{
			Endpoint:  "ws://" + cfg.DB.Bind,
			Username:  cfg.DB.User,
			Password:  cfg.DB.Pass,
			Namespace: cfg.DB.NS,
			Database:  cfg.DB.DB,
		}
	}

	actor := actorFromEnv()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s, err := store.Open(ctx, storeCfg)
	if err != nil {
		return err
	}
	defer func() { _ = s.Close(context.WithoutCancel(ctx)) }()

	err = kb.ServeStdio(ctx, kb.New(s, memoryOptions(cfg)...), os.Stdin, os.Stdout, actor)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// actorFromEnv decodes SILPHIUM_ACTOR injected by the driver. A missing or
// malformed value yields the zero actor so direct user runs still work; events
// simply carry no session/turn attribution.
func actorFromEnv() driver.Actor {
	raw := strings.TrimSpace(os.Getenv(driver.ActorEnv))
	if raw == "" {
		return driver.Actor{}
	}
	var actor driver.Actor
	if err := json.Unmarshal([]byte(raw), &actor); err != nil {
		return driver.Actor{}
	}
	return actor
}

// kbMCPCommand is the absolute path to this binary for the registered
// silphium-kb MCP server, so agent processes do not depend on PATH.
func kbMCPCommand() string {
	exe, err := os.Executable()
	if err != nil {
		return "silphium"
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		return resolved
	}
	return exe
}
