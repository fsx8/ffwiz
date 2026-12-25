//go:build unix

package main

import (
	"os"
	"syscall"
)

func shutdownSignals() []os.Signal {
	return []os.Signal{syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT}
}

// reapZombies reaps any adopted orphan children when ffwiz is PID 1 in a container.
func reapZombies() {
	for {
		var status syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &status, syscall.WNOHANG, nil)
		if pid <= 0 || err != nil {
			return
		}
	}
}

// terminateWorker sends SIGTERM to a worker. On Linux FindProcess holds on to the
// process itself, so if the job is alive after that, the PID cannot have been
// reused for another one.
func terminateWorker(pid int, alive func() bool) {
	p, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	defer p.Release()
	if alive() {
		_ = p.Signal(syscall.SIGTERM)
	}
}
