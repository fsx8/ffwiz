package jobs

// DeliverCompletionNotice attempts to print the completion line for job j
// according to platform rules and user config. Returns true if the notice was
// delivered (so the caller should mark State.Notified = true).
func DeliverCompletionNotice(store *Store, j Job, cfg Config) bool {
	if !cfg.NotifyOnComplete {
		return true // notifications disabled; treat as handled
	}
	line := FormatCompletionLine(j)
	if line == "" {
		return true
	}
	return deliverToTerminal(store, j.Plan.OriginTTY, j.Plan.OriginPIDs, line)
}
