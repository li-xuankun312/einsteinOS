//go:build windows

package main

import "os"

func terminationSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}

// keepOnHangup: no terminal hangup to outlive here.
func keepOnHangup() {}
