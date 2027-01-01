//go:build windows

package events

import "os/exec"

// terminateProcess cannot send SIGTERM on Windows; kill the listener child.
func terminateProcess(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}
