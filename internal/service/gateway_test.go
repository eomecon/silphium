package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// newTestGatewayConfig creates a Config that uses a temporary directory.
func newTestGatewayConfig(t *testing.T) *Config {
	t.Helper()
	tmpDir := t.TempDir()
	return &Config{
		DB: DBConfig{
			Bind:    "127.0.0.1:29999",
			User:    "root",
			Pass:    "root",
			NS:      "testns",
			DB:      "testdb",
			DataDir: filepath.Join(tmpDir, "db"),
			LogFile: filepath.Join(tmpDir, "db", "db.log"),
		},
		Gateway: GatewayConfig{
			Port:         29999,
			Host:         "127.0.0.1",
			Compress:     true,
			CompressMin:  1500,
			CompressKeep: 4,
			LogFile:      filepath.Join(tmpDir, "gateway", "gateway.log"),
			Providers: []ProviderConfig{{
				Name:    "test",
				BaseURL: "http://127.0.0.1:29998/v1",
				APIType: "openai",
			}},
		},
	}
}

// ---------------------------------------------------------------------------
// Constructor
// ---------------------------------------------------------------------------

func TestNewGatewayService(t *testing.T) {
	cfg := newTestGatewayConfig(t)
	svc := NewGatewayService(cfg)

	if svc == nil {
		t.Fatal("NewGatewayService returned nil")
	}
	if svc.config != cfg {
		t.Error("config pointer mismatch")
	}
	if svc.pidFile == nil {
		t.Fatal("pidFile is nil")
	}

	// PID file should live in the same directory as Gateway.LogFile.
	expected := filepath.Join(filepath.Dir(cfg.Gateway.LogFile), "gateway.pid")
	if svc.pidFile.Path() != expected {
		t.Errorf("pidFile.Path() = %s, want %s", svc.pidFile.Path(), expected)
	}
}

// ---------------------------------------------------------------------------
// IsRunning — no PID file, stale PID file, current process
// ---------------------------------------------------------------------------

func TestGatewayIsRunning_NoPIDFile(t *testing.T) {
	svc := NewGatewayService(newTestGatewayConfig(t))
	if svc.IsRunning() {
		t.Error("IsRunning() = true with no PID file, want false")
	}
}

func TestGatewayIsRunning_StalePIDFile(t *testing.T) {
	cfg := newTestGatewayConfig(t)
	svc := NewGatewayService(cfg)

	if err := svc.pidFile.Write(999999999); err != nil {
		t.Fatalf("Write PID: %v", err)
	}

	if svc.IsRunning() {
		t.Error("IsRunning() = true with stale PID, want false")
	}
}

func TestGatewayIsRunning_CurrentProcessPID(t *testing.T) {
	cfg := newTestGatewayConfig(t)
	svc := NewGatewayService(cfg)

	if err := svc.pidFile.Write(os.Getpid()); err != nil {
		t.Fatalf("Write PID: %v", err)
	}
	defer func() { _ = svc.pidFile.Remove() }()

	if !svc.IsRunning() {
		t.Error("IsRunning() = false with current PID, want true")
	}
}

// ---------------------------------------------------------------------------
// Status — not running, stale PID, running but not responding
// ---------------------------------------------------------------------------

func TestGatewayStatus_NotRunning(t *testing.T) {
	svc := NewGatewayService(newTestGatewayConfig(t))

	status, err := svc.Status()
	if err != nil {
		t.Fatalf("Status returned error: %v", err)
	}
	if status.Running {
		t.Error("Status.Running = true, want false")
	}
	if status.Message != "not running" {
		t.Errorf("Status.Message = %q, want %q", status.Message, "not running")
	}
}

func TestGatewayStatus_StalePIDFile(t *testing.T) {
	cfg := newTestGatewayConfig(t)
	svc := NewGatewayService(cfg)

	if err := svc.pidFile.Write(999999999); err != nil {
		t.Fatalf("Write PID: %v", err)
	}

	status, err := svc.Status()
	if err != nil {
		t.Fatalf("Status returned error: %v", err)
	}
	if status.Running {
		t.Error("Status.Running = true with stale PID, want false")
	}

	// Stale PID file should be cleaned up.
	if _, err := os.Stat(svc.pidFile.Path()); !os.IsNotExist(err) {
		t.Error("stale PID file was not removed by Status()")
	}
}

