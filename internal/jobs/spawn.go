package jobs

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// WorkerExecutable can be overridden in tests (e.g. a compiled ffwiz binary).
// When empty, os.Executable() is used.
var WorkerExecutable string

// StartJob creates a job record in store and spawns a detached background
// worker, confirming that the worker acquired its lock (or finished cleanly)
// before returning. It returns a ConflictError if a live job already writes to
// the same output.
func StartJob(store *Store, plan Plan) (Job, error) {
	if store == nil {
		return Job{}, errors.New("job store unavailable")
	}
	if plan.WorkDir == "" {
		if cwd, err := os.Getwd(); err == nil {
			plan.WorkDir = cwd
		}
	}
	if plan.OriginTTY == "" {
		plan.OriginTTY = CurrentTTY()
	}
	if len(plan.OriginPIDs) == 0 {
		plan.OriginPIDs = currentOriginPIDs()
	}

	// Held until the worker is alive, because only live jobs count as a
	// conflict: otherwise two submissions at once would both pass the check.
	submit, err := Lock(store.submitLockPath())
	if err != nil {
		return Job{}, err
	}
	defer submit.Unlock()
	if err := store.checkConflict(plan); err != nil {
		return Job{}, err
	}

	job, err := store.CreateJob(plan)
	if err != nil {
		return Job{}, fmt.Errorf("create job: %w", err)
	}
	if err := StartWorker(store, job.Plan.ID); err != nil {
		// Mark failed so the broken launch does not linger as queued.
		st := job.State
		st.Status = StatusFailed
		st.Error = "failed to launch worker: " + err.Error()
		st.FinishedAt = time.Now()
		_ = store.SaveState(st)
		return Job{}, err
	}
	if updated, err := store.GetJob(job.Plan.ID); err == nil {
		return updated, nil
	}
	return job, nil
}

// StartWorker re-executes ffwiz in detached worker mode for jobID and waits
// for launch confirmation (worker holds worker.lock or already reached a
// terminal state).
func StartWorker(store *Store, jobID string) error {
	exe := WorkerExecutable
	if exe == "" {
		var err error
		exe, err = os.Executable()
		if err != nil {
			return fmt.Errorf("resolve executable: %w", err)
		}
	}

	env := withEnv(os.Environ(), EnvStateDir, store.Root())
	env = withEnv(env, EnvConfigDir, ConfigDir())
	cmd, err := startDetachedWorker(exe, []string{"__worker", "--job", jobID}, env)
	if err != nil {
		return fmt.Errorf("start background worker: %w", err)
	}

	exitCh := make(chan error, 1)
	go func() {
		exitCh <- cmd.Wait()
	}()

	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	for {
		if store.IsJobAlive(jobID) {
			return nil
		}
		if st, err := store.LoadState(jobID); err == nil && (st.PID != 0 || st.Status.IsTerminal()) {
			return nil
		}
		select {
		case werr := <-exitCh:
			if st, err := store.LoadState(jobID); err == nil && st.Status.IsTerminal() {
				return nil
			}
			if werr != nil {
				return fmt.Errorf("background worker exited before starting: %w", werr)
			}
			return errors.New("background worker exited before confirming start")
		case <-deadline.C:
			// The job is about to be reported as failed, so it must not start.
			_ = cmd.Process.Kill()
			return errors.New("timed out waiting for background worker to start")
		case <-ticker.C:
		}
	}
}

func withEnv(base []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		if strings.HasPrefix(kv, prefix) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, prefix+val)
}

// buildWorkerCmd constructs an exec.Cmd with stdio attached to os.DevNull.
func buildWorkerCmd(exe string, args, env []string) (*exec.Cmd, *os.File, error) {
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, nil, err
	}
	c := exec.Command(exe, args...)
	c.Env = env
	c.Stdin = devNull
	c.Stdout = devNull
	c.Stderr = devNull
	return c, devNull, nil
}
