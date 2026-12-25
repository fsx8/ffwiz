package jobs

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Store manages background job state under a private (0700) state directory.
type Store struct {
	root string
}

// Open opens the default state directory.
func Open() (*Store, error) {
	return OpenAt(StateDir())
}

// OpenAt opens a Store rooted at dir, creating it with 0700 permissions. It
// refuses a directory other users can write to: its plans are commands we run.
func OpenAt(dir string) (*Store, error) {
	// Workers change their directory, so a relative path would not stay valid.
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	check := checkOwnDir
	if dir == tempFallbackDir("state") {
		check = checkPrivateDir
	}
	if err := check(dir); err != nil {
		return nil, err
	}
	for _, name := range []string{"jobs", "queue", "tui", "foreground"} {
		sub := filepath.Join(dir, name)
		if err := os.MkdirAll(sub, 0o700); err != nil {
			return nil, err
		}
		if err := checkPrivateDir(sub); err != nil {
			return nil, err
		}
	}
	return &Store{root: dir}, nil
}

func (s *Store) Root() string { return s.root }

func (s *Store) JobDir(id string) string {
	return filepath.Join(s.root, "jobs", id)
}

func (s *Store) PlanPath(id string) string {
	return filepath.Join(s.JobDir(id), "plan.json")
}

func (s *Store) StatePath(id string) string {
	return filepath.Join(s.JobDir(id), "state.json")
}

func (s *Store) WorkerLockPath(id string) string {
	return filepath.Join(s.JobDir(id), "worker.lock")
}

func (s *Store) CancelPath(id string) string {
	return filepath.Join(s.JobDir(id), "cancel")
}

func (s *Store) StartNowPath(id string) string {
	return filepath.Join(s.JobDir(id), "start_now")
}

func (s *Store) LogPath(id string) string {
	return filepath.Join(s.JobDir(id), "ffmpeg.log")
}

func (s *Store) QueueSlotLockPath(slot int) string {
	return filepath.Join(s.root, "queue", fmt.Sprintf("slot-%d.lock", slot))
}

func (s *Store) submitLockPath() string { return filepath.Join(s.root, "submit.lock") }

func (s *Store) tuiLockPath(tty string) string {
	h := sha256.Sum256([]byte(tty))
	return filepath.Join(s.root, "tui", hex.EncodeToString(h[:8])+".lock")
}

// AcquireTUI marks tty as hosting an active ffwiz TUI so background workers
// do not write completion lines directly over it.
func (s *Store) AcquireTUI(tty string) (*FileLock, error) {
	if tty == "" {
		return nil, nil
	}
	lock, ok, err := tryLockWait(s.tuiLockPath(tty))
	if err != nil || !ok {
		return nil, err
	}
	return lock, nil
}

// HasActiveTUI reports whether a ffwiz TUI is currently running on tty.
func (s *Store) HasActiveTUI(tty string) bool {
	if tty == "" {
		return false
	}
	return IsLocked(s.tuiLockPath(tty))
}

func (s *Store) nextID() (string, error) {
	lock, err := Lock(filepath.Join(s.root, "id.lock"))
	if err != nil {
		return "", err
	}
	defer lock.Unlock()

	counterPath := filepath.Join(s.root, "next_id")
	next := 1
	if data, err := os.ReadFile(counterPath); err == nil {
		if v, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && v >= 1 {
			next = v
		}
	}
	// Avoid colliding with an existing directory if next_id was ever reset.
	for {
		if _, err := os.Stat(s.JobDir(strconv.Itoa(next))); errors.Is(err, os.ErrNotExist) {
			break
		} else if err != nil {
			return "", err
		}
		next++
	}
	if err := AtomicWriteFile(counterPath, []byte(strconv.Itoa(next+1)+"\n"), 0o600); err != nil {
		return "", err
	}
	return strconv.Itoa(next), nil
}

