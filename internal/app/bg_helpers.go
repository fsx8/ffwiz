package app

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fsx8/ffwiz/internal/execx"
	"github.com/fsx8/ffwiz/internal/jobs"
)

// isBgKey reports whether msg triggers a background run. Ctrl+G always works
// (including while typing in a filename input); plain 'b' works whenever no
// text input is focused. Not Ctrl+B: that is tmux's prefix key, and tmux is
// common on exactly the servers this feature is for.
func isBgKey(msg tea.KeyMsg, typing bool) bool {
	switch msg.String() {
	case "ctrl+g":
		return true
	case "b":
		return !typing
	default:
		return false
	}
}

func resolveStore(cfg Config) (*jobs.Store, error) {
	if cfg.Store != nil {
		return cfg.Store, nil
	}
	return jobs.Open()
}

// checkOutputConflict returns a user-facing error message if outPath is
// already targeted by a live background job, or "" if clear.
func checkOutputConflict(cfg Config, outPath string) string {
	if cfg.Store == nil || outPath == "" {
		return ""
	}
	if id, conflict := cfg.Store.HasActiveOutputConflict(outPath); conflict {
		return jobs.ConflictError{JobID: id}.Error()
	}
	return ""
}

// checkBatchConflict returns a user-facing error message if dir/format conflicts
// with a live background job, or "" if clear.
func checkBatchConflict(cfg Config, dir, format string) string {
	if cfg.Store == nil || dir == "" {
		return ""
	}
	if id, conflict := cfg.Store.HasActiveBatchConflict(dir, format); conflict {
		return jobs.ConflictError{JobID: id}.Error()
	}
	return ""
}

func startError(err error) string {
	if conflict := (jobs.ConflictError{}); errors.As(err, &conflict) {
		return conflict.Error()
	}
	return "failed to start background job: " + err.Error()
}

// reserveOutput tells other ffwiz processes what a foreground run writes. It only
// fails on a conflict, on purpose: a full disk in the home directory must not
// stop every encode, and without a store there are no background jobs either.
func reserveOutput(cfg Config, plan jobs.Plan) (release func(), err error) {
	if cfg.Store == nil {
		return func() {}, nil
	}
	release, err = cfg.Store.ReserveForeground(plan)
	if conflict := (jobs.ConflictError{}); errors.As(err, &conflict) {
		return nil, conflict
	}
	if err != nil {
		return func() {}, nil
	}
	return release, nil
}

// runForeground runs steps while holding the reservation for their output. The
// reservation covers RunSteps' cleanup of a partial output, which must not hit
// a file somebody else finished.
func runForeground(cfg Config, outPath string, run func() jobs.StepsResult) jobs.StepsResult {
	release, err := reserveOutput(cfg, jobs.Plan{Kind: jobs.KindSingle, OutputPath: outPath})
	if err != nil {
		return jobs.StepsResult{ExitCode: 1, Err: err}
	}
	defer release()
	return run()
}

// launchSingleBackground starts a single-step ffmpeg command as a detached
// background job and returns the confirmation screen push command.
func launchSingleBackground(cfg Config, title, inputPath, outPath string, cmd execx.Cmd, expected time.Duration) (tea.Cmd, string) {
	store, err := resolveStore(cfg)
	if err != nil {
		return nil, "could not open background job store: " + err.Error()
	}
	step := jobs.PlanStep{
		Title:         title,
		Cmd:           cmd,
		Indeterminate: expected == noProgressTotal,
		WritesOutput:  true,
	}
	if expected > 0 {
		step.ExpectedSec = expected.Seconds()
	}
	inLabel := filepath.Base(inputPath)
	if inLabel == "" || inLabel == "." {
		inLabel = title
	}
	plan := jobs.Plan{
		Kind:       jobs.KindSingle,
		Title:      title,
		InputLabel: inLabel,
		OutputPath: outPath,
		WorkDir:    workingDir(),
		Steps:      []jobs.PlanStep{step},
		CopyText:   cmd.String(),
	}
	job, err := jobs.StartJob(store, plan)
	if err != nil {
		return nil, startError(err)
	}
	return push(newBgStartedScreen(cfg, job)), ""
}

// launchSequenceBackground starts a multi-step ffmpeg job (e.g. 2-pass ABR or
// lossless concat join) as a detached background job.
func launchSequenceBackground(cfg Config, title, inputLabel, outPath string, steps []jobs.PlanStep, tempPaths []string, tempFiles map[string]string, copyText string) (tea.Cmd, string) {
	store, err := resolveStore(cfg)
	if err != nil {
		return nil, "could not open background job store: " + err.Error()
	}
	plan := jobs.Plan{
		Kind:       jobs.KindSequence,
		Title:      title,
		InputLabel: inputLabel,
		OutputPath: outPath,
		WorkDir:    workingDir(),
		Steps:      steps,
		TempPaths:  tempPaths,
		TempFiles:  tempFiles,
		CopyText:   copyText,
	}
	job, err := jobs.StartJob(store, plan)
	if err != nil {
		return nil, startError(err)
	}
	return push(newBgStartedScreen(cfg, job)), ""
}

// launchBatchBackground starts a batch conversion as a detached background job.
func launchBatchBackground(cfg Config, bp jobs.BatchPlan) (tea.Cmd, string) {
	store, err := resolveStore(cfg)
	if err != nil {
		return nil, "could not open background job store: " + err.Error()
	}
	dirName := filepath.Base(bp.Dir)
	if dirName == "" || dirName == "." {
		dirName = bp.Dir
	}
	plan := jobs.Plan{
		Kind:       jobs.KindBatch,
		Title:      fmt.Sprintf("Batch convert (%s)", bp.Format),
		InputLabel: dirName,
		OutputPath: bp.Dir,
		WorkDir:    workingDir(),
		Batch:      &bp,
	}
	job, err := jobs.StartJob(store, plan)
	if err != nil {
		return nil, startError(err)
	}
	return push(newBgStartedScreen(cfg, job)), ""
}
