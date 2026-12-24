package service

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"time"

	"github.com/gorilla/websocket"
)

// Process represents a managed service process.
type Process struct {
	PID     int
	Name    string
	DataDir string
}

// FindProcess finds a running process by PID.
func FindProcess(pid int) (*os.Process, error) {
	if !IsRunning(pid) {
		return nil, fmt.Errorf("process %d not running", pid)
	}
	return os.FindProcess(pid)
}

// StartProcess starts a new process and returns its PID.
func StartProcess(name string, args []string, logFile string) (int, error) {
	cmd := exec.Command(name, args...)

	// Open log file
	f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return 0, fmt.Errorf("open log file: %w", err)
	}

	cmd.Stdout = f
	cmd.Stderr = f

	// Start process
	if err := cmd.Start(); err != nil {
		f.Close()
		return 0, fmt.Errorf("start process: %w", err)
	}

	pid := cmd.Process.Pid

	// Don't wait for the process, but ensure log file is closed after process exits
	go func() {
		cmd.Wait()
		f.Close()
	}()

	return pid, nil
}

// WaitForPort waits for a port to become available.
func WaitForPort(host string, port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))

	for time.Now().Before(deadline) {
		// Try to connect
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			conn.Close()
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}

	return fmt.Errorf("timeout waiting for %s", addr)
}

// WaitForWebSocket waits for a WebSocket endpoint to become available.
func WaitForWebSocket(url string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		// Try to connect
		conn, _, err := websocket.DefaultDialer.Dial(url, nil)
		if err == nil {
			conn.Close()
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}

	return fmt.Errorf("timeout waiting for %s", url)
}
