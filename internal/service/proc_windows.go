//go:build windows

package service

import (
	"fmt"
	"syscall"

	"golang.org/x/sys/windows"
)

// processRunning reports whether a process with pid exists and has not exited.
// os.FindProcess always succeeds on Windows and syscall.Kill does not exist, so
// liveness is checked through OpenProcess + GetExitCodeProcess.
func processRunning(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	// WaitForSingleObject with a zero timeout does not wait: WAIT_TIMEOUT means
	// the process is still running, any other result means it exited.
	event, err := windows.WaitForSingleObject(h, 0)
	return err == nil && event == uint32(windows.WAIT_TIMEOUT)
}

// terminateProcess stops a process. Windows has no SIGTERM for an arbitrary
// detached process, so termination is immediate; StopProcess keeps its wait
// loop so a process that exits during cleanup is still observed.
func terminateProcess(pid int) error {
	return killProcess(pid)
}

// killProcess forces a process to exit immediately.
func killProcess(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("invalid pid %d", pid)
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.TerminateProcess(h, 1)
}

// sendSignal maps the portable termination signals onto TerminateProcess.
// Other POSIX signals have no Windows equivalent and are rejected.
func sendSignal(pid int, sig syscall.Signal) error {
	switch sig {
	case syscall.SIGTERM, syscall.SIGKILL, syscall.SIGINT:
		return killProcess(pid)
	default:
		return fmt.Errorf("signal %v is not supported on windows", sig)
	}
}

// reloadProcess is unavailable because Windows cannot deliver SIGHUP. Callers
// fall back to restarting the service.
func reloadProcess(pid int) error {
	return ErrReloadUnsupported
}