func TestGatewayStatus_RunningButNotResponding(t *testing.T) {
	cfg := newTestGatewayConfig(t)
	svc := NewGatewayService(cfg)

	// Use our own PID so IsRunning is true, but no HTTP server on the port.
	if err := svc.pidFile.Write(os.Getpid()); err != nil {
		t.Fatalf("Write PID: %v", err)
	}
	defer func() { _ = svc.pidFile.Remove() }()

	status, err := svc.Status()
	if err != nil {
		t.Fatalf("Status returned error: %v", err)
	}
	if !status.Running {
		t.Error("Status.Running = false, want true (process is alive)")
	}
	if status.PID != os.Getpid() {
		t.Errorf("Status.PID = %d, want %d", status.PID, os.Getpid())
	}
	// Should report "not responding" because no HTTP server is listening.
	if status.Details != nil {
		t.Error("Status.Details should be nil when HTTP is unreachable")
	}
}

// ---------------------------------------------------------------------------
// Stop — not running, stale PID
// ---------------------------------------------------------------------------

func TestGatewayStop_NotRunning(t *testing.T) {
	svc := NewGatewayService(newTestGatewayConfig(t))

	err := svc.Stop()
	if err == nil {
		t.Error("Stop() should fail when no PID file exists")
	}
}

func TestGatewayStop_StalePIDFile(t *testing.T) {
	cfg := newTestGatewayConfig(t)
	svc := NewGatewayService(cfg)

	if err := svc.pidFile.Write(999999999); err != nil {
		t.Fatalf("Write PID: %v", err)
	}

	err := svc.Stop()
	if err == nil {
		t.Error("Stop() should fail with stale PID file")
	}

	// Stale PID file should be cleaned up.
	if _, err := os.Stat(svc.pidFile.Path()); !os.IsNotExist(err) {
		t.Error("stale PID file was not removed by Stop()")
	}
}

// ---------------------------------------------------------------------------
// Start — duplicate detection
// ---------------------------------------------------------------------------

