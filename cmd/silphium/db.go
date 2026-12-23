package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/eomecon/silphium/internal/service"
)

func runDB(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: silphium db <start|stop|status|restart|reload>")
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
