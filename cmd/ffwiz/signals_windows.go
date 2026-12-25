//go:build windows

package main

import (
	"os"
	"syscall"
)

func shutdownSignals() []os.Signal {
	return []os.Signal{syscall.SIGTERM, syscall.SIGINT}
}

func reapZombies() {}

// terminateWorker is only used for the main process of a Linux container.
func terminateWorker(int, func() bool) {}
