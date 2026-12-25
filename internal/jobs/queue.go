package jobs

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
)

// QueuePosition returns the 0-based position of jobID among all currently
// alive queued jobs in submission order, or -1 if not queued.
func QueuePosition(all []Job, jobID string) int {
	var queued []Job
	for _, j := range all {
		if j.State.Status == StatusQueued && j.Alive {
			queued = append(queued, j)
		}
	}
	slices.SortFunc(queued, compareSubmissionOrder)
	for i, j := range queued {
		if j.Plan.ID == jobID {
			return i
		}
	}
	return -1
}

func compareSubmissionOrder(a, b Job) int {
	if a.Plan.SubmittedAt.Before(b.Plan.SubmittedAt) {
		return -1
	}
	if a.Plan.SubmittedAt.After(b.Plan.SubmittedAt) {
		return 1
	}
	ai, aok := strconv.Atoi(a.Plan.ID)
	bi, bok := strconv.Atoi(b.Plan.ID)
	if aok == nil && bok == nil && ai != bi {
		if ai < bi {
			return -1
		}
		return 1
	}
	return strings.Compare(a.Plan.ID, b.Plan.ID)
}

// AcquireQueueSlot blocks until jobID is next in submission order and acquires
// a concurrency slot lock (or start_now is requested). Dead waiters whose
// worker.lock is free are ignored automatically. Returns (lock, false, nil)
// when ready to run (lock may be nil if bypassed via start_now), (nil, true, nil)
// if cancelled while queued, or (nil, false, err) if ctx is cancelled.
func AcquireQueueSlot(ctx context.Context, store *Store, jobID string, loadCfg func() Config) (*FileLock, bool, error) {
	if loadCfg == nil {
		loadCfg = LoadConfig
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if store.IsCancelRequested(jobID) {
			return nil, true, nil
		}
		if store.IsStartNowRequested(jobID) {
			return nil, false, nil
		}

		limit := clampConcurrency(loadCfg().Concurrency)

		all, err := store.ListJobs()
		if err == nil {
			pos := QueuePosition(all, jobID)
			if pos >= 0 {
				used := 0
				// All slots: after the limit was lowered, running jobs may
				// still hold higher ones.
				for i := range MaxConcurrency {
					if IsLocked(store.QueueSlotLockPath(i)) {
						used++
					}
				}
				free := limit - used
				if pos < free {
					for i := 0; i < limit; i++ {
						lock, ok, lerr := TryLock(store.QueueSlotLockPath(i))
						if lerr == nil && ok {
							return lock, false, nil
						}
					}
				}
			}
		}

		timer := time.NewTimer(150 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, false, ctx.Err()
		case <-timer.C:
		}
	}
}
