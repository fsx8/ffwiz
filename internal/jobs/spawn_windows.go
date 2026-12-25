//go:build windows

package jobs

import (
	"os/exec"
	"syscall"
)

const (
	winDetachedProcess    = 0x00000008
	winCreateNoWindow     = 0x08000000
	winCreateBreakawayJob = 0x01000000
)

func startDetachedWorker(exe string, args, env []string) (*exec.Cmd, error) {
	// First attempt with CREATE_BREAKAWAY_FROM_JOB so the worker survives
	// parent job object termination where Windows permits it.
	cmd, err := startWindowsWorker(exe, args, env, winDetachedProcess|winCreateNoWindow|winCreateBreakawayJob)
	if err == nil {
		return cmd, nil
	}
	// Fallback without breakaway if the parent job object forbids it.
	return startWindowsWorker(exe, args, env, winDetachedProcess|winCreateNoWindow)
}

func startWindowsWorker(exe string, args, env []string, flags uint32) (*exec.Cmd, error) {
	cmd, devNull, err := buildWorkerCmd(exe, args, env)
	if err != nil {
		return nil, err
	}
	defer devNull.Close()

	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: flags,
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}
