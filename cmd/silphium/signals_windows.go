//go:build windows

package main

import "os"

// gatewayReloadSignals is empty on Windows: the platform has no SIGHUP, so
// `silphium gateway reload` restarts the service instead of signaling it.
func gatewayReloadSignals() []os.Signal {
	return nil
}
