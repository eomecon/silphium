package service

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
)

// Daemonize restarts the current process in the background.
func Daemonize(args []string, logFile string) error {
	// Create log directory
	if err := os.MkdirAll(filepath.Dir(logFile), 0755); err != nil {
		return fmt.Errorf("create log dir: %w", err)
	}

	// Open log file
	f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}

	// Build command with same arguments
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "SILPHIUM_DAEMON=1")
	cmd.Stdout = f
	cmd.Stderr = f
	cmd.Stdin = nil

	// Start process
	if err := cmd.Start(); err != nil {
		f.Close()
		return fmt.Errorf("start daemon: %w", err)
	}

	// Print success message
	fmt.Printf("Started in background (PID %d)\n", cmd.Process.Pid)
	fmt.Printf("Log: %s\n", logFile)

	// Don't wait for the process
	go func() {
		cmd.Wait()
		f.Close()
	}()

	return nil
}

// IsDaemon checks if the current process is running as a daemon.
func IsDaemon() bool {
	return os.Getenv("SILPHIUM_DAEMON") == "1"
}

// SetupDaemonSignalHandlers sets up signal handlers for daemon processes.
func SetupDaemonSignalHandlers(cleanup func()) {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)

	go func() {
		for sig := range sigCh {
			switch sig {
			case syscall.SIGHUP:
				// Reload configuration
				reloadMu.Lock()
				fn := reloadFn
				reloadMu.Unlock()
				if fn != nil {
					fn()
				}
			case syscall.SIGTERM, syscall.SIGINT:
				// Cleanup and exit
				if cleanup != nil {
					cleanup()
				}
				os.Exit(0)
			}
		}
	}()
}

var (
	reloadMu sync.Mutex
	reloadFn func() error
)

// SetReloadFunc sets the reload function for SIGHUP handling.
func SetReloadFunc(f func() error) {
	reloadMu.Lock()
	defer reloadMu.Unlock()
	reloadFn = f
}
