package jobs

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/ffprobe"
)

// RunWorker executes the background worker lifecycle for jobID.
// Returns the process exit code.
func RunWorker(store *Store, jobID string) int {
	if store == nil || jobID == "" {
		return 1
	}

	// Acquire the per-job liveness lock for the worker's entire lifetime.
	workerLock, ok, err := TryLock(store.WorkerLockPath(jobID))
	if err != nil || !ok {
		return 0
	}
	defer workerLock.Unlock()

	plan, err := store.LoadPlan(jobID)
	if err != nil {
		return 1
	}

	if plan.WorkDir != "" {
		_ = os.Chdir(plan.WorkDir)
	}

	logFile, _ := OpenBoundedLog(store.LogPath(jobID), MaxJobLogBytes)
	defer logFile.Close()

	var stateMu sync.Mutex
	st, err := store.LoadState(jobID)
	if err != nil {
		st = State{Version: StateVersion, ID: jobID, Status: StatusQueued}
	}
	st.PID = os.Getpid()
	st.StepCount = len(plan.Steps)
	_ = store.SaveState(st)

	var lastFlush time.Time
	flushStateLocked := func(force bool) {
		now := time.Now()
		if !force && now.Sub(lastFlush) < time.Second {
			return
		}
		lastFlush = now
		_ = store.SaveState(st)
	}

	runCtx, cancelRun := context.WithCancel(context.Background())
	defer cancelRun()

	var interruptedBySig atomic.Bool
	var cancelledByReq atomic.Bool

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigCh)
	go func() {
		select {
		case <-sigCh:
			interruptedBySig.Store(true)
			cancelRun()
		case <-runCtx.Done():
		}
	}()

	// Poll the cancel request file while running.
	cancelPollDone := make(chan struct{})
	go func() {
		defer close(cancelPollDone)
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				if store.IsCancelRequested(jobID) {
					cancelledByReq.Store(true)
					cancelRun()
					return
				}
			}
		}
	}()

	// Wait for queue slot in submission order.
	slotLock, queuedCancelled, qerr := AcquireQueueSlot(runCtx, store, jobID, LoadConfig)
	if slotLock != nil {
		defer slotLock.Unlock()
	}

	cleanupPlanTemps := func() {
		for _, tp := range plan.TempPaths {
			if tp != "" {
				_ = os.RemoveAll(tp)
			}
		}
	}

	if queuedCancelled || cancelledByReq.Load() {
		cleanupPlanTemps()
		stateMu.Lock()
		st.Status = StatusCancelled
		st.FinishedAt = time.Now()
		flushStateLocked(true)
		stateMu.Unlock()
		return 0
	}
	if qerr != nil || interruptedBySig.Load() {
		cleanupPlanTemps()
		stateMu.Lock()
		st.Status = StatusInterrupted
		st.Error = "interrupted by signal"
		st.FinishedAt = time.Now()
		flushStateLocked(true)
		stateMu.Unlock()
		return 0
	}

	startedAt := time.Now()
	stateMu.Lock()
	st.Status = StatusRunning
	st.StartedAt = startedAt
	flushStateLocked(true)
	stateMu.Unlock()

	runner := execx.NewWithOptions(execx.Options{
		KillOnParentDeath: true,
		HideWindow:        true,
		Dir:               plan.WorkDir,
		OnStart: func(pid int) {
			startTime := processStartTime(pid)
			stateMu.Lock()
			st.ChildPID = pid
			st.ChildStartTime = startTime
			flushStateLocked(true)
			stateMu.Unlock()
		},
	})
	prober := ffprobe.NewCached(ffprobe.New(runner))

	if plan.Kind == KindBatch && plan.Batch != nil {
		logFile.Printf("=== Batch conversion: dir=%s format=%s", plan.Batch.Dir, plan.Batch.Format)
		res := RunBatch(runCtx, runner, prober, *plan.Batch, BatchRunOptions{
			UseTempOutput: true,
			JobID:         jobID,
			OnLog: func(line string) {
				logFile.WriteLine(line)
			},
			OnTempOutput: func(p string) {
				stateMu.Lock()
				st.TempOutputPath = p
				flushStateLocked(true)
				stateMu.Unlock()
			},
			OnProgress: func(bp BatchProgress) {
				stateMu.Lock()
				if bp.Name != "" {
					st.BatchFile = bp.Name
				}
				if bp.Idx > 0 {
					st.BatchIndex = bp.Idx
				}
				if bp.Total > 0 {
					st.BatchTotal = bp.Total
				}
				st.BatchStage = bp.Stage
				st.Progress = bp.Pct
				st.Speed = bp.Speed
				if bp.Total > 0 {
					doneFrac := (float64(bp.Completed) + bp.Pct) / float64(bp.Total)
					elapsed := time.Since(startedAt)
					if doneFrac > 0.02 && elapsed > 2*time.Second {
						eta := time.Duration(float64(elapsed) / doneFrac * (1 - doneFrac))
						st.ETASec = eta.Seconds()
					}
				}
				flushStateLocked(false)
				stateMu.Unlock()
			},
		})
		stateMu.Lock()
		st.ChildPID = 0
		st.ChildStartTime = 0
		st.TempOutputPath = ""
		st.BatchOK = res.OK
		st.BatchFail = res.Fail
		st.BatchSkipped = res.Skipped
		st.BatchWarned = res.Warned
		st.FinishedAt = time.Now()
		st.Summary = fmt.Sprintf("OK: %d  Failed: %d  Skipped: %d", res.OK, res.Fail, res.Skipped)
		switch {
		case interruptedBySig.Load():
			st.Status = StatusInterrupted
			st.Error = "interrupted by signal"
		case cancelledByReq.Load() || res.Cancelled:
			st.Status = StatusCancelled
		case res.Err != nil:
			st.Status = StatusFailed
			st.Error = res.Err.Error()
		case res.Fail > 0 && res.OK == 0:
			st.Status = StatusFailed
			st.Error = fmt.Sprintf("%d file(s) failed", res.Fail)
		default:
			st.Status = StatusDone
			st.Progress = 1
			st.ETASec = 0
		}
		flushStateLocked(true)
		finalState := st
		stateMu.Unlock()

		finishNotification(store, Job{Plan: plan, State: finalState})
		return 0
	}

	// Single or Sequence job.
	var tracker ffx.ProgressTracker
	var stepStartedAt time.Time
	var stepExpected time.Duration
	var stepIndeterminate bool

	res := RunSteps(runCtx, runner, plan.Steps, StepsRunOptions{
		UseTempOutput: true,
		JobID:         jobID,
		FinalOutput:   plan.OutputPath,
		TempPaths:     plan.TempPaths,
		OnStepStart: func(idx int, step PlanStep) {
			logFile.Printf("=== %s: %s", step.Title, step.Cmd.String())
			stateMu.Lock()
			tracker = ffx.ProgressTracker{}
			stepStartedAt = time.Now()
			stepExpected = time.Duration(step.ExpectedSec * float64(time.Second))
			stepIndeterminate = step.Indeterminate
			st.StepIndex = idx
			st.StepCount = len(plan.Steps)
			st.StepTitle = step.Title
			st.ExpectedSec = step.ExpectedSec
			st.Progress = 0
			st.OutTimeSec = 0
			st.Speed = 0
			st.ETASec = 0
			flushStateLocked(true)
			stateMu.Unlock()
		},
		OnTempOutput: func(p string) {
			stateMu.Lock()
			st.TempOutputPath = p
			flushStateLocked(true)
			stateMu.Unlock()
		},
		OnProgress: func(line string) {
			stateMu.Lock()
			if s, ok := tracker.Observe(line); ok {
				st.OutTimeSec = s.OutTime.Seconds()
				st.Speed = s.Speed
				if !stepIndeterminate && stepExpected > 0 {
					pct := s.Percent(stepExpected)
					st.Progress = pct
					elapsed := time.Since(stepStartedAt)
					if pct > 0.03 && elapsed > 2*time.Second {
						eta := time.Duration(float64(elapsed) / pct * (1 - pct))
						st.ETASec = eta.Seconds()
					}
				}
				flushStateLocked(false)
			}
			stateMu.Unlock()
		},
		OnStderr: func(line string) {
			if line != "" {
				logFile.WriteLine(line)
			}
		},
	})

	stateMu.Lock()
	st.ChildPID = 0
	st.ChildStartTime = 0
	st.TempOutputPath = ""
	st.ExitCode = res.ExitCode
	st.FinishedAt = time.Now()
	switch {
	case interruptedBySig.Load():
		st.Status = StatusInterrupted
		st.Error = "interrupted by signal"
	case cancelledByReq.Load():
		st.Status = StatusCancelled
	case res.Err != nil:
		st.Status = StatusFailed
		st.Error = res.Err.Error()
	default:
		st.Status = StatusDone
		st.Progress = 1
		st.ETASec = 0
	}
	flushStateLocked(true)
	finalState := st
	stateMu.Unlock()

	finishNotification(store, Job{Plan: plan, State: finalState})
	return 0
}

func finishNotification(store *Store, j Job) {
	if j.State.Status == StatusCancelled || j.State.Status == StatusInterrupted {
		return
	}
	cfg := LoadConfig()
	if DeliverCompletionNotice(store, j, cfg) {
		_ = store.MarkNotified(j.Plan.ID)
	}
}
