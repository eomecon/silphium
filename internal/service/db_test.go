package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// newTestDBConfig creates a DBConfig that uses a temporary directory,
// so tests never touch the real data directory.
func newTestDBConfig(t *testing.T) *DBConfig {
	t.Helper()
	tmpDir := t.TempDir()
	return &DBConfig{
		Bind:    "127.0.0.1:29999",
		User:    "root",
		Pass:    "root",
		NS:      "testns",
		DB:      "testdb",
		DataDir: filepath.Join(tmpDir, "db"),
		LogFile: filepath.Join(tmpDir, "db", "db.log"),
	}
}

// ---------------------------------------------------------------------------
// Constructor
// ---------------------------------------------------------------------------

func TestNewDBService(t *testing.T) {
	cfg := newTestDBConfig(t)
	svc := NewDBService(cfg)

	if svc == nil {
		t.Fatal("NewDBService returned nil")
	}
	if svc.config != cfg {
		t.Error("config pointer mismatch")
	}
	if svc.pidFile == nil {
		t.Fatal("pidFile is nil")
	}

	// PID file should live inside DataDir.
	expected := filepath.Join(cfg.DataDir, "db.pid")
	if svc.pidFile.Path() != expected {
		t.Errorf("pidFile.Path() = %s, want %s", svc.pidFile.Path(), expected)
	}
}

// ---------------------------------------------------------------------------
// IsRunning — no PID file, stale PID file
// ---------------------------------------------------------------------------

func TestDBIsRunning_NoPIDFile(t *testing.T) {
	svc := NewDBService(newTestDBConfig(t))
	if svc.IsRunning() {
		t.Error("IsRunning() = true with no PID file, want false")
	}
}

func TestDBIsRunning_StalePIDFile(t *testing.T) {
	cfg := newTestDBConfig(t)
	svc := NewDBService(cfg)

	// Write a PID that almost certainly doesn't exist.
	if err := svc.pidFile.Write(999999999); err != nil {
		t.Fatalf("Write PID: %v", err)
	}

	if svc.IsRunning() {
		t.Error("IsRunning() = true with stale PID, want false")
	}
}