func TestGatewayStart_AlreadyRunning(t *testing.T) {
	cfg := newTestGatewayConfig(t)
	svc := NewGatewayService(cfg)

	// Write our own PID so IsRunning returns true.
	if err := svc.pidFile.Write(os.Getpid()); err != nil {
		t.Fatalf("Write PID: %v", err)
	}
	defer func() { _ = svc.pidFile.Remove() }()

	err := svc.Start(context.Background())
	if err == nil {
		t.Error("Start() should fail when already running")
	}
	if err != nil && !containsStr(err.Error(), "already running") {
		t.Errorf("unexpected error: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Reload — not running, stale PID
// ---------------------------------------------------------------------------

func TestGatewayReload_NotRunning(t *testing.T) {
	svc := NewGatewayService(newTestGatewayConfig(t))

	err := svc.Reload()
	if err == nil {
		t.Error("Reload() should fail when not running")
	}
}

func TestGatewayReload_StalePIDFile(t *testing.T) {
	cfg := newTestGatewayConfig(t)
	svc := NewGatewayService(cfg)

	if err := svc.pidFile.Write(999999999); err != nil {
		t.Fatalf("Write PID: %v", err)
	}

	err := svc.Reload()
	if err == nil {
		t.Error("Reload() should fail with stale PID file")
	}

	// Stale PID file should be cleaned up.
	if _, err := os.Stat(svc.pidFile.Path()); !os.IsNotExist(err) {
		t.Error("stale PID file was not removed by Reload()")
	}
}

// ---------------------------------------------------------------------------
// Restart — when not running (will fail in auto-dependency)
// ---------------------------------------------------------------------------

func TestGatewayRestart_NotRunning(t *testing.T) {
	cfg := newTestGatewayConfig(t)
	svc := NewGatewayService(cfg)

	// Restart calls Stop (which fails silently) then Start.
	// Start will try to auto-start DB, which will fail without surreal binary.
	if _, err := findSurrealBin(); err == nil {
		t.Skip("surreal binary is installed; cannot test auto-dependency failure")
	}
	t.Setenv("SILPHIUM_NO_INSTALL", "1")

	err := svc.Restart(context.Background())
	if err == nil {
		t.Error("Restart() should fail when auto-starting DB without binary")
	}
}

// ---------------------------------------------------------------------------
// PID file path
// ---------------------------------------------------------------------------

func TestGatewayService_PIDFilePath(t *testing.T) {
	cfg := newTestGatewayConfig(t)
	svc := NewGatewayService(cfg)

	want := filepath.Join(filepath.Dir(cfg.Gateway.LogFile), "gateway.pid")
	if got := svc.pidFile.Path(); got != want {
		t.Errorf("PID file path = %s, want %s", got, want)
	}
}

// ---------------------------------------------------------------------------
// Auto-dependency: Gateway should attempt to start DB
// ---------------------------------------------------------------------------

func TestGatewayStart_AutoDependency(t *testing.T) {
	// This test verifies that Gateway.Start() attempts to auto-start DB.
	// We can't fully test this without mocking, but we can verify the code path
	// by checking that it fails when DB can't be started.

	cfg := newTestGatewayConfig(t)
	svc := NewGatewayService(cfg)

	// Ensure no PID file exists.
	if _, err := svc.pidFile.Read(); err == nil {
		t.Skip("PID file already exists; cannot test auto-dependency")
	}

	// If surreal binary is missing, auto-starting DB will fail.
	if _, err := findSurrealBin(); err == nil {
		t.Skip("surreal binary is installed; cannot test auto-dependency failure")
	}
	t.Setenv("SILPHIUM_NO_INSTALL", "1")

	err := svc.Start(context.Background())
	if err == nil {
		t.Error("Start() should fail when auto-starting DB without binary")
	}
	if err != nil && !containsStr(err.Error(), "auto-start DB failed") {
		t.Errorf("unexpected error: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Config edge cases
// ---------------------------------------------------------------------------

func TestGatewayConfig_CompressDisabled(t *testing.T) {
	cfg := newTestGatewayConfig(t)
	cfg.Gateway.Compress = false

	svc := NewGatewayService(cfg)
	if svc == nil {
		t.Fatal("NewGatewayService returned nil")
	}
	// Just verify the config is stored correctly.
	if svc.config.Gateway.Compress != false {
		t.Error("Compress should be false")
	}
}

func TestGatewayConfig_CustomPort(t *testing.T) {
	cfg := newTestGatewayConfig(t)
	cfg.Gateway.Port = 8080

	svc := NewGatewayService(cfg)
	if svc.config.Gateway.Port != 8080 {
		t.Errorf("Port = %d, want 8080", svc.config.Gateway.Port)
	}
}

// ---------------------------------------------------------------------------
// DB config propagation
// ---------------------------------------------------------------------------

func TestGatewayConfig_DBConfigPropagation(t *testing.T) {
	cfg := newTestGatewayConfig(t)
	cfg.DB.Bind = "127.0.0.1:30000"
	cfg.DB.User = "testuser"
	cfg.DB.Pass = "testpass"
	cfg.DB.NS = "testns"
	cfg.DB.DB = "testdb"

	svc := NewGatewayService(cfg)

	// Verify DB config is accessible
	if svc.config.DB.Bind != "127.0.0.1:30000" {
		t.Errorf("DB.Bind = %s, want 127.0.0.1:30000", svc.config.DB.Bind)
	}
	if svc.config.DB.User != "testuser" {
		t.Errorf("DB.User = %s, want testuser", svc.config.DB.User)
	}
	if svc.config.DB.Pass != "testpass" {
		t.Errorf("DB.Pass = %s, want testpass", svc.config.DB.Pass)
	}
	if svc.config.DB.NS != "testns" {
		t.Errorf("DB.NS = %s, want testns", svc.config.DB.NS)
	}
	if svc.config.DB.DB != "testdb" {
		t.Errorf("DB.DB = %s, want testdb", svc.config.DB.DB)
	}
}

func TestGatewayConfig_CustomDBConfig(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := &Config{
		DB: DBConfig{
			Bind:    "192.168.1.100:20180",
			User:    "customuser",
			Pass:    "custompass",
			NS:      "customns",
			DB:      "customdb",
			DataDir: filepath.Join(tmpDir, "custom-db"),
			LogFile: filepath.Join(tmpDir, "custom-db", "db.log"),
		},
		Gateway: GatewayConfig{
			Port:         20188,
			Host:         "127.0.0.1",
			Compress:     true,
			CompressMin:  1500,
			CompressKeep: 4,
			LogFile:      filepath.Join(tmpDir, "gateway", "gateway.log"),
			Providers: []ProviderConfig{{
				Name:    "test",
				BaseURL: "https://api.example.com/v1",
				APIType: "openai",
			}},
		},
	}

	svc := NewGatewayService(cfg)

	// Verify custom DB config is preserved
	if svc.config.DB.Bind != "192.168.1.100:20180" {
		t.Errorf("DB.Bind = %s, want 192.168.1.100:20180", svc.config.DB.Bind)
	}
	if svc.config.DB.User != "customuser" {
		t.Errorf("DB.User = %s, want customuser", svc.config.DB.User)
	}
	if svc.config.DB.DataDir != filepath.Join(tmpDir, "custom-db") {
		t.Errorf("DB.DataDir = %s, want %s", svc.config.DB.DataDir, filepath.Join(tmpDir, "custom-db"))
	}
}
