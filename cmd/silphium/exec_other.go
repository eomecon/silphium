//go:build !unix

package main

import "fmt"

// replaceProcess is unavailable where the process cannot hand itself over to a
// new executable (Windows locks the running image). The releases only cover
// linux and darwin, so this is a clear error instead of a compile failure.
func replaceProcess(path string, argv, env []string) error {
	return fmt.Errorf("当前平台不支持用新二进制接管进程（%s）", path)
}
