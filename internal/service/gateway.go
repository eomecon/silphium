package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrReloadUnsupported is returned when the platform cannot signal a running
// gateway to reload its configuration.
var ErrReloadUnsupported = errors.New("当前平台不支持热重载信号")

// GatewayService manages the gateway service.
type GatewayService struct {
	config  *Config
	pidFile *PIDFile
}

// NewGatewayService creates a new gateway service manager.
func NewGatewayService(cfg *Config) *GatewayService {
	return &GatewayService{
		config:  cfg,
		pidFile: NewPIDFile(filepath.Dir(cfg.Gateway.LogFile), "gateway"),
	}
}

// Start starts the gateway service.
func (s *GatewayService) Start(ctx context.Context) error {
	// Acquire exclusive lock to prevent TOCTOU race condition
	unlock, err := s.pidFile.Lock()
	if err != nil {
		return fmt.Errorf("acquire pid lock: %w", err)
	}
	defer unlock()

	// Check if already running (now protected by lock)
	if pid, err := s.pidFile.Read(); err == nil {
		if IsRunning(pid) {
			return fmt.Errorf("gateway already running (PID %d)", pid)
		}
		// Stale PID file
		_ = s.pidFile.Remove()
	}

	// Auto-dependency: ensure DB is running
	dbService := NewDBService(&s.config.DB)

	if !dbService.IsRunning() {
		fmt.Println("DB not running, starting DB first...")
		if err := dbService.Start(ctx); err != nil {
			return fmt.Errorf("auto-start DB failed: %w", err)
		}
		fmt.Println("DB started successfully")
	}

	// Ensure log directory exists
	if err := os.MkdirAll(filepath.Dir(s.config.Gateway.LogFile), 0755); err != nil {
		return fmt.Errorf("create log dir: %w", err)
	}

	// Build command
	args := []string{
		"gateway",
		"run",
		"--port", fmt.Sprintf("%d", s.config.Gateway.Port),
		"--host", s.config.Gateway.Host,
	}

	if s.config.Gateway.Compress {
		args = append(args, "--compress")
		args = append(args, "--compress-min", fmt.Sprintf("%d", s.config.Gateway.CompressMin))
		args = append(args, "--compress-keep", fmt.Sprintf("%d", s.config.Gateway.CompressKeep))
	}

	// Start process
	pid, err := StartProcess(os.Args[0], args, s.config.Gateway.LogFile)
	if err != nil {
		return fmt.Errorf("start gateway: %w", err)
	}

	// Write PID file
	if err := s.pidFile.Write(pid); err != nil {
		_ = KillProcess(pid)
		return fmt.Errorf("write PID: %w", err)
	}

	// Wait for gateway to be ready
	healthURL := s.config.Gateway.LocalBaseURL() + "/health"
	if err := WaitForHTTP(healthURL, 10*time.Second); err != nil {
		_ = KillProcess(pid)
		_ = s.pidFile.Remove()
		return fmt.Errorf("wait for gateway: %w", err)
	}

	fmt.Printf("Gateway started (PID %d)\n", pid)
	fmt.Printf("  Listen: %s\n", s.config.Gateway.ListenAddr())
	providers := s.config.Gateway.ProviderNames()
	if len(providers) > 0 {
		fmt.Printf("  Providers: %s\n", strings.Join(providers, ", "))
	} else {
		fmt.Printf("  Providers: none configured (use `silphium gateway providers set`)\n")
	}
	if model := strings.TrimSpace(s.config.Gateway.DefaultModel); model != "" {
		fmt.Printf("  Default model: %s\n", model)
	}
	fmt.Printf("  Log: %s\n", s.config.Gateway.LogFile)
	if IsWildcardHost(s.config.Gateway.Host) {
		fmt.Printf("  Remote access: on (listening on %s)\n", s.config.Gateway.ListenAddr())
	}

	return nil
}

// Stop stops the gateway service.
func (s *GatewayService) Stop() error {
	pid, err := s.pidFile.Read()
	if err != nil {
		return fmt.Errorf("gateway not running (no PID file)")
	}

	if !IsRunning(pid) {
		_ = s.pidFile.Remove()
		return fmt.Errorf("gateway not running (stale PID file)")
	}

	if err := StopProcess(pid, 5000); err != nil {
		return fmt.Errorf("stop gateway: %w", err)
	}

	_ = s.pidFile.Remove()
	fmt.Printf("Gateway stopped (PID %d)\n", pid)
	return nil
}

// Status returns the service status.
func (s *GatewayService) Status() (*ServiceStatus, error) {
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

	// Check connectivity
	healthURL := s.config.Gateway.LocalBaseURL() + "/health"
	resp, err := http.Get(healthURL)
	if err != nil {
		return &ServiceStatus{
			Running: true,
			PID:     pid,
			Message: fmt.Sprintf("running (PID %d) but not responding", pid),
		}, nil
	}
	defer func() { _ = resp.Body.Close() }()

	var health struct {
		Status     string `json:"status"`
		Uptime     string `json:"uptime"`
		Requests   int64  `json:"requests"`
		Compressed int64  `json:"compressed"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		// Health endpoint not responding properly
		return &ServiceStatus{
			Running: true,
			PID:     pid,
			Message: fmt.Sprintf("running (PID %d) but not responding", pid),
		}, nil
	}

	return &ServiceStatus{
		Running: true,
		PID:     pid,
		Message: fmt.Sprintf("running (PID %d)", pid),
		Details: map[string]string{
			"Port":       fmt.Sprintf("%d", s.config.Gateway.Port),
			"Uptime":     health.Uptime,
			"Requests":   fmt.Sprintf("%d", health.Requests),
			"Compressed": fmt.Sprintf("%d", health.Compressed),
		},
	}, nil
}

// Restart restarts the service.
func (s *GatewayService) Restart(ctx context.Context) error {
	// Try to stop (ignore errors if not running)
	_ = s.Stop()

	// Start again
	return s.Start(ctx)
}

// Reload asks the running gateway to re-read the config file via SIGHUP. The
// gateway applies provider, default_model, and compression changes live;
// host/port changes require a restart.
func (s *GatewayService) Reload() error {
	pid, err := s.pidFile.Read()
	if err != nil {
		return fmt.Errorf("gateway not running")
	}

	if !IsRunning(pid) {
		_ = s.pidFile.Remove()
		return fmt.Errorf("gateway not running (stale PID file)")
	}

	if err := reloadProcess(pid); err != nil {
		if errors.Is(err, ErrReloadUnsupported) {
			fmt.Println("当前平台不支持信号热重载，改为重启 Gateway...")
			return s.Restart(context.Background())
		}
		return fmt.Errorf("reload gateway: %w", err)
	}

	fmt.Printf("Gateway reload signal sent (PID %d)\n", pid)
	return nil
}

// IsRunning checks if the service is running.
func (s *GatewayService) IsRunning() bool {
	pid, err := s.pidFile.Read()
	if err != nil {
		return false
	}
	return IsRunning(pid)
}

// WaitForHTTP waits for an HTTP endpoint to become available.
func WaitForHTTP(url string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}

	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}

	return fmt.Errorf("timeout waiting for %s", url)
}
