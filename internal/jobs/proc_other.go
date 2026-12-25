//go:build !darwin

package jobs

func processStartTime(_ int) int64 { return 0 }

func verifyAndKillOrphan(_ int, _ int64) {}
