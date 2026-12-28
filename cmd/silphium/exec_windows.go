//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
)

// replaceProcess hands the remaining work to path by starting it with the same
// arguments and environment and exiting this process. Windows cannot
// syscall.Exec a new image over a running one, and the running executable is
// still mapped while it exits; the child starts after the binary on disk was
// already swapped and continues on the same console.
func replaceProcess(path string, argv, env []string) error {
	if len(argv) == 0 {
		argv = []string{path}
	}
	cmd := exec.Command(path, argv[1:]...)
	cmd.Args = argv
	if env != nil {
		cmd.Env = env
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 %s 失败: %w", path, err)
	}
	os.Exit(0)
	return nil
}