// CreateJob allocates an ID, creates the private 0700 job directory, writes
// plan.json and initial queued state.json, and prunes old finished history.
func (s *Store) CreateJob(plan Plan) (Job, error) {
	id, err := s.nextID()
	if err != nil {
		return Job{}, err
	}
	now := time.Now()
	plan.Version = PlanVersion
	plan.ID = id
	plan.TempTag = id + "-" + strings.ToLower(rand.Text()[:8])
	if plan.SubmittedAt.IsZero() {
		plan.SubmittedAt = now
	}
	jobDir := s.JobDir(id)
	if err := os.MkdirAll(jobDir, 0o700); err != nil {
		return Job{}, err
	}
	planBytes, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return Job{}, err
	}
	planBytes = append(planBytes, '\n')
	if err := AtomicWriteFile(s.PlanPath(id), planBytes, 0o600); err != nil {
		return Job{}, err
	}
	syncFile(s.PlanPath(id))
	st := State{
		Version:   StateVersion,
		ID:        id,
		Status:    StatusQueued,
		StepCount: len(plan.Steps),
		UpdatedAt: now,
	}
	if err := s.SaveState(st); err != nil {
		return Job{}, err
	}
	_ = s.PruneHistory(MaxHistory)
	return Job{Plan: plan, State: st}, nil
}

func (s *Store) LoadPlan(id string) (Plan, error) {
	data, err := os.ReadFile(s.PlanPath(id))
	if err != nil {
		return Plan{}, err
	}
	var p Plan
	if err := json.Unmarshal(data, &p); err != nil {
		return Plan{}, err
	}
	return p, nil
}

func (s *Store) LoadState(id string) (State, error) {
	data, err := os.ReadFile(s.StatePath(id))
	if err != nil {
		return State{}, err
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		// A power cut can leave the file empty. Treat the job as one that was
		// running, so that Sweep still cleans up after it.
		return State{Version: StateVersion, ID: id, Status: StatusRunning}, nil
	}
	return st, nil
}

func (s *Store) SaveState(st State) error {
	st.Version = StateVersion
	st.UpdatedAt = time.Now()
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return AtomicWriteFile(s.StatePath(st.ID), data, 0o600)
}

// IsJobAlive reports whether the worker for id currently holds its OS file lock.
func (s *Store) IsJobAlive(id string) bool {
	return IsLocked(s.WorkerLockPath(id))
}

func (s *Store) GetJob(id string) (Job, error) {
	p, err := s.LoadPlan(id)
	if err != nil {
		return Job{}, err
	}
	// Liveness first: the state of a worker that is already gone is final,
	// while one read before it exits may miss its last write.
	alive := s.IsJobAlive(id)
	st, err := s.LoadState(id)
	if err != nil {
		return Job{}, err
	}
	return Job{Plan: p, State: st, Alive: alive}, nil
}

// ListJobs returns all jobs sorted newest-first (descending numeric ID,
// falling back to SubmittedAt).
func (s *Store) ListJobs() ([]Job, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, "jobs"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	jobs := make([]Job, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		j, err := s.GetJob(e.Name())
		if err != nil {
			continue
		}
		jobs = append(jobs, j)
	}
	slices.SortFunc(jobs, func(a, b Job) int {
		ai, aok := strconv.Atoi(a.Plan.ID)
		bi, bok := strconv.Atoi(b.Plan.ID)
		if aok == nil && bok == nil && ai != bi {
			if ai > bi {
				return -1
			}
			return 1
		}
		if a.Plan.SubmittedAt.After(b.Plan.SubmittedAt) {
			return -1
		}
		if a.Plan.SubmittedAt.Before(b.Plan.SubmittedAt) {
			return 1
		}
		return strings.Compare(b.Plan.ID, a.Plan.ID)
	})
	return jobs, nil
}

// ActiveJobs returns jobs whose worker lock is currently held and whose
// state is queued or running.
func (s *Store) ActiveJobs() ([]Job, error) {
	all, err := s.ListJobs()
	if err != nil {
		return nil, err
	}
	var out []Job
	for _, j := range all {
		if j.Alive && j.State.Status.IsActive() {
			out = append(out, j)
		}
	}
	return out, nil
}

