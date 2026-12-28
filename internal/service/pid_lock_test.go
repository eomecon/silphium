package service

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestPIDFileLock(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile := NewPIDFile(tmpDir, "test")

	// Test acquiring lock
	unlock, err := pidFile.Lock()
	if err != nil {
		t.Fatalf("Lock failed: %v", err)
	}
	defer unlock()

	// Verify lock file exists
	if _, err := os.Stat(pidFile.lockPath); os.IsNotExist(err) {
		t.Error("Lock file was not created")
	}

	// Verify IsLocked returns true
	if !pidFile.IsLocked() {
		t.Error("IsLocked() = false, want true")
	}

	// Release lock
	unlock()

	// Verify IsLocked returns false after release
	if pidFile.IsLocked() {
		t.Error("IsLocked() = true after unlock, want false")
	}
}

func TestPIDFileLockContention(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile1 := NewPIDFile(tmpDir, "test")
	pidFile2 := NewPIDFile(tmpDir, "test")

	// First lock should succeed
	unlock1, err := pidFile1.Lock()
	if err != nil {
		t.Fatalf("First Lock failed: %v", err)
	}
	defer unlock1()

	// Second lock should fail
	_, err = pidFile2.Lock()
	if err == nil {
		t.Error("Second Lock should fail when lock is already held")
	}
}

func TestPIDFileLockAutoRelease(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile := NewPIDFile(tmpDir, "test")

	// Acquire lock in a function scope
	func() {
		unlock, err := pidFile.Lock()
		if err != nil {
			t.Fatalf("Lock failed: %v", err)
		}
		defer unlock()

		// Lock should be held here
		if !pidFile.IsLocked() {
			t.Error("IsLocked() = false inside scope, want true")
		}
	}()

	// After function returns, lock should be released
	if pidFile.IsLocked() {
		t.Error("IsLocked() = true after scope exit, want false (lock should auto-release)")
	}
}

func TestPIDFileConcurrentStart(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile := NewPIDFile(tmpDir, "test")

	var wg sync.WaitGroup
	successCount := 0
	var mu sync.Mutex

	// Try to acquire lock from multiple goroutines
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()

			unlock, err := pidFile.Lock()
			if err == nil {
				// Got the lock
				mu.Lock()
				successCount++
				mu.Unlock()

				// Hold lock briefly
				time.Sleep(50 * time.Millisecond)
				unlock()
			}
		}(i)
	}

	wg.Wait()

	// Only one goroutine should have succeeded at a time
	// (though multiple may have succeeded sequentially)
	if successCount == 0 {
		t.Error("No goroutine acquired the lock")
	}
}

func TestPIDFileLockPreventsTOCTOU(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile := NewPIDFile(tmpDir, "test")

	// Simulate the check-then-act pattern with lock protection
	var wg sync.WaitGroup
	raceDetected := false
	var mu sync.Mutex

	checkAndWrite := func(id int) {
		defer wg.Done()

		// Acquire lock
		unlock, err := pidFile.Lock()
		if err != nil {
			// Another goroutine has the lock
			return
		}
		defer unlock()

		// Check if PID file exists (simulating the "check" phase)
		if _, err := os.Stat(pidFile.path); err == nil {
			// File exists, this is a race
			mu.Lock()
			raceDetected = true
			mu.Unlock()
			return
		}

		// Simulate some work between check and write
		time.Sleep(10 * time.Millisecond)

		// Write PID file (simulating the "act" phase)
		if err := pidFile.Write(12345 + id); err != nil {
			t.Errorf("write pid file: %v", err)
		}
	}

	// Launch multiple goroutines trying to start
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go checkAndWrite(i)
	}

	wg.Wait()

	// With proper locking, no race should be detected
	if raceDetected {
		t.Error("Race condition detected: multiple goroutines passed the check phase")
	}

	// Verify PID file was written
	if _, err := os.Stat(pidFile.path); os.IsNotExist(err) {
		t.Error("PID file was not created")
	}
}

func TestPIDFileLockStaleLock(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile := NewPIDFile(tmpDir, "test")

	// Create a lock file manually (simulating a crashed process)
	if err := os.MkdirAll(filepath.Dir(pidFile.lockPath), 0755); err != nil {
		t.Fatalf("Create lock dir: %v", err)
	}
	if err := os.WriteFile(pidFile.lockPath, []byte{}, 0644); err != nil {
		t.Fatalf("Create stale lock file: %v", err)
	}

	// IsLocked should return false because no process holds the lock
	if pidFile.IsLocked() {
		t.Error("IsLocked() = true for stale lock file, want false")
	}

	// Should be able to acquire the lock
	unlock, err := pidFile.Lock()
	if err != nil {
		t.Fatalf("Lock failed on stale lock file: %v", err)
	}
	defer unlock()

	// Now it should be locked
	if !pidFile.IsLocked() {
		t.Error("IsLocked() = false after acquiring lock, want true")
	}
}

func TestPIDFileLockMultipleInstances(t *testing.T) {
	tmpDir := t.TempDir()

	// Create two separate PID file managers for different services
	pidFile1 := NewPIDFile(tmpDir, "service1")
	pidFile2 := NewPIDFile(tmpDir, "service2")

	// Both should be able to acquire their own locks
	unlock1, err := pidFile1.Lock()
	if err != nil {
		t.Fatalf("Lock service1 failed: %v", err)
	}
	defer unlock1()

	unlock2, err := pidFile2.Lock()
	if err != nil {
		t.Fatalf("Lock service2 failed: %v", err)
	}
	defer unlock2()

	// Both should report as locked
	if !pidFile1.IsLocked() {
		t.Error("service1 IsLocked() = false, want true")
	}
	if !pidFile2.IsLocked() {
		t.Error("service2 IsLocked() = false, want true")
	}

	// Release first lock
	unlock1()

	// First should be unlocked, second still locked
	if pidFile1.IsLocked() {
		t.Error("service1 IsLocked() = true after unlock, want false")
	}
	if !pidFile2.IsLocked() {
		t.Error("service2 IsLocked() = false, want true")
	}
}
