package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/eomecon/silphium/internal/service"
	"github.com/eomecon/silphium/internal/store"
)

func runDB(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: silphium db <start|stop|status|restart|reload|schema>")
	}

	if args[0] == "schema" {
		return runDBSchema(args[1:])
	}

	// Load configuration
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	svc := service.NewDBService(&cfg.DB)

	switch args[0] {
	case "start":
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		// Handle signals
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		go func() {
			<-sigCh
			cancel()
		}()

		return svc.Start(ctx)

	case "stop":
		return svc.Stop()

	case "status":
		status, err := svc.Status()
		if err != nil {
			return fmt.Errorf("get status: %w", err)
		}

		fmt.Printf("Status: %s\n", status.Message)
		if status.Running {
			fmt.Printf("PID: %d\n", status.PID)
			for k, v := range status.Details {
				fmt.Printf("%s: %s\n", k, v)
			}
		}
		return nil

	case "restart":
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		go func() {
			<-sigCh
			cancel()
		}()

		return svc.Restart(ctx)

	case "reload":
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		go func() {
			<-sigCh
			cancel()
		}()

		return svc.Reload(ctx)

	default:
		return fmt.Errorf("unknown command: %s", args[0])
	}
}

// runDBSchema applies the embedded schema migrations to the database.
// Uses the same migration set as `silphium update --schema` and `make schema`,
// but reads them from the embedded filesystem so it works from any directory.
func runDBSchema(args []string) error {
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	fs := newFlagSet("db schema")
	dbFlags := registerDBFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}

	// Prefer command-line DB flags, else fall back to config file values.
	storeCfg := dbFlags.config()
	if storeCfg.Endpoint == "" || storeCfg.Endpoint == envOr("SILPHIUM_ENDPOINT", "ws://127.0.0.1:20180") {
		// Not explicitly overridden: use config file DB settings
		storeCfg = store.Config{
			Endpoint:  "ws://" + cfg.DB.Bind,
			Username:  cfg.DB.User,
			Password:  cfg.DB.Pass,
			Namespace: cfg.DB.NS,
			Database:  cfg.DB.DB,
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s, err := store.Open(ctx, storeCfg)
	if err != nil {
		return err
	}
	defer func() { _ = s.Close(ctx) }()

	applied, err := s.ApplySchema(ctx)
	if err != nil {
		return err
	}

	fmt.Printf("schema: 已应用（%d 条语句）\n", applied)
	return nil
}
