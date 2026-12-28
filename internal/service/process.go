package service

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"time"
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
	cmd.Stdin = nil

	// Put the child in its own session so it survives the parent's terminal closing
	detachProcess(cmd)

	// Start process
	if err := cmd.Start(); err != nil {
		_ = f.Close()
		return 0, fmt.Errorf("start process: %w", err)
	}

	pid := cmd.Process.Pid

	// The child has inherited its own copy of the log file descriptor; the
	// parent can close its copy now. Reap the child in the background so it
	// does not become a zombie while the parent is alive.
	_ = f.Close()
	go func() {
		_ = cmd.Wait()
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
			_ = conn.Close()
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}

	return fmt.Errorf("timeout waiting for %s", addr)
}

// WaitForSurrealDB waits for a SurrealDB instance to become ready.
//
// It probes the HTTP /health endpoint, which answers 200 once the server is
// accepting connections. A plain WebSocket dial to ws://host:port does not
// work: SurrealDB 4.0 redirects that path and the RPC endpoint lives at /rpc.
func WaitForSurrealDB(bind string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	url := fmt.Sprintf("http://%s/health", bind)
	client := &http.Client{Timeout: time.Second}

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

// DBResponds reports whether a SurrealDB instance answers on bind.
func DBResponds(bind string) bool {
	url := fmt.Sprintf("http://%s/health", bind)
	client := &http.Client{Timeout: time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
