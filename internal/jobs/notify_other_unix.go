//go:build unix && !linux && !darwin

package jobs

func darwinFDPath(_ int) string { return "" }