// HasActiveOutputConflict reports whether a live job or a foreground run (ID "")
// writes to outPath.
func (s *Store) HasActiveOutputConflict(outPath string) (string, bool) {
	norm := NormalizePath(outPath)
	if norm == "" {
		return "", false
	}
	for _, p := range s.livePlans() {
		if p.OutputPath != "" && NormalizePath(p.OutputPath) == norm {
			return p.ID, true
		}
		if p.Kind == KindBatch && p.Batch != nil {
			batchDir := normalizeDir(p.Batch.Dir)
			if batchDir != "" && filepath.Dir(norm) == batchDir {
				// Any file in the same directory with the batch's target
				// extension could collide with the running batch.
				if strings.EqualFold(strings.TrimPrefix(filepath.Ext(outPath), "."), p.Batch.Format) {
					return p.ID, true
				}
			}
		}
	}
	return "", false
}

// HasActiveBatchConflict reports whether a live job or a foreground run (ID "")
// writes files of this format into dir.
func (s *Store) HasActiveBatchConflict(dir, format string) (string, bool) {
	normDir := normalizeDir(dir)
	if normDir == "" {
		return "", false
	}
	for _, p := range s.livePlans() {
		if p.Kind == KindBatch && p.Batch != nil {
			if normalizeDir(p.Batch.Dir) == normDir && strings.EqualFold(p.Batch.Format, format) {
				return p.ID, true
			}
		} else if p.OutputPath != "" {
			if filepath.Dir(NormalizePath(p.OutputPath)) == normDir &&
				strings.EqualFold(strings.TrimPrefix(filepath.Ext(p.OutputPath), "."), format) {
				return p.ID, true
			}
		}
	}
	return "", false
}

// ConflictError reports that something already writes to the same output: a live
// job, or without a JobID a foreground run.
type ConflictError struct{ JobID string }

func (e ConflictError) Error() string {
	if e.JobID == "" {
		return "output is already being written by another ffwiz window"
	}
	return fmt.Sprintf("output is already targeted by active background job #%s", e.JobID)
}

func (s *Store) checkConflict(plan Plan) error {
	id, conflict := "", false
	if plan.Batch != nil {
		id, conflict = s.HasActiveBatchConflict(plan.Batch.Dir, plan.Batch.Format)
	} else {
		id, conflict = s.HasActiveOutputConflict(plan.OutputPath)
	}
	if conflict {
		return ConflictError{JobID: id}
	}
	return nil
}

// RequestCancel creates the cancel request file polled by the worker.
func (s *Store) RequestCancel(id string) error {
	if _, err := os.Stat(s.JobDir(id)); err != nil {
		return err
	}
	return AtomicWriteFile(s.CancelPath(id), []byte("cancel\n"), 0o600)
}

// IsCancelRequested reports whether cancellation was requested for id.
func (s *Store) IsCancelRequested(id string) bool {
	_, err := os.Stat(s.CancelPath(id))
	return err == nil
}

// RequestStartNow creates the start_now request file polled by a queued worker.
func (s *Store) RequestStartNow(id string) error {
	if _, err := os.Stat(s.JobDir(id)); err != nil {
		return err
	}
	return AtomicWriteFile(s.StartNowPath(id), []byte("start_now\n"), 0o600)
}

// IsStartNowRequested reports whether immediate start was requested for id.
func (s *Store) IsStartNowRequested(id string) bool {
	_, err := os.Stat(s.StartNowPath(id))
	return err == nil
}

// MarkNotified marks a finished job as having delivered its notice.
func (s *Store) MarkNotified(id string) error {
	st, err := s.LoadState(id)
	if err != nil {
		return err
	}
	if st.Notified {
		return nil
	}
	st.Notified = true
	return s.SaveState(st)
}

