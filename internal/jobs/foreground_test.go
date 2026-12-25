package jobs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/fsx8/ffwiz/internal/execx"
)

func TestForegroundRunReservesItsOutput(t *testing.T) {
	store, err := OpenAt(filepath.Join(t.TempDir(), "state[1]")) // not a glob
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out := Plan{Kind: KindSingle, OutputPath: filepath.Join(dir, "out.mp4")}
	batch := func(format string) Plan {
		return Plan{Kind: KindBatch, Batch: &BatchPlan{Dir: dir, Format: format}}
	}
	isConflict := func(err error) bool {
		conflict := ConflictError{}
		return errors.As(err, &conflict) && conflict.JobID == ""
	}

	release, err := store.ReserveForeground(out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := StartJob(store, out); !isConflict(err) {
		t.Fatalf("a job started writing to the file of a foreground run: %v", err)
	}
	if _, err := store.ReserveForeground(batch("mp4")); !isConflict(err) {
		t.Fatalf("a Batch started in the folder of that file: %v", err)
	}
	release()

	release, err = store.ReserveForeground(batch("mp4"))
	if err != nil {
		t.Fatalf("still reserved after the run: %v", err)
	}
	if _, err := store.ReserveForeground(out); !isConflict(err) {
		t.Fatalf("a run started in the folder of a Batch: %v", err)
	}
	other, err := store.ReserveForeground(batch("mkv"))
	if err != nil {
		t.Fatalf("another format is no conflict: %v", err)
	}
	other()
	release()
	if left, _ := os.ReadDir(store.foregroundDir()); len(left) != 0 {
		t.Fatalf("%d files left behind", len(left))
	}

	// A crashed run holds no lock.
	dead := filepath.Join(store.foregroundDir(), "1.lock")
	for path, data := range map[string]string{dead: "", reservedPlanPath(dead): `{"output_path":"` + filepath.ToSlash(out.OutputPath) + `"}`} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	release, err = store.ReserveForeground(out)
	if err != nil {
		t.Fatalf("blocked by a crashed run: %v", err)
	}
	release()
}

type stepRunner struct {
	execx.Runner
	run func() (int, error)
}

func (r stepRunner) RunStreaming(context.Context, execx.Cmd, func(string), func(string)) (int, error) {
	return r.run()
}

func TestRunStepsRemovesOnlyItsOwnPartialOutput(t *testing.T) {
	failed := errors.New("exit status 1")
	for name, tc := range map[string]struct {
		existed, touched bool
		exitCode         int
		err              error
		wantKept         bool
	}{
		"created by the failed run": {touched: true, exitCode: 1, err: failed},
		"failed before opening it":  {existed: true, exitCode: 1, err: failed, wantKept: true},
		"truncated by the run":      {existed: true, touched: true, exitCode: 1, err: failed},
		"complete, pipes held open": {existed: true, touched: true, err: exec.ErrWaitDelay, wantKept: true},
	} {
		t.Run(name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out.mp4")
			write := func(at time.Time) {
				if err := os.WriteFile(out, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(out, at, at); err != nil {
					t.Fatal(err)
				}
			}
			if tc.existed {
				write(time.Now().Add(-time.Hour))
			}
			r := stepRunner{run: func() (int, error) {
				if tc.touched {
					write(time.Now())
				}
				return tc.exitCode, tc.err
			}}
			RunSteps(context.Background(), r, []PlanStep{{Cmd: execx.Cmd{Name: "ffmpeg", Args: []string{"-y", out}}}}, StepsRunOptions{})
			if _, err := os.Stat(out); (err == nil) != tc.wantKept {
				t.Fatalf("kept = %v, want %v", err == nil, tc.wantKept)
			}
		})
	}
}