func TestDBIsRunning_CurrentProcessPID(t *testing.T) {
	cfg := newTestDBConfig(t)
	svc := NewDBService(cfg)

	// Use our own PID — definitely running.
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

func TestDBStatus_NotRunning(t *testing.T) {
	svc := NewDBService(newTestDBConfig(t))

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

func TestDBStatus_StalePIDFile(t *testing.T) {
	cfg := newTestDBConfig(t)
	svc := NewDBService(cfg)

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

func TestDBStatus_RunningButNotResponding(t *testing.T) {
	cfg := newTestDBConfig(t)
	svc := NewDBService(cfg)

	// Use our own PID so IsRunning is true, but no WebSocket on the bind addr.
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
	// Should report "not responding" because no WebSocket server is listening.
	if status.Details != nil {
		t.Error("Status.Details should be nil when WebSocket is unreachable")
	}
}

// ---------------------------------------------------------------------------
// Stop — not running, stale PID
// ---------------------------------------------------------------------------

func TestDBStop_NotRunning(t *testing.T) {
	svc := NewDBService(newTestDBConfig(t))

	err := svc.Stop()
	if err == nil {
		t.Error("Stop() should fail when no PID file exists")
	}
}

func TestDBStop_StalePIDFile(t *testing.T) {
	cfg := newTestDBConfig(t)
	svc := NewDBService(cfg)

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
// Start — binary not found, data dir creation
// ---------------------------------------------------------------------------

func TestDBStart_SurrealNotFound(t *testing.T) {
	cfg := newTestDBConfig(t)
	svc := NewDBService(cfg)

	// On a system without `surreal` installed, Start should fail.
	// We can't guarantee the binary is absent in CI, so skip if it is.
	if _, err := findSurrealBin(); err == nil {
		t.Skip("surreal binary is installed; cannot test not-found path")
	}

	// Disable auto-install so a missing binary is an error rather than a download.
	t.Setenv("SILPHIUM_NO_INSTALL", "1")

	err := svc.Start(context.Background())
	if err == nil {
		t.Fatal("Start() should fail when surreal binary is missing")
	}
}

func TestDBStart_CreatesDataDir(t *testing.T) {
	cfg := newTestDBConfig(t)
	svc := NewDBService(cfg)

	// DataDir shouldn't exist yet.
	if _, err := os.Stat(cfg.DataDir); !os.IsNotExist(err) {
		t.Fatal("DataDir already exists before Start()")
	}

	// If the surreal binary is installed, Start() actually launches it and
	// blocks until the health check passes; stop it afterwards so it does not
	// outlive the test and interfere with the other tests on this port.
	// On a machine without surreal, forbid auto-install so the test does not
	// trigger a download.
	if _, err := findSurrealBin(); err != nil {
		t.Setenv("SILPHIUM_NO_INSTALL", "1")
	}
	err := svc.Start(context.Background())
	if err == nil {
		t.Cleanup(func() { _ = svc.Stop() })
	}

	// We only assert the dir was created when the binary was found.
	if _, lookErr := findSurrealBin(); lookErr == nil {
		if info, statErr := os.Stat(cfg.DataDir); statErr != nil || !info.IsDir() {
			t.Error("Start() did not create DataDir")
		}
	}
}

// ---------------------------------------------------------------------------
// Start — duplicate start detection (using a mock PID file)
// ---------------------------------------------------------------------------

func TestDBStart_AlreadyRunning(t *testing.T) {
	cfg := newTestDBConfig(t)
	svc := NewDBService(cfg)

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
// EnsureRunning — starts when not running (will fail without binary)
// ---------------------------------------------------------------------------

func TestDBEnsureRunning_AlreadyRunning(t *testing.T) {
	cfg := newTestDBConfig(t)
	svc := NewDBService(cfg)

	// Write our own PID so IsRunning returns true.
	if err := svc.pidFile.Write(os.Getpid()); err != nil {
		t.Fatalf("Write PID: %v", err)
	}
	defer func() { _ = svc.pidFile.Remove() }()

	// Should return nil immediately without trying to start.
	if err := svc.EnsureRunning(context.Background()); err != nil {
		t.Errorf("EnsureRunning() = %v, want nil (already running)", err)
	}
}

func TestDBEnsureRunning_NotRunning_NoBinary(t *testing.T) {
	svc := NewDBService(newTestDBConfig(t))

	if _, err := findSurrealBin(); err == nil {
		t.Skip("surreal binary is installed; cannot test not-found path")
	}
	t.Setenv("SILPHIUM_NO_INSTALL", "1")

	err := svc.EnsureRunning(context.Background())
	if err == nil {
		t.Error("EnsureRunning() should fail when binary is missing")
	}
}

// ---------------------------------------------------------------------------
// Restart — when not running (will fail without binary)
// ---------------------------------------------------------------------------

func TestDBRestart_NotRunning_NoBinary(t *testing.T) {
	svc := NewDBService(newTestDBConfig(t))

	if _, err := findSurrealBin(); err == nil {
		t.Skip("surreal binary is installed; cannot test not-found path")
	}
	t.Setenv("SILPHIUM_NO_INSTALL", "1")

	err := svc.Restart(context.Background())
	if err == nil {
		t.Error("Restart() should fail when binary is missing")
	}
}

// ---------------------------------------------------------------------------
// Reload — delegates to Restart
// ---------------------------------------------------------------------------

func TestDBReload_NotRunning_NoBinary(t *testing.T) {
	svc := NewDBService(newTestDBConfig(t))

	if _, err := findSurrealBin(); err == nil {
		t.Skip("surreal binary is installed; cannot test not-found path")
	}
	t.Setenv("SILPHIUM_NO_INSTALL", "1")

	err := svc.Reload(context.Background())
	if err == nil {
		t.Error("Reload() should fail when binary is missing")
	}
}

// ---------------------------------------------------------------------------
// PID file path
// ---------------------------------------------------------------------------

func TestDBService_PIDFilePath(t *testing.T) {
	cfg := newTestDBConfig(t)
	svc := NewDBService(cfg)

	want := filepath.Join(cfg.DataDir, "db.pid")
	if got := svc.pidFile.Path(); got != want {
		t.Errorf("PID file path = %s, want %s", got, want)
	}
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func containsStr(s, substr string) bool {
	return len(s) >= len(substr) && searchStr(s, substr)
}

func searchStr(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
