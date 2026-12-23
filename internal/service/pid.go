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

// PIDFile manages a PID file for a service.
type PIDFile struct {
	path string
}

// NewPIDFile creates a new PID file manager.
func NewPIDFile(dir, name string) *PIDFile {
	return &PIDFile{
		path: filepath.Join(dir, name+".pid"),
	}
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
		os.Remove(tmp)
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
	// Send signal 0 to check if process exists
	return syscall.Kill(pid, 0) == nil
}

// SendSignal sends a signal to a process.
func SendSignal(pid int, sig syscall.Signal) error {
	return syscall.Kill(pid, sig)
}

// StopProcess stops a process gracefully, then forcefully if needed.
func StopProcess(pid int, waitMs int) error {
	if !IsRunning(pid) {
		return nil
	}

	// Send SIGTERM
	if err := SendSignal(pid, syscall.SIGTERM); err != nil {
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
	return SendSignal(pid, syscall.SIGKILL)
}

func sleepMs(ms int) {
	time.Sleep(time.Duration(ms) * time.Millisecond)
}
