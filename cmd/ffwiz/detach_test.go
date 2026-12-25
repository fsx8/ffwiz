package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/fsx8/ffwiz/internal/execx"
	"github.com/fsx8/ffwiz/internal/jobs"
)

// envChildLock makes this test binary act as an ffmpeg that runs until it is
// killed. It holds the named lock, which shows on every OS whether it lives.
const envChildLock = "FFWIZ_TEST_CHILD_LOCK"

func TestMain(m *testing.M) {
	if path := os.Getenv(envChildLock); path != "" {
		lock, ok, err := jobs.TryLock(path)
		if err != nil || !ok {
			os.Exit(3)
		}
		time.Sleep(2 * time.Minute)
		runtime.KeepAlive(lock) // a collected file would release it early
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for: %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestDetachAndCancelPortable runs the real ffwiz binary as a detached worker
// on Linux, macOS, and Windows, without ffmpeg: a stand-in takes its place.
func TestDetachAndCancelPortable(t *testing.T) {
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	binDir := t.TempDir()
	binPath := filepath.Join(binDir, "ffwiz"+ext)
	build := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build ffwiz failed: %v\n%s", err, out)
	}
	fakeFFmpeg := filepath.Join(binDir, "ffmpeg"+ext) // macOS cleanup checks the name
	copyTestBinary(t, fakeFFmpeg)

	origExe := jobs.WorkerExecutable
	jobs.WorkerExecutable = binPath
	defer func() { jobs.WorkerExecutable = origExe }()

	setup := func(t *testing.T) (*jobs.Store, jobs.Plan, string) {
		stateDir := filepath.Join(t.TempDir(), "state")
		childLock := filepath.Join(t.TempDir(), "child.lock")
		t.Setenv(jobs.EnvStateDir, stateDir)
		t.Setenv(jobs.EnvConfigDir, t.TempDir())
		t.Setenv("FFWIZ_TTY_DIRS", "")
		t.Setenv(envChildLock, childLock)
		store, err := jobs.OpenAt(stateDir)
		if err != nil {
			t.Fatalf("OpenAt: %v", err)
		}
		return store, jobs.Plan{
			Kind:       jobs.KindSingle,
			Title:      "Portable detach test",
			InputLabel: "test.mp4",
			OutputPath: filepath.Join(t.TempDir(), "out.mp4"),
			Steps:      []jobs.PlanStep{{Title: "step", Cmd: execx.Cmd{Name: fakeFFmpeg}}},
		}, childLock
	}
	start := func(t *testing.T, store *jobs.Store, plan jobs.Plan) string {
		j, err := jobs.StartJob(store, plan)
		if err != nil {
			t.Fatalf("StartJob: %v", err)
		}
		id := j.Plan.ID
		t.Cleanup(func() { // Windows cannot delete files in use
			_ = store.RequestCancel(id)
			waitUntil(t, "worker exit", func() bool { return !store.IsJobAlive(id) })
		})
		if !store.IsJobAlive(id) {
			t.Fatal("expected worker lock to be held after StartJob confirmation")
		}
		return id
	}
	hasStatus := func(store *jobs.Store, id string, want jobs.JobStatus) func() bool {
		return func() bool {
			cur, err := store.GetJob(id)
			return err == nil && cur.State.Status == want && !cur.Alive
		}
	}

	t.Run("cancel queued", func(t *testing.T) {
		store, plan, childLock := setup(t)
		slot0, ok, err := jobs.TryLock(store.QueueSlotLockPath(0))
		if err != nil || !ok {
			t.Fatalf("failed to lock slot-0: %v", err)
		}
		defer slot0.Unlock()
		id := start(t, store, plan)
		if err := store.RequestCancel(id); err != nil {
			t.Fatalf("RequestCancel: %v", err)
		}
		waitUntil(t, "cancelled status", hasStatus(store, id, jobs.StatusCancelled))
		if _, err := os.Stat(childLock); !os.IsNotExist(err) {
			t.Fatal("a cancelled queued job must not start its command")
		}
	})

	t.Run("cancel running", func(t *testing.T) {
		store, plan, childLock := setup(t)
		id := start(t, store, plan)
		waitUntil(t, "running child", func() bool { return jobs.IsLocked(childLock) })
		if err := store.RequestCancel(id); err != nil {
			t.Fatalf("RequestCancel: %v", err)
		}
		waitUntil(t, "cancelled status", hasStatus(store, id, jobs.StatusCancelled))
		if jobs.IsLocked(childLock) {
			t.Fatal("the command outlived its cancelled job")
		}
	})

	t.Run("same output submitted twice", func(t *testing.T) {
		store, plan, _ := setup(t)
		type result struct {
			job jobs.Job
			err error
		}
		results := make(chan result, 4)
		for range cap(results) {
			go func() {
				j, err := jobs.StartJob(store, plan)
				results <- result{j, err}
			}()
		}
		started := 0
		for range cap(results) {
			r := <-results
			if r.err == nil {
				started++
				t.Cleanup(func() {
					_ = store.RequestCancel(r.job.Plan.ID)
					waitUntil(t, "worker exit", func() bool { return !store.IsJobAlive(r.job.Plan.ID) })
				})
			} else if conflict := (jobs.ConflictError{}); !errors.As(r.err, &conflict) {
				t.Errorf("unexpected error: %v", r.err)
			}
		}
		if started != 1 {
			t.Fatalf("%d jobs write to the same file, want 1", started)
		}
	})

	t.Run("worker killed", func(t *testing.T) {
		store, plan, childLock := setup(t)
		id := start(t, store, plan)
		waitUntil(t, "running child", func() bool {
			st, err := store.LoadState(id)
			return err == nil && len(st.Children) == 1 && jobs.IsLocked(childLock)
		})
		st, err := store.LoadState(id)
		if err != nil {
			t.Fatal(err)
		}
		worker, err := os.FindProcess(st.PID)
		if err != nil {
			t.Fatal(err)
		}
		if err := worker.Kill(); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, "interrupted status", func() bool {
			_, _ = store.Sweep()
			return hasStatus(store, id, jobs.StatusInterrupted)()
		})
		waitUntil(t, "child exit", func() bool { return !jobs.IsLocked(childLock) })
	})
}

func copyTestBinary(t *testing.T, dst string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}
