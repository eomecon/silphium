//go:build unix

package service

import "syscall"

// processRunning reports whether a process with pid exists.
func processRunning(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

// terminateProcess asks a process to exit gracefully (SIGTERM).
func terminateProcess(pid int) error {
	return syscall.Kill(pid, syscall.SIGTERM)
}

// killProcess forces a process to exit immediately (SIGKILL).
func killProcess(pid int) error {
	return syscall.Kill(pid, syscall.SIGKILL)
}

// sendSignal delivers a POSIX signal to pid.
func sendSignal(pid int, sig syscall.Signal) error {
	return syscall.Kill(pid, sig)
}

// reloadProcess asks the gateway to re-read its configuration (SIGHUP).
func reloadProcess(pid int) error {
	return syscall.Kill(pid, syscall.SIGHUP)
}
