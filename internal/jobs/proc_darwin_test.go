//go:build darwin

package jobs

import (
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// macOS does not stop children with their worker, and a Batch job has several.
func TestSweepKillsEveryLeftoverChild(t *testing.T) {
	store, err := OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.CreateJob(Plan{Kind: KindBatch})
	if err != nil {
		t.Fatal(err)
	}

	src := filepath.Join(t.TempDir(), "main.go")
	bin := filepath.Join(t.TempDir(), "ffmpeg") // the name is part of the check
	if err := AtomicWriteFile(src, []byte("package main\nimport \"time\"\nfunc main() { time.Sleep(time.Minute) }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", bin, src).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	st := j.State
	st.Status = StatusRunning
	exited := make(chan struct{}, 2)
	for range 2 {
		c := exec.Command(bin)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		defer c.Process.Kill()
		st.Children = append(st.Children, ChildProc{PID: c.Process.Pid, StartTime: processStartTime(c.Process.Pid)})
		go func() {
			_ = c.Wait()
			exited <- struct{}{}
		}()
	}
	if err := store.SaveState(st); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Sweep(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			t.Fatal("a leftover child is still running")
		}
	}
}
