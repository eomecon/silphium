//go:build !windows

package integrations

import (
	"os/exec"
	"syscall"
)

// configureJobCmd runs the job child in its own process group so a cancel can
// terminate the wrapper (npm / dws) and its children together.
func configureJobCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	}
}
