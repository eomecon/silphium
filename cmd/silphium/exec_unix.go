//go:build unix

package main

import "syscall"

// replaceProcess replaces the running process with path, keeping argv and env.
// It only returns on failure: on success the new program has taken over the
// process and nothing after the call runs.
//
// The update command uses it for one reason: after the binary on disk is the
// new version, the schema has to be migrated by that new binary. This process
// still holds the old code in memory, so it cannot apply the migrations it does
// not carry.
func replaceProcess(path string, argv, env []string) error {
	return syscall.Exec(path, argv, env)
}
