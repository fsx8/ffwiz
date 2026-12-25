package jobs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// ReserveForeground announces a foreground run to other ffwiz processes, so that
// none of them starts writing to the same output meanwhile. It returns a
// ConflictError if one already does. Only the output fields of plan matter.
//
// Like a job, the reservation lives as long as its lock: it cannot outlast a
// crash.
func (s *Store) ReserveForeground(plan Plan) (release func(), err error) {
	submit, err := Lock(s.submitLockPath())
	if err != nil {
		return nil, err
	}
	defer submit.Unlock()
	s.dropDeadReservations()
	if err := s.checkConflict(plan); err != nil {
		return nil, err
	}

	// Read by processes with another working directory.
	out := Plan{Kind: plan.Kind, OutputPath: absPath(plan.OutputPath)}
	if plan.Batch != nil {
		out.Batch = &BatchPlan{Dir: absPath(plan.Batch.Dir), Format: plan.Batch.Format}
	}
	data, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(s.foregroundDir(), "*.lock")
	if err != nil {
		return nil, err
	}
	path := f.Name()
	_ = f.Close()
	remove := func() {
		_ = os.Remove(reservedPlanPath(path))
		_ = os.Remove(path)
	}
	lock, ok, err := tryLockWait(path)
	if err == nil && !ok {
		err = os.ErrDeadlineExceeded
	}
	if err == nil {
		err = AtomicWriteFile(reservedPlanPath(path), data, 0o600)
	}
	if err != nil {
		_ = lock.Unlock()
		remove()
		return nil, err
	}
	return func() {
		_ = lock.Unlock()
		remove()
	}, nil
}

func (s *Store) foregroundDir() string { return filepath.Join(s.root, "foreground") }

// reservedPlanPath is a separate file: Windows does not let others read a
// locked one.
func reservedPlanPath(lockPath string) string {
	return strings.TrimSuffix(lockPath, ".lock") + ".json"
}

// reservationLocks does not use filepath.Glob, which would misread a state
// directory with brackets in its name.
func (s *Store) reservationLocks() []string {
	var locks []string
	entries, _ := os.ReadDir(s.foregroundDir())
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".lock") {
			locks = append(locks, filepath.Join(s.foregroundDir(), e.Name()))
		}
	}
	return locks
}

// livePlans returns what live jobs and foreground runs are writing.
func (s *Store) livePlans() []Plan {
	var plans []Plan
	active, _ := s.ActiveJobs()
	for _, j := range active {
		plans = append(plans, j.Plan)
	}
	for _, path := range s.reservationLocks() {
		if !IsLocked(path) {
			continue
		}
		var p Plan
		if data, err := os.ReadFile(reservedPlanPath(path)); err == nil && json.Unmarshal(data, &p) == nil {
			plans = append(plans, p)
		}
	}
	return plans
}

// dropDeadReservations removes what crashed runs left behind. The caller holds
// the submit lock, so no reservation is being made.
func (s *Store) dropDeadReservations() {
	for _, path := range s.reservationLocks() {
		if !IsLocked(path) {
			_ = os.Remove(reservedPlanPath(path))
			_ = os.Remove(path)
		}
	}
}
