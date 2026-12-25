//go:build !linux

package jobs

func KillUserProcessesWarning() string { return "" }
