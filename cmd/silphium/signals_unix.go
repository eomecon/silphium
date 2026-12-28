//go:build unix

package main

import (
	"os"
	"syscall"
)

// gatewayReloadSignals are the signals `silphium gateway reload` sends on this
// platform.
func gatewayReloadSignals() []os.Signal {
	return []os.Signal{syscall.SIGHUP}
}
