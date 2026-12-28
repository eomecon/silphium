//go:build windows

package env

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

// newShellCommand builds the command that executes one action on Windows.
//
// PowerShell is preferred because the model emits commands with POSIX-style
// semicolons and aliases (echo, cat, ls), which PowerShell understands and
// cmd.exe does not. cmd.exe is the fallback when neither pwsh nor Windows
// PowerShell is installed.
func newShellCommand(ctx context.Context, command string) *exec.Cmd {
	prefix := ""
	if p, err := exec.LookPath("pwsh"); err == nil {
		prefix = p
	} else if p, err := exec.LookPath("powershell"); err == nil {
		prefix = p
	}
	if prefix != "" {
		// Force UTF-8 output so captured output has no UTF-16 BOM/null bytes.
		script := "[Console]::OutputEncoding=[Text.Encoding]::UTF8; $OutputEncoding=[Text.Encoding]::UTF8; " + command
		return exec.CommandContext(ctx, prefix, "-NoProfile", "-NonInteractive", "-Command", script)
	}
	comspec := os.Getenv("COMSPEC")
	if comspec == "" {
		comspec = "cmd.exe"
	}
	return exec.CommandContext(ctx, comspec, "/C", command)
}

// configureProcessGroup starts the child in a new process group and kills the
// whole process tree when the command times out or is canceled.
func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		// taskkill /T terminates the shell and every child it spawned.
		_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run()
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
}