// UnnotifiedFinished returns terminal jobs whose completion/interruption notice
// has not yet been delivered. A worker that is still alive is about to print
// the line itself.
func (s *Store) UnnotifiedFinished() ([]Job, error) {
	all, err := s.ListJobs()
	if err != nil {
		return nil, err
	}
	var out []Job
	for _, j := range all {
		if j.State.Status.IsTerminal() && !j.Alive && !j.State.Notified && j.State.Status != StatusCancelled {
			out = append(out, j)
		}
	}
	// Oldest first so notices print in chronological order.
	slices.Reverse(out)
	return out, nil
}

// Sweep checks for jobs whose state says running or queued while their worker
// lock is free (indicating a crash, SIGKILL, or reboot). It marks them
// interrupted, cleans up temporary outputs and temp files, handles macOS
// orphan verification, and returns the newly interrupted jobs.
func (s *Store) Sweep() ([]Job, error) {
	all, err := s.ListJobs()
	if err != nil {
		return nil, err
	}
	var interrupted []Job
	for _, j := range all {
		if !j.State.Status.IsActive() || j.Alive {
			continue
		}
		// Not dead but still starting: StartJob holds the lock until the worker
		// is alive. The grace period covers a launcher that was killed meanwhile.
		if j.State.Status == StatusQueued && j.State.PID == 0 &&
			(IsLocked(s.submitLockPath()) || time.Since(j.Plan.SubmittedAt) < 5*time.Second) {
			continue
		}
		if st, ok := s.closeDeadJob(j.Plan, StatusInterrupted, "interrupted (worker exited unexpectedly)"); ok {
			j.State = st
			interrupted = append(interrupted, j)
		}
	}
	return interrupted, nil
}

// closeDeadJob gives an active job without a worker a final status and removes
// what the worker left behind. It reports false if the job is not dead after all.
func (s *Store) closeDeadJob(plan Plan, status JobStatus, reason string) (State, bool) {
	// Held so that a late worker cannot start meanwhile.
	lock, ok, err := tryLockWait(s.WorkerLockPath(plan.ID))
	if err != nil || !ok {
		return State{}, false
	}
	defer lock.Unlock()
	st, err := s.LoadState(plan.ID) // again, now under the lock
	if err != nil || !st.Status.IsActive() {
		return State{}, false
	}
	for _, c := range st.Children {
		verifyAndKillOrphan(c.PID, c.StartTime)
	}
	for _, tp := range st.TempOutputs {
		_ = os.Remove(tp)
	}
	if plan.Kind != KindBatch && plan.OutputPath != "" {
		_ = os.Remove(TempOutputPath(plan.TempTag, plan.OutputPath))
	}
	removeAll(plan.TempPaths)
	st.Children, st.TempOutputs = nil, nil
	st.Status = status
	st.FinishedAt = time.Now()
	if st.Error == "" {
		st.Error = reason
	}
	_ = s.SaveState(st)
	return st, true
}

// PruneHistory removes the oldest finished job directories when more than
// maxKeep terminal jobs exist. Active jobs are never pruned.
func (s *Store) PruneHistory(maxKeep int) error {
	if maxKeep < 1 {
		return nil
	}
	all, err := s.ListJobs()
	if err != nil {
		return err
	}
	var finished []Job
	for _, j := range all {
		if j.State.Status.IsTerminal() && !j.Alive {
			finished = append(finished, j)
		}
	}
	if len(finished) <= maxKeep {
		return nil
	}
	// ListJobs returns newest first, so finished[maxKeep:] are the oldest.
	for _, j := range finished[maxKeep:] {
		_ = os.RemoveAll(s.JobDir(j.Plan.ID))
	}
	return nil
}

// ReadLog returns the full contents of a job's log file.
func (s *Store) ReadLog(id string) (string, error) {
	data, err := os.ReadFile(s.LogPath(id))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// ReadLogTail returns up to maxLines trailing lines of a job's log file.
func (s *Store) ReadLogTail(id string, maxLines int) ([]string, error) {
	data, err := os.ReadFile(s.LogPath(id))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	raw := strings.TrimRight(string(data), "\r\n")
	if raw == "" {
		return nil, nil
	}
	lines := strings.Split(raw, "\n")
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return lines, nil
}
