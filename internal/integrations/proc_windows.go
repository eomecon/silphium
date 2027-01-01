//go:build windows

package integrations

import "os/exec"

// configureJobCmd keeps the default CommandContext behaviour on Windows: cancel
// kills the child process.
func configureJobCmd(*exec.Cmd) {}
