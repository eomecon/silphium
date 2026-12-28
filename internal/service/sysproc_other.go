//go:build !unix && !windows

package service

import "os/exec"

// detachProcess is a no-op on platforms without sessions. The child still runs
// independently once the parent exits.
func detachProcess(cmd *exec.Cmd) {}
