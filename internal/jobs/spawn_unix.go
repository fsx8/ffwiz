//go:build unix

package jobs

import (
	"os/exec"
	"syscall"
)

func startDetachedWorker(exe string, args, env []string) (*exec.Cmd, error) {
	cmd, devNull, err := buildWorkerCmd(exe, args, env)
	if err != nil {
		return nil, err
	}
	defer devNull.Close()

	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}
