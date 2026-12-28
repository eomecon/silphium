//go:build unix

package env

import (
	"context"
	"os/exec"
	"syscall"
	"time"
)

// newShellCommand builds the command that executes one bash action on Unix.
func newShellCommand(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "bash", "-c", command)
}

// configureProcessGroup puts the child in its own process group and kills the
// whole group when the command times out or is canceled.
func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// Negative pid signals the whole process group, so children die too.
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second
}
