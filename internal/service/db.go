package service

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// DBService manages the SurrealDB service.
type DBService struct {
	config  *DBConfig
	pidFile *PIDFile
}

// NewDBService creates a new DB service manager.
func NewDBService(cfg *DBConfig) *DBService {
	return &DBService{
		config:  cfg,
		pidFile: NewPIDFile(cfg.DataDir, "db"),
	}
}

// Start starts the database service.
func (s *DBService) Start(ctx context.Context) error {
	// Acquire exclusive lock to prevent TOCTOU race condition
	unlock, err := s.pidFile.Lock()
	if err != nil {
		return fmt.Errorf("acquire pid lock: %w", err)
	}
	defer unlock()

	// Check if already running (now protected by lock)
	if pid, err := s.pidFile.Read(); err == nil {
		if IsRunning(pid) {
			return fmt.Errorf("DB already running (PID %d)", pid)
		}
		// Stale_PID file
		_ = s.pidFile.Remove()
	}

	// Ensure data directory exists
	if err := os.MkdirAll(s.config.DataDir, 0755); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}

	// Find surreal binary, installing one if it is missing.
	bin, err := EnsureSurrealBin(nil)
	if err != nil {
		return err
	}

	// Build command
	dbPath := filepath.Join(s.config.DataDir, "data")
	args := []string{
		"start",
		"--user", s.config.User,
		"--pass", s.config.Pass,
		"--bind", s.config.Bind,
		"surrealkv://" + dbPath,
	}

	// Start process
	pid, err := StartProcess(bin, args, s.config.LogFile)
	if err != nil {
		return fmt.Errorf("start DB: %w", err)
	}

	// Write PID file
	if err := s.pidFile.Write(pid); err != nil {
		_ = KillProcess(pid)
		return fmt.Errorf("write PID: %w", err)
	}

	// Wait for DB to be ready
	if err := WaitForSurrealDB(s.config.Bind, 10*time.Second); err != nil {
		_ = KillProcess(pid)
		_ = s.pidFile.Remove()
		return fmt.Errorf("wait for DB: %w", err)
	}

	fmt.Printf("DB started (PID %d)\n", pid)
	fmt.Printf("  Bind: %s\n", s.config.Bind)
	fmt.Printf("  Data: %s\n", dbPath)
	fmt.Printf("  Log: %s\n", s.config.LogFile)

	return nil
}

// Stop stops the database service.
func (s *DBService) Stop() error {
	pid, err := s.pidFile.Read()
	if err != nil {
		return fmt.Errorf("DB not running (no PID file)")
	}

	if !IsRunning(pid) {
		_ = s.pidFile.Remove()
		return fmt.Errorf("DB not running (stale PID file)")
	}

	if err := StopProcess(pid, 5000); err != nil {
		return fmt.Errorf("stop DB: %w", err)
	}

	_ = s.pidFile.Remove()
	fmt.Printf("DB stopped (PID %d)\n", pid)
	return nil
}

// Status returns the service status.
func (s *DBService) Status() (*ServiceStatus, error) {
	pid, err := s.pidFile.Read()
	if err != nil {
		return &ServiceStatus{
			Running: false,
			Message: "not running",
		}, nil
	}

	if !IsRunning(pid) {
		_ = s.pidFile.Remove()
		return &ServiceStatus{
			Running: false,
			Message: fmt.Sprintf("not running (stale PID file: %d)", pid),
		}, nil
	}

	// Check connectivity via the HTTP health endpoint
	if !DBResponds(s.config.Bind) {
		return &ServiceStatus{
			Running: true,
			PID:     pid,
			Message: fmt.Sprintf("running (PID %d) but not responding", pid),
		}, nil
	}
	wsURL := fmt.Sprintf("ws://%s", s.config.Bind)

	return &ServiceStatus{
		Running: true,
		PID:     pid,
		Message: fmt.Sprintf("running (PID %d)", pid),
		Details: map[string]string{
			"Bind":      s.config.Bind,
			"Endpoint":  wsURL,
			"Namespace": s.config.NS,
			"Database":  s.config.DB,
		},
	}, nil
}

// Restart restarts the service.
func (s *DBService) Restart(ctx context.Context) error {
	// Try to stop (ignore errors if not running)
	_ = s.Stop()

	// Start again
	return s.Start(ctx)
}

// Reload reloads the service configuration.
// SurrealDB doesn't support SIGHUP, so we do a graceful restart.
func (s *DBService) Reload(ctx context.Context) error {
	fmt.Println("SurrealDB doesn't support hot reload, performing graceful restart...")
	return s.Restart(ctx)
}

// IsRunning checks if the service is running.
func (s *DBService) IsRunning() bool {
	pid, err := s.pidFile.Read()
	if err != nil {
		return false
	}
	return IsRunning(pid)
}

// EnsureRunning ensures the service is running, starts it if not.
func (s *DBService) EnsureRunning(ctx context.Context) error {
	if s.IsRunning() {
		return nil
	}

	fmt.Println("DB not running, starting SurrealDB...")
	return s.Start(ctx)
}

// findSurrealBin finds the surreal binary.
func findSurrealBin() (string, error) {
	name := surrealBinName()
	// Check common locations
	paths := []string{
		name,
		filepath.Join(surrealInstallDir(), name),
	}
	if runtime.GOOS != "windows" {
		paths = append(paths,
			filepath.Join(HomeDir(), ".local", "bin", name),
			"/usr/local/bin/"+name,
			"/opt/homebrew/bin/"+name,
		)
	}

	for _, p := range paths {
		if path, err := exec.LookPath(p); err == nil {
			return path, nil
		}
	}

	return "", fmt.Errorf("surreal binary not found, install it first")
}
