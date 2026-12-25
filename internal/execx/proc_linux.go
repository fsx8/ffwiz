//go:build linux

package execx

import "syscall"

// On Linux, Pdeathsig is bound to the OS thread that forks the child.
// Callers must LockOSThread for the lifetime of Start+Wait.
const needsLockedOSThread = true

func setKillOnParentDeath(attr *syscall.SysProcAttr) {
	attr.Pdeathsig = syscall.SIGKILL
}
