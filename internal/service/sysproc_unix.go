//go:build unix

package service

import (
	"os/exec"
	"syscall"
)

// detachProcess puts the child in its own session so it is not killed when the
// parent's terminal closes or the user presses Ctrl+C in that terminal.
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
