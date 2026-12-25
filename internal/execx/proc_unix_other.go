//go:build unix && !linux

package execx

import "syscall"

const needsLockedOSThread = false

func setKillOnParentDeath(_ *syscall.SysProcAttr) {}
