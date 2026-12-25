package app

import (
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
		return fmt.Sprintf("output is already targeted by active background job #%s", id)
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
		return fmt.Sprintf("directory/format conflicts with active background job #%s", id)
	}
	return ""
}

// launchSingleBackground starts a single-step ffmpeg command as a detached
// background job and returns the confirmation screen push command.
func launchSingleBackground(cfg Config, title, inputPath, outPath string, cmd execx.Cmd, expected time.Duration) (tea.Cmd, string) {
	if msg := checkOutputConflict(cfg, outPath); msg != "" {
		return nil, msg
	}
	store, err := resolveStore(cfg)
	if err != nil {
		return nil, "could not open background job store: " + err.Error()
	}
	if id, conflict := store.HasActiveOutputConflict(outPath); conflict {
		return nil, fmt.Sprintf("output is already targeted by active background job #%s", id)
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
		return nil, "failed to start background job: " + err.Error()
	}
	return push(newBgStartedScreen(cfg, job)), ""
}

// launchSequenceBackground starts a multi-step ffmpeg job (e.g. 2-pass ABR or
// lossless concat join) as a detached background job.
func launchSequenceBackground(cfg Config, title, inputLabel, outPath string, steps []jobs.PlanStep, tempPaths []string, tempFiles map[string]string, copyText string) (tea.Cmd, string) {
	if msg := checkOutputConflict(cfg, outPath); msg != "" {
		return nil, msg
	}
	store, err := resolveStore(cfg)
	if err != nil {
		return nil, "could not open background job store: " + err.Error()
	}
	if id, conflict := store.HasActiveOutputConflict(outPath); conflict {
		return nil, fmt.Sprintf("output is already targeted by active background job #%s", id)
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
		return nil, "failed to start background job: " + err.Error()
	}
	return push(newBgStartedScreen(cfg, job)), ""
}

// launchBatchBackground starts a batch conversion as a detached background job.
func launchBatchBackground(cfg Config, bp jobs.BatchPlan) (tea.Cmd, string) {
	if msg := checkBatchConflict(cfg, bp.Dir, bp.Format); msg != "" {
		return nil, msg
	}
	store, err := resolveStore(cfg)
	if err != nil {
		return nil, "could not open background job store: " + err.Error()
	}
	if id, conflict := store.HasActiveBatchConflict(bp.Dir, bp.Format); conflict {
		return nil, fmt.Sprintf("directory/format conflicts with active background job #%s", id)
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
		return nil, "failed to start background job: " + err.Error()
	}
	return push(newBgStartedScreen(cfg, job)), ""
}
