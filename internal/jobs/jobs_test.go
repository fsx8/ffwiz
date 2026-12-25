package jobs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

func TestPlanAndStateRoundTrip(t *testing.T) {
	store, err := OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatalf("OpenAt: %v", err)
	}

	v := ffx.DefaultVideoSettings("libx265")
	a := ffx.AudioSettings{Codec: "aac", BitrateKbps: 192}
	plan := Plan{
		Kind:       KindSequence,
		Title:      "Compressing video (2-pass)…",
		InputLabel: "movie.mkv",
		OutputPath: filepath.Join(t.TempDir(), "movie_25mb.mp4"),
		WorkDir:    t.TempDir(),
		Steps: []PlanStep{
			{Title: "Pass 1/2", Cmd: execx.Cmd{Name: "ffmpeg", Args: []string{"-i", "movie.mkv", "-pass", "1", "-f", "null", os.DevNull}}, ExpectedSec: 120, WritesOutput: false},
			{Title: "Pass 2/2", Cmd: execx.Cmd{Name: "ffmpeg", Args: []string{"-i", "movie.mkv", "-pass", "2", "-y", "out.mp4"}}, ExpectedSec: 120, WritesOutput: true},
		},
		TempPaths: []string{"/tmp/passlog-xyz"},
		Batch: &BatchPlan{
			Dir:            "/tmp/dir",
			Format:         "mp4",
			Quality:        ffx.QualityMedium,
			HasVideoEncode: true,
			HasAudioEncode: true,
			Video:          &v,
			Audio:          &a,
		},
		OriginTTY: "/dev/pts/9",
		CopyText:  "PASSDIR=$(mktemp -d) && ...",
	}

	created, err := store.CreateJob(plan)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	if created.Plan.ID != "1" {
		t.Fatalf("ID = %q, want 1", created.Plan.ID)
	}
	if created.Plan.Version != PlanVersion {
		t.Fatalf("Plan.Version = %d, want %d", created.Plan.Version, PlanVersion)
	}

	gotPlan, err := store.LoadPlan("1")
	if err != nil {
		t.Fatalf("LoadPlan: %v", err)
	}
	if gotPlan.Title != plan.Title || len(gotPlan.Steps) != 2 || gotPlan.Steps[1].WritesOutput != true {
		t.Fatalf("plan round-trip mismatch: %+v", gotPlan)
	}
	if gotPlan.Batch == nil || gotPlan.Batch.Video == nil || gotPlan.Batch.Video.Encoder != "libx265" {
		t.Fatalf("batch plan round-trip mismatch: %+v", gotPlan.Batch)
	}

	st := created.State
	st.Status = StatusRunning
	st.StepIndex = 1
	st.Progress = 0.55
	st.Speed = 2.3
	st.ETASec = 45
	if err := store.SaveState(st); err != nil {
		t.Fatalf("SaveState: %v", err)
	}

	gotState, err := store.LoadState("1")
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if gotState.Status != StatusRunning || gotState.StepIndex != 1 || gotState.Progress != 0.55 || gotState.Speed != 2.3 {
		t.Fatalf("state round-trip mismatch: %+v", gotState)
	}
}

func TestConfigRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	def := LoadConfigFrom(path)
	if def.Concurrency != 1 || !def.NotifyOnComplete {
		t.Fatalf("unexpected defaults: %+v", def)
	}
	want := Config{Concurrency: 3, NotifyOnComplete: false}
	if err := SaveConfigTo(path, want); err != nil {
		t.Fatalf("SaveConfigTo: %v", err)
	}
	got := LoadConfigFrom(path)
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestQueueOrderAndDeadWaiters(t *testing.T) {
	t0 := time.Now().Add(-3 * time.Minute)
	all := []Job{
		{Plan: Plan{ID: "3", SubmittedAt: t0.Add(2 * time.Minute)}, State: State{Status: StatusQueued}, Alive: true},
		{Plan: Plan{ID: "1", SubmittedAt: t0}, State: State{Status: StatusQueued}, Alive: false}, // dead waiter!
		{Plan: Plan{ID: "2", SubmittedAt: t0.Add(1 * time.Minute)}, State: State{Status: StatusQueued}, Alive: true},
		{Plan: Plan{ID: "4", SubmittedAt: t0.Add(1 * time.Minute)}, State: State{Status: StatusQueued}, Alive: true},
	}

	// Dead waiter #1 must be ignored; #2 is position 0, #4 (same time, higher ID) is 1, #3 is 2.
	if pos := QueuePosition(all, "1"); pos != -1 {
		t.Fatalf("dead waiter pos = %d, want -1", pos)
	}
	if pos := QueuePosition(all, "2"); pos != 0 {
		t.Fatalf("job 2 pos = %d, want 0", pos)
	}
	if pos := QueuePosition(all, "4"); pos != 1 {
		t.Fatalf("job 4 pos = %d, want 1", pos)
	}
	if pos := QueuePosition(all, "3"); pos != 2 {
		t.Fatalf("job 3 pos = %d, want 2", pos)
	}
}

