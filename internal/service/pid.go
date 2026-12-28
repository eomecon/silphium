// Package service provides service management utilities for silphium.
package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// PIDFile manages a PID file for a service with file locking to prevent
// TOCTOU (Time-of-Check-Time-of-Use) race conditions.
type PIDFile struct {
	path     string
	lockPath string
	lockFile *os.File // held while the service is running; released on exit
}

// NewPIDFile creates a new PID file manager.
func NewPIDFile(dir, name string) *PIDFile {
	return &PIDFile{
		path:     filepath.Join(dir, name+".pid"),
		lockPath: filepath.Join(dir, name+".pid.lock"),
	}
}

// Lock acquires an exclusive file lock on the PID lock file.
// This must be called before checking/writing the PID to ensure atomicity.
// The lock is held via the returned unlock function, which should be deferred
// or called when the service stops.
func (p *PIDFile) Lock() (func(), error) {
	if err := os.MkdirAll(filepath.Dir(p.lockPath), 0755); err != nil {
		return nil, fmt.Errorf("create pid lock dir: %w", err)
	}

	f, err := os.OpenFile(p.lockPath, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return nil, fmt.Errorf("open pid lock file: %w", err)
	}

	if err := lockFileExclusive(f); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("acquire pid lock: %w", err)
	}

	p.lockFile = f

	unlock := func() {
		if p.lockFile != nil {
			unlockFile(p.lockFile)
			_ = p.lockFile.Close()
			p.lockFile = nil
		}
	}

	return unlock, nil
}

// IsLocked checks if the PID lock is currently held.
// Returns true if another process holds the lock, false if no lock is held
// or if the lock holder has exited (stale lock).
func (p *PIDFile) IsLocked() bool {
	f, err := os.OpenFile(p.lockPath, os.O_RDWR, 0644)
	if err != nil {
		return false // No lock file exists
	}
	defer func() { _ = f.Close() }()

	if err := lockFileExclusive(f); err != nil {
		return true // Lock is held by another process
	}

	// We got the lock, release it immediately
	unlockFile(f)
	return false
}

// Write writes the PID to the file atomically.
func (p *PIDFile) Write(pid int) error {
	if err := os.MkdirAll(filepath.Dir(p.path), 0755); err != nil {
		return fmt.Errorf("create pid dir: %w", err)
	}

	// Write to temp file first, then rename for atomicity
	tmp := p.path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(pid)), 0644); err != nil {
		return fmt.Errorf("write pid temp: %w", err)
	}

	if err := os.Rename(tmp, p.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename pid file: %w", err)
	}

	return nil
}

// Read reads the PID from the file.
func (p *PIDFile) Read() (int, error) {
	data, err := os.ReadFile(p.path)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(data)))
}

// Remove removes the PID file.
func (p *PIDFile) Remove() error {
	return os.Remove(p.path)
}

// Path returns the PID file path.
func (p *PIDFile) Path() string {
	return p.path
}

// IsRunning checks if a process with the given PID is running.
func IsRunning(pid int) bool {
	if pid <= 0 {
		return false
	}
	return processRunning(pid)
}

// KillProcess forces a process to exit immediately, cross-platform.
func KillProcess(pid int) error {
	return killProcess(pid)
}

// SendSignal sends a signal to a process. On Windows only termination signals
// (SIGTERM, SIGKILL, SIGINT) are supported and map to TerminateProcess.
func SendSignal(pid int, sig syscall.Signal) error {
	return sendSignal(pid, sig)
}

// StopProcess stops a process gracefully, then forcefully if needed.
func StopProcess(pid int, waitMs int) error {
	if !IsRunning(pid) {
		return nil
	}

	// Ask the process to exit.
	if err := terminateProcess(pid); err != nil {
		return err
	}

	// Wait for process to exit
	for i := 0; i < waitMs/100; i++ {
		if !IsRunning(pid) {
			return nil
		}
		sleepMs(100)
	}

	// Force kill
	return killProcess(pid)
}

func sleepMs(ms int) {
	time.Sleep(time.Duration(ms) * time.Millisecond)
}
