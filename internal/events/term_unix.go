//go:build !windows

package events

import (
	"os/exec"
	"syscall"
)

// terminateProcess asks a listener child to exit cleanly (dws cancels its own
// subscription on SIGTERM).
func terminateProcess(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return cmd.Process.Signal(syscall.SIGTERM)
}