func TestAcquireQueueSlotStartNowAndCancel(t *testing.T) {
	store, err := OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	// Hold slot-0 to simulate a running job.
	slot0, ok, err := TryLock(store.QueueSlotLockPath(0))
	if err != nil || !ok {
		t.Fatalf("failed to lock slot-0: %v", err)
	}
	defer slot0.Unlock()

	j1, err := store.CreateJob(Plan{Kind: KindSingle, Title: "job1"})
	if err != nil {
		t.Fatal(err)
	}
	l1, ok, err := TryLock(store.WorkerLockPath(j1.Plan.ID))
	if err != nil || !ok {
		t.Fatal("failed to lock worker 1")
	}
	defer l1.Unlock()

	// Request cancel while queued.
	if err := store.RequestCancel(j1.Plan.ID); err != nil {
		t.Fatal(err)
	}
	lock, cancelled, err := AcquireQueueSlot(context.Background(), store, j1.Plan.ID, func() Config { return Config{Concurrency: 1} })
	if err != nil || !cancelled || lock != nil {
		t.Fatalf("expected cancelled=true, got lock=%v cancelled=%v err=%v", lock, cancelled, err)
	}

	// Second job: request start_now to bypass full slot.
	j2, err := store.CreateJob(Plan{Kind: KindSingle, Title: "job2"})
	if err != nil {
		t.Fatal(err)
	}
	l2, ok, err := TryLock(store.WorkerLockPath(j2.Plan.ID))
	if err != nil || !ok {
		t.Fatal("failed to lock worker 2")
	}
	defer l2.Unlock()

	if err := store.RequestStartNow(j2.Plan.ID); err != nil {
		t.Fatal(err)
	}
	lock, cancelled, err = AcquireQueueSlot(context.Background(), store, j2.Plan.ID, func() Config { return Config{Concurrency: 1} })
	if err != nil || cancelled || lock != nil {
		t.Fatalf("start_now should bypass queue immediately: lock=%v cancelled=%v err=%v", lock, cancelled, err)
	}
}

