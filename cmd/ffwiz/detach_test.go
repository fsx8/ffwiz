package main

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/fsx8/ffwiz/internal/execx"
	"github.com/fsx8/ffwiz/internal/jobs"
)

// TestDetachAndCancelPortable builds the real ffwiz binary and verifies
// detached worker startup, lock confirmation, and cross-platform cancel-file
// termination on Linux, macOS, and Windows without requiring ffmpeg.
func TestDetachAndCancelPortable(t *testing.T) {
	binDir := t.TempDir()
	binName := "ffwiz"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(binDir, binName)
	build := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build ffwiz failed: %v\n%s", err, out)
	}

	stateDir := t.TempDir()
	cfgDir := t.TempDir()
	t.Setenv(jobs.EnvStateDir, stateDir)
	t.Setenv(jobs.EnvConfigDir, cfgDir)
	t.Setenv("FFWIZ_TTY_DIRS", "")

	store, err := jobs.OpenAt(stateDir)
	if err != nil {
		t.Fatalf("OpenAt: %v", err)
	}

	origExe := jobs.WorkerExecutable
	jobs.WorkerExecutable = binPath
	defer func() { jobs.WorkerExecutable = origExe }()

	// Hold slot-0 so the detached worker stays alive in queued state without
	// invoking ffmpeg (works identically on Windows, macOS, and Linux).
	slot0, ok, err := jobs.TryLock(store.QueueSlotLockPath(0))
	if err != nil || !ok {
		t.Fatalf("failed to lock slot-0: %v", err)
	}
	defer slot0.Unlock()

	j, err := jobs.StartJob(store, jobs.Plan{
		Kind:       jobs.KindSingle,
		Title:      "Portable detach test",
		InputLabel: "test.mp4",
		OutputPath: filepath.Join(t.TempDir(), "out.mp4"),
		Steps: []jobs.PlanStep{
			{Title: "step", Cmd: execx.Cmd{Name: "nonexistent-ffmpeg"}},
		},
	})
	if err != nil {
		t.Fatalf("StartJob: %v", err)
	}
	if !store.IsJobAlive(j.Plan.ID) {
		t.Fatal("expected worker lock to be held after StartJob confirmation")
	}

	// Cancel via the request file (exact mechanism used by `ffwiz cancel`).
	if err := store.RequestCancel(j.Plan.ID); err != nil {
		t.Fatalf("RequestCancel: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := store.GetJob(j.Plan.ID)
		if err == nil && cur.State.Status == jobs.StatusCancelled && !cur.Alive {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	cur, _ := store.GetJob(j.Plan.ID)
	t.Fatalf("worker did not cancel cleanly: status=%q alive=%v", cur.State.Status, cur.Alive)
}
