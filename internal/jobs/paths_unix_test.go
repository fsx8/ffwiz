//go:build unix

package jobs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenAtRefusesSharedDirectories(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0o777, 0o770} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenAt(dir); err == nil {
			t.Errorf("mode %o: others could replace the commands of a job", mode)
		}
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenAt(dir); err != nil {
		t.Fatalf("readable by others is fine: %v", err)
	}

	// Somebody else's "jobs" is not used either.
	linked := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(linked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(linked, "jobs")); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenAt(linked); err == nil {
		t.Error("a planted jobs link was accepted")
	}
}

func TestConflictSeesThroughDirectoryLinks(t *testing.T) {
	store, err := OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	target, alias := t.TempDir(), filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	submit := func(p Plan) {
		t.Helper()
		j, err := store.CreateJob(p)
		if err != nil {
			t.Fatal(err)
		}
		lock, ok, err := TryLock(store.WorkerLockPath(j.Plan.ID))
		if err != nil || !ok {
			t.Fatal("could not lock the worker")
		}
		t.Cleanup(func() { _ = lock.Unlock() })
	}
	submit(Plan{Kind: KindSingle, OutputPath: filepath.Join(target, "out.mp4")})
	if _, conflict := store.HasActiveOutputConflict(filepath.Join(alias, "out.mp4")); !conflict {
		t.Error("the same file through a link is a conflict")
	}
	if _, conflict := store.HasActiveBatchConflict(alias, "mp4"); !conflict {
		t.Error("a Batch into the same folder through a link is a conflict")
	}
	submit(Plan{Kind: KindBatch, OutputPath: alias, Batch: &BatchPlan{Dir: alias, Format: "mkv"}})
	if _, conflict := store.HasActiveOutputConflict(filepath.Join(target, "x.mkv")); !conflict {
		t.Error("a file in the folder of a linked Batch is a conflict")
	}
	if _, conflict := store.HasActiveBatchConflict(target, "mkv"); !conflict {
		t.Error("the same Batch folder through a link is a conflict")
	}
}

func TestCreateJobReportsUnreadableJobsDir(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores permissions")
	}
	store, err := OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	jobsDir := filepath.Join(store.Root(), "jobs")
	if err := os.Chmod(jobsDir, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(jobsDir, 0o700)
	if _, err := store.CreateJob(Plan{Kind: KindSingle}); err == nil {
		t.Fatal("expected an error instead of searching for a free ID forever")
	}
}