func TestSanitizeTerminalText(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"movie.mkv", "movie.mkv"},
		{"evil\x1b[31mred\x1b[0m.mkv", "evilred.mkv"},
		{"osc\x1b]52;c;YWJj\x07file.mp4", "oscfile.mp4"},
		{"oscst\x1b]8;;https://bad\x1b\\link.mp4", "oscstlink.mp4"},
		{"line1\r\nline2\t\x7f\u0085end", "line1line2end"},
	}
	for _, tc := range cases {
		if got := SanitizeTerminalText(tc.in); got != tc.want {
			t.Errorf("SanitizeTerminalText(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestStatusAndCompletionFormatting(t *testing.T) {
	now := time.Now()
	doneJob := Job{
		Plan: Plan{ID: "3", Kind: KindSingle, InputLabel: "movie.mkv", OutputPath: "/vid/movie_compressed.mkv"},
		State: State{
			Status:     StatusDone,
			StartedAt:  now.Add(-(23*time.Minute + 10*time.Second)),
			FinishedAt: now,
		},
	}
	line := FormatCompletionLine(doneJob)
	if line != "ffwiz: done movie.mkv -> movie_compressed.mkv (23m10s)" {
		t.Fatalf("unexpected done line: %q", line)
	}

	failJob := Job{
		Plan:  Plan{ID: "3", Kind: KindSingle, InputLabel: "movie\x1b[31m.mkv"},
		State: State{Status: StatusFailed},
	}
	fline := FormatCompletionLine(failJob)
	if fline != "ffwiz: FAILED movie.mkv - see: ffwiz logs 3" {
		t.Fatalf("unexpected fail line: %q", fline)
	}

	twoPass := Job{
		Plan: Plan{ID: "5", Kind: KindSequence, Title: "2-pass", InputLabel: "clip.mp4"},
		State: State{
			Status:    StatusRunning,
			StepIndex: 1,
			StepCount: 2,
			Progress:  0.42,
			Speed:     1.8,
			ETASec:    75,
		},
	}
	prog := FormatJobProgress(twoPass)
	if !strings.Contains(prog, "pass 2/2") || !strings.Contains(prog, "42%") || !strings.Contains(prog, "1.8x") || !strings.Contains(prog, "ETA 1m15s") {
		t.Fatalf("unexpected 2-pass progress: %q", prog)
	}

	batch := Job{
		Plan: Plan{ID: "6", Kind: KindBatch, Title: "Batch", InputLabel: "clips"},
		State: State{
			Status:     StatusRunning,
			BatchIndex: 2,
			BatchTotal: 5,
			Progress:   0.5,
			ETASec:     120,
		},
	}
	bprog := FormatJobProgress(batch)
	if !strings.Contains(bprog, "file 2/5") || !strings.Contains(bprog, "50%") || !strings.Contains(bprog, "ETA 2m00s") {
		t.Fatalf("unexpected batch progress: %q", bprog)
	}
	detail := FormatJobDetail(batch)
	if !strings.Contains(detail, "Files:   2/5") {
		t.Fatalf("unexpected batch detail:\n%s", detail)
	}
}

func TestSweepMarksInterruptedAndCleansTemps(t *testing.T) {
	store, err := OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	tmpOut := filepath.Join(work, ".ffwiz-tmp-1-out.mp4")
	tmpDir := filepath.Join(work, "passlog")
	_ = os.MkdirAll(tmpDir, 0o700)
	_ = os.WriteFile(tmpOut, []byte("partial"), 0o600)
	_ = os.WriteFile(filepath.Join(tmpDir, "pass.log"), []byte("log"), 0o600)

	j, err := store.CreateJob(Plan{
		Kind:        KindSingle,
		Title:       "encode",
		InputLabel:  "in.mp4",
		OutputPath:  filepath.Join(work, "out.mp4"),
		TempPaths:   []string{tmpDir},
		SubmittedAt: time.Now().Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	st := j.State
	st.Status = StatusRunning
	st.PID = 999999
	st.TempOutputs = []string{tmpOut}
	if err := store.SaveState(st); err != nil {
		t.Fatal(err)
	}

	interrupted, err := store.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if len(interrupted) != 1 || interrupted[0].State.Status != StatusInterrupted {
		t.Fatalf("expected 1 interrupted job, got %+v", interrupted)
	}
	if _, err := os.Stat(tmpOut); !os.IsNotExist(err) {
		t.Fatalf("temp output was not removed: %v", err)
	}
	if _, err := os.Stat(tmpDir); !os.IsNotExist(err) {
		t.Fatalf("temp passlog dir was not removed: %v", err)
	}
}

func TestHasActiveOutputConflict(t *testing.T) {
	store, err := OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(t.TempDir(), "movie_out.mp4")
	j, err := store.CreateJob(Plan{Kind: KindSingle, OutputPath: outPath})
	if err != nil {
		t.Fatal(err)
	}
	lock, ok, err := TryLock(store.WorkerLockPath(j.Plan.ID))
	if err != nil || !ok {
		t.Fatal("failed to lock worker")
	}
	defer lock.Unlock()

	if id, conflict := store.HasActiveOutputConflict(outPath); !conflict || id != j.Plan.ID {
		t.Fatalf("expected conflict with job %s, got (%q, %v)", j.Plan.ID, id, conflict)
	}
	_ = lock.Unlock()
	if _, conflict := store.HasActiveOutputConflict(outPath); conflict {
		t.Fatal("expected no conflict once worker lock released")
	}
}

func TestPruneHistoryKeepsBoundedFinishedAndAllActive(t *testing.T) {
	store, err := OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		j, err := store.CreateJob(Plan{Kind: KindSingle, Title: "done"})
		if err != nil {
			t.Fatal(err)
		}
		st := j.State
		st.Status = StatusDone
		_ = store.SaveState(st)
	}
	if err := store.PruneHistory(2); err != nil {
		t.Fatal(err)
	}
	remaining, err := store.ListJobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 2 {
		t.Fatalf("expected 2 remaining jobs, got %d", len(remaining))
	}
}

// `ffwiz status` probes locks constantly; a worker must never lose its own lock
// to such a probe, or a launch fails at random.
func TestProbesDoNotStealTheWorkerLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.lock")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	defer close(stop)
	for range 4 {
		go func() {
			for {
				select {
				case <-stop:
					return
				default:
					IsLocked(path)
				}
			}
		}()
	}
	for i := range 300 {
		lock, ok, err := tryLockWait(path)
		if err != nil || !ok {
			t.Fatalf("round %d: lock lost to a probe: ok=%v err=%v", i, ok, err)
		}
		_ = lock.Unlock()
	}
}

func TestRetryPlanRecreatesTempPaths(t *testing.T) {
	base := t.TempDir()
	passDir := filepath.Join(base, "ffwiz-passlog-1") // both deleted by the first run
	list := filepath.Join(base, "ffwiz-concat-1.txt")
	fresh, err := retryPlan(Plan{
		ID:        "4",
		TempPaths: []string{passDir, list},
		TempFiles: map[string]string{list: "file 'a.mp4'\n"},
		Steps: []PlanStep{{Cmd: execx.Cmd{Name: "ffmpeg", Args: []string{
			"-passlogfile", filepath.Join(passDir, "pass"), "-i", list, "-x265-params", `pass=1:stats=C\:/x/ffwiz-passlog-1/pass`,
		}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	args := fresh.Steps[0].Cmd.Args
	if args[1] != filepath.Join(fresh.TempPaths[0], "pass") || args[3] != fresh.TempPaths[1] {
		t.Fatalf("arguments still use the old paths: %v", args)
	}
	if want := `pass=1:stats=C\:/x/` + filepath.Base(fresh.TempPaths[0]) + `/pass`; args[5] != want {
		t.Fatalf("escaped path = %q, want %q", args[5], want)
	}
	if fi, err := os.Stat(fresh.TempPaths[0]); err != nil || !fi.IsDir() {
		t.Fatalf("passlog directory missing: %v", err)
	}
	if data, err := os.ReadFile(fresh.TempPaths[1]); err != nil || string(data) != "file 'a.mp4'\n" {
		t.Fatalf("concat list = %q, %v", data, err)
	}
}

func TestCorruptStateIsSweptAsInterrupted(t *testing.T) {
	store, err := OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out.mp4")
	j, err := store.CreateJob(Plan{Kind: KindSingle, OutputPath: out})
	if err != nil {
		t.Fatal(err)
	}
	partial := TempOutputPath(j.Plan.TempTag, out)
	if err := os.WriteFile(partial, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.StatePath(j.Plan.ID), nil, 0o600); err != nil { // power cut
		t.Fatal(err)
	}
	if got, err := store.Sweep(); err != nil || len(got) != 1 {
		t.Fatalf("Sweep = %+v, %v", got, err)
	}
	if _, err := os.Stat(partial); !os.IsNotExist(err) {
		t.Fatal("unfinished output was left behind")
	}
}

func TestTempOutputPathFitsLongNames(t *testing.T) {
	name := strings.Repeat("x", 251) + ".mkv"
	tmp := filepath.Base(TempOutputPath("12", "/v/"+name))
	if len(tmp) > 60 || filepath.Ext(tmp) != ".mkv" {
		t.Fatalf("temp name = %q", tmp)
	}
	if tmp == filepath.Base(TempOutputPath("12", "/v/y"+name[1:])) {
		t.Fatal("two outputs of one job share a temp name")
	}
}

func TestRelativeStateAndConfigDirsAreAbsolute(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv(EnvStateDir, "state")
	t.Setenv(EnvConfigDir, "config")
	store, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(store.Root()) || !filepath.IsAbs(ConfigDir()) {
		t.Fatalf("state %q, config %q", store.Root(), ConfigDir())
	}
	j, err := store.CreateJob(Plan{Kind: KindSingle})
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir()) // what a worker does
	if _, err := store.LoadPlan(j.Plan.ID); err != nil {
		t.Fatal(err)
	}
}

func TestLoweredLimitCountsJobsInHigherSlots(t *testing.T) {
	store, err := OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	// Started while the limit was 3; the job in slot 0 has finished since.
	high, ok, err := TryLock(store.QueueSlotLockPath(2))
	if err != nil || !ok {
		t.Fatal("could not lock slot 2")
	}
	j, err := store.CreateJob(Plan{Kind: KindSingle})
	if err != nil {
		t.Fatal(err)
	}
	worker, _, err := TryLock(store.WorkerLockPath(j.Plan.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Unlock()

	one := func() Config { return Config{Concurrency: 1} }
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, _, err := AcquireQueueSlot(ctx, store, j.Plan.ID, one); err == nil {
		t.Fatal("a second job started although the limit is 1")
	}
	_ = high.Unlock()
	slot, _, err := AcquireQueueSlot(context.Background(), store, j.Plan.ID, one)
	if err != nil || slot == nil {
		t.Fatalf("slot = %v, %v", slot, err)
	}
	_ = slot.Unlock()
}

func TestSweepLeavesALaunchInProgressAlone(t *testing.T) {
	store, err := OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	launch, ok, err := TryLock(store.submitLockPath()) // what StartJob holds
	if err != nil || !ok {
		t.Fatal("could not take the submit lock")
	}
	j, err := store.CreateJob(Plan{Kind: KindSingle, SubmittedAt: time.Now().Add(-time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.Sweep(); err != nil || len(got) != 0 {
		t.Fatalf("a slow launch was swept: %+v, %v", got, err)
	}
	_ = launch.Unlock()
	if got, err := store.Sweep(); err != nil || len(got) != 1 {
		t.Fatalf("Sweep = %+v, %v", got, err)
	}
	// A worker that shows up after all must neither run nor wait forever.
	if code := RunWorker(store, j.Plan.ID); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	if st, _ := store.LoadState(j.Plan.ID); st.Status != StatusInterrupted {
		t.Fatalf("status = %q", st.Status)
	}
}

func TestFailedLaunchKeepsItsReasonDespiteAProbe(t *testing.T) {
	store, err := OpenAt(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.CreateJob(Plan{Kind: KindSingle})
	if err != nil {
		t.Fatal(err)
	}
	probe, ok, err := TryLock(store.WorkerLockPath(j.Plan.ID)) // `ffwiz status`, for an instant
	if err != nil || !ok {
		t.Fatal("could not take the lock")
	}
	time.AfterFunc(100*time.Millisecond, func() { _ = probe.Unlock() })
	if _, ok := store.closeDeadJob(j.Plan, StatusFailed, "no such file"); !ok {
		t.Fatal("the failed launch stays queued")
	}
	if st, _ := store.LoadState(j.Plan.ID); st.Status != StatusFailed || st.Error != "no such file" {
		t.Fatalf("state = %+v", st)
	}
}

func TestUnfinishedFilesOfSeparateStoresDiffer(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out.mp4")
	names := map[string]bool{}
	for range 2 { // such as two containers with one media folder
		store, err := OpenAt(filepath.Join(t.TempDir(), "state"))
		if err != nil {
			t.Fatal(err)
		}
		j, err := store.CreateJob(Plan{Kind: KindSingle, OutputPath: out})
		if err != nil {
			t.Fatal(err)
		}
		names[TempOutputPath(j.Plan.TempTag, out)] = true
	}
	if len(names) != 2 {
		t.Fatalf("both jobs write to %v", names)
	}
}
