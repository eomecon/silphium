//go:build !unix && !windows

package main

import "fmt"

// replaceProcess is unavailable where the process cannot hand itself over to a
// new executable.
func replaceProcess(path string, argv, env []string) error {
	return fmt.Errorf("当前平台不支持用新二进制接管进程（%s）", path)
}
