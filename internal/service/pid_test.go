package service

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPIDFile(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile := NewPIDFile(tmpDir, "test")

	// Test Write and Read
	pid := 12345
	if err := pidFile.Write(pid); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	readPid, err := pidFile.Read()
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if readPid != pid {
		t.Errorf("Read returned %d, want %d", readPid, pid)
	}

	// Test Path
	expectedPath := filepath.Join(tmpDir, "test.pid")
	if pidFile.Path() != expectedPath {
		t.Errorf("Path() = %s, want %s", pidFile.Path(), expectedPath)
	}

	// Test Remove
	if err := pidFile.Remove(); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	if _, err := os.Stat(pidFile.Path()); !os.IsNotExist(err) {
		t.Error("PID file still exists after Remove")
	}
}

func TestPIDFileAtomicWrite(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile := NewPIDFile(tmpDir, "test")

	// Write multiple times to test atomicity
	for i := 0; i < 5; i++ {
		pid := 10000 + i
		if err := pidFile.Write(pid); err != nil {
			t.Fatalf("Write %d failed: %v", i, err)
		}

		readPid, err := pidFile.Read()
		if err != nil {
			t.Fatalf("Read %d failed: %v", i, err)
		}
		if readPid != pid {
			t.Errorf("Read %d returned %d, want %d", i, readPid, pid)
		}
	}
}

func TestPIDFileReadNonExistent(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile := NewPIDFile(tmpDir, "nonexistent")

	_, err := pidFile.Read()
	if err == nil {
		t.Error("Read should fail for non-existent file")
	}
}

func TestIsRunning(t *testing.T) {
	// Test with current process (should be running)
	currentPid := os.Getpid()
	if !IsRunning(currentPid) {
		t.Errorf("IsRunning(%d) = false, want true (current process)", currentPid)
	}

	// Test with invalid PID
	if IsRunning(-1) {
		t.Error("IsRunning(-1) = true, want false")
	}

	// Test with likely non-existent PID
	if IsRunning(999999999) {
		t.Error("IsRunning(999999999) = true, want false")
	}
}
