//go:build integration && linux

package integration

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/jobs"
)

var (
	builtBinOnce sync.Once
	builtBinPath string
	builtBinErr  error
)

func buildFFWizBinary(t *testing.T) string {
	t.Helper()
	// Machines without a Go toolchain (GPU test hosts) get a prebuilt binary.
	if bin := os.Getenv("FFWIZ_BIN"); bin != "" {
		return bin
	}
	builtBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "ffwiz-int-bin-*")
		if err != nil {
			builtBinErr = err
			return
		}
		builtBinPath = filepath.Join(dir, "ffwiz")
		cmd := exec.Command("go", "build", "-o", builtBinPath, "../../cmd/ffwiz")
		if out, err := cmd.CombinedOutput(); err != nil {
			builtBinErr = fmt.Errorf("go build ffwiz: %w\n%s", err, out)
		}
	})
	if builtBinErr != nil {
		t.Fatalf("build ffwiz binary: %v", builtBinErr)
	}
	return builtBinPath
}

func isolatedStore(t *testing.T) (*jobs.Store, string) {
	t.Helper()
	bin := buildFFWizBinary(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	cfgDir := t.TempDir()
	t.Setenv(jobs.EnvStateDir, stateDir)
	t.Setenv(jobs.EnvConfigDir, cfgDir)
	t.Setenv(jobs.EnvTTYDirs, "")

	origExe := jobs.WorkerExecutable
	jobs.WorkerExecutable = bin
	t.Cleanup(func() { jobs.WorkerExecutable = origExe })

	store, err := jobs.OpenAt(stateDir)
	if err != nil {
		t.Fatalf("OpenAt: %v", err)
	}
	return store, bin
}

func absFX(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(fx(t, name))
	if err != nil {
		t.Fatalf("abs fixture %s: %v", name, err)
	}
	return p
}

func openPTY(t *testing.T) (master *os.File, slave *os.File, slavePath string) {
	t.Helper()
	// Non-blocking, so that Close really hangs up while a Read is waiting.
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("open /dev/ptmx: %v", err)
	}
	master = os.NewFile(uintptr(fd), "/dev/ptmx")
	var unlock int32
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		master.Close()
		t.Fatalf("TIOCSPTLCK: %v", errno)
	}
	ws := &unix.Winsize{Row: 24, Col: 80}
	_ = unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, ws)
	var ptn uint32
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.TIOCGPTN, uintptr(unsafe.Pointer(&ptn))); errno != 0 {
		master.Close()
		t.Fatalf("TIOCGPTN: %v", errno)
	}
	slavePath = fmt.Sprintf("/dev/pts/%d", ptn)
	slave, err = os.OpenFile(slavePath, os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		t.Fatalf("open slave %s: %v", slavePath, err)
	}
	t.Cleanup(func() {
		_ = slave.Close()
		_ = master.Close()
	})
	return master, slave, slavePath
}

func waitForJobTerminal(t *testing.T, store *jobs.Store, id string, timeout time.Duration) jobs.Job {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		j, err := store.GetJob(id)
		if err == nil && j.State.Status.IsTerminal() && !j.Alive {
			return j
		}
		time.Sleep(100 * time.Millisecond)
	}
	j, _ := store.GetJob(id)
	t.Fatalf("timed out waiting for job %s to finish (status=%q alive=%v err=%q)", id, j.State.Status, j.Alive, j.State.Error)
	return j
}

func waitForJobRunning(t *testing.T, store *jobs.Store, id string, timeout time.Duration) jobs.Job {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		j, err := store.GetJob(id)
		if err == nil && j.State.Status == jobs.StatusRunning && j.Alive {
			return j
		}
		time.Sleep(50 * time.Millisecond)
	}
	j, _ := store.GetJob(id)
	t.Fatalf("timed out waiting for job %s to start running (status=%q alive=%v)", id, j.State.Status, j.Alive)
	return j
}

// findChildPIDs returns direct child PIDs of parentPID matching nameSubstr via /proc.
func findChildPIDs(parentPID int, nameSubstr string) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var pids []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		statBytes, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			continue
		}
		statStr := string(statBytes)
		lp := strings.IndexByte(statStr, '(')
		rp := strings.LastIndexByte(statStr, ')')
		if lp < 0 || rp <= lp || rp+2 >= len(statStr) {
			continue
		}
		comm := statStr[lp+1 : rp]
		fields := strings.Fields(statStr[rp+2:])
		if len(fields) < 2 {
			continue
		}
		ppid, _ := strconv.Atoi(fields[1])
		if ppid == parentPID && (nameSubstr == "" || strings.Contains(comm, nameSubstr)) {
			pids = append(pids, pid)
		}
	}
	return pids
}

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	// Check /proc/<pid>/stat so zombies are not counted as alive.
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	rp := strings.LastIndexByte(string(data), ')')
	if rp < 0 || rp+2 >= len(data) {
		return false
	}
	fields := strings.Fields(string(data[rp+2:]))
	if len(fields) > 0 && fields[0] == "Z" {
		return false
	}
	return true
}

// tuiSession is a real ffwiz TUI on a real terminal.
type tuiSession struct {
	t             *testing.T
	cmd           *exec.Cmd
	master, slave *os.File
	mu            sync.Mutex
	out           strings.Builder
}

func startTUI(t *testing.T, input string) *tuiSession {
	t.Helper()
	s := &tuiSession{t: t}
	s.master, s.slave, _ = openPTY(t)
	s.cmd = exec.Command(buildFFWizBinary(t), input)
	s.cmd.Dir = filepath.Dir(input)
	s.cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	s.cmd.Stdin, s.cmd.Stdout, s.cmd.Stderr = s.slave, s.slave, s.slave
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := s.cmd.Start(); err != nil {
		t.Fatalf("start ffwiz: %v", err)
	}
	t.Cleanup(func() { _ = s.cmd.Process.Kill() })
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := s.master.Read(buf)
			s.mu.Lock()
			s.out.Write(buf[:n])
			s.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return s
}

func (s *tuiSession) waitFor(text string) {
	s.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
		s.mu.Lock()
		found := strings.Contains(s.out.String(), text)
		s.mu.Unlock()
		if found {
			return
		}
	}
	s.t.Fatalf("%q never appeared on the screen", text)
}

func (s *tuiSession) keys(keys ...string) {
	for _, k := range keys {
		_, _ = s.master.WriteString(k)
		time.Sleep(40 * time.Millisecond)
	}
}

// The promise of the feature: start a job in the TUI, lose the terminal, and
// still get the finished file.
func TestBackgroundJobSurvivesTerminalClose(t *testing.T) {
	requireTools(t)
	store, _ := isolatedStore(t)
	in := filepath.Join(t.TempDir(), "clip.mp4")
	gen := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=1280x720:r=30:d=8",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", in)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate clip: %v\n%s", err, out)
	}

	const down, enter, ctrlG = "\x1b[B", "\r", "\x07"
	tui := startTUI(t, in)
	tui.waitFor("Actions for:")
	tui.keys(down, down, down, down, down, down, enter) // Compress Video
	tui.waitFor("Medium")
	tui.keys(down, enter)
	tui.waitFor("Output file:")
	for range 60 { // refused until the encoders are detected
		if all, _ := store.ListJobs(); len(all) > 0 {
			break
		}
		tui.keys(ctrlG)
		time.Sleep(200 * time.Millisecond)
	}
	tui.waitFor("Background job #1 started")
	waitForJobRunning(t, store, "1", 10*time.Second)

	_ = tui.slave.Close()
	_ = tui.master.Close()
	_ = tui.cmd.Wait()
	if j, err := store.GetJob("1"); err != nil || !j.Alive {
		t.Fatalf("the job did not outlive the terminal: %+v, %v", j.State, err)
	}

	done := waitForJobTerminal(t, store, "1", 120*time.Second)
	if done.State.Status != jobs.StatusDone {
		t.Fatalf("status = %q (err=%q), want done", done.State.Status, done.State.Error)
	}
	res, err := prober.Probe(context.Background(), done.Plan.OutputPath)
	if err != nil || !res.HasVideo() {
		t.Fatalf("output invalid: %v", err)
	}
	if d, ok := res.Duration(); !ok || d < 7.5 || d > 8.5 {
		t.Fatalf("output is %.1f s long, want 8", d)
	}
}

func TestNormalRunSIGHUPAndSIGTERMNoOrphanOrPartial(t *testing.T) {
	requireTools(t)
	bin := buildFFWizBinary(t)
	inPath := absFX(t, "long.mp4")

	for _, sigName := range []string{"SIGHUP", "SIGTERM"} {
		t.Run(sigName, func(t *testing.T) {
			work := t.TempDir()
			// Copy fixture into work so default output lands in work.
			localIn := filepath.Join(work, "clip.mp4")
			data, err := os.ReadFile(inPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(localIn, data, 0o600); err != nil {
				t.Fatal(err)
			}

			master, slave, _ := openPTY(t)
			cmd := exec.Command(bin, localIn)
			cmd.Dir = work
			cmd.Env = append(os.Environ(),
				jobs.EnvStateDir+"="+filepath.Join(t.TempDir(), "state"),
				jobs.EnvConfigDir+"="+t.TempDir(),
				jobs.EnvTTYDirs+"=",
				"TERM=xterm-256color",
			)
			cmd.Stdin = slave
			cmd.Stdout = slave
			cmd.Stderr = slave
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
			if err := cmd.Start(); err != nil {
				t.Fatalf("start ffwiz: %v", err)
			}
			// Capture PTY output so we synchronize on real screen renders instead
			// of blind sleeps.
			var ptyMu sync.Mutex
			var ptyBuf strings.Builder
			go func() {
				buf := make([]byte, 4096)
				for {
					n, rerr := master.Read(buf)
					if n > 0 {
						ptyMu.Lock()
						ptyBuf.Write(buf[:n])
						ptyMu.Unlock()
					}
					if rerr != nil {
						return
					}
				}
			}()
			waitPTY := func(substr string, timeout time.Duration) bool {
				dl := time.Now().Add(timeout)
				for time.Now().Before(dl) {
					ptyMu.Lock()
					ok := strings.Contains(ptyBuf.String(), substr)
					ptyMu.Unlock()
					if ok {
						return true
					}
					time.Sleep(30 * time.Millisecond)
				}
				return false
			}

			if !waitPTY("Actions for:", 10*time.Second) {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				t.Fatalf("ffwiz action menu never rendered")
			}

			// Navigate Action Menu -> Compress Video (index 6) -> Enter.
			for i := 0; i < 6; i++ {
				_, _ = master.Write([]byte("\x1b[B"))
				time.Sleep(25 * time.Millisecond)
			}
			_, _ = master.Write([]byte("\r"))

			if !waitPTY("Quality", 5*time.Second) && !waitPTY("Medium", 5*time.Second) {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				t.Fatalf("compress quality menu never rendered")
			}
			// Select Medium (index 1) -> Enter -> Probing -> Output step.
			_, _ = master.Write([]byte("\x1b[B"))
			time.Sleep(40 * time.Millisecond)
			_, _ = master.Write([]byte("\r"))

			if !waitPTY("Output file:", 10*time.Second) {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				t.Fatalf("compress output step never rendered")
			}

			// Wait until encoder detection finishes (or retry Enter) until ffmpeg spawns.
			var ffmpegPID int
			deadline := time.Now().Add(15 * time.Second)
			for time.Now().Before(deadline) {
				if kids := findChildPIDs(cmd.Process.Pid, "ffmpeg"); len(kids) > 0 {
					ffmpegPID = kids[0]
					break
				}
				_, _ = master.Write([]byte("\r"))
				time.Sleep(250 * time.Millisecond)
			}
			if ffmpegPID == 0 {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				t.Fatalf("ffwiz never spawned ffmpeg child")
			}

			// Let ffmpeg open and write to the output file.
			time.Sleep(300 * time.Millisecond)

			// Trigger SIGHUP (hangup PTY) or SIGTERM.
			if sigName == "SIGHUP" {
				_ = slave.Close()
				_ = master.Close()
			} else {
				_ = cmd.Process.Signal(syscall.SIGTERM)
			}

			waitDone := make(chan error, 1)
			go func() { waitDone <- cmd.Wait() }()
			select {
			case <-waitDone:
			case <-time.After(8 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatalf("ffwiz did not exit promptly after %s", sigName)
			}

			// Give kernel a brief moment to reap the killed child.
			deadDeadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadDeadline) && pidAlive(ffmpegPID) {
				time.Sleep(50 * time.Millisecond)
			}
			if pidAlive(ffmpegPID) {
				_ = syscall.Kill(ffmpegPID, syscall.SIGKILL)
				t.Fatalf("ffmpeg child %d survived %s (orphaned!)", ffmpegPID, sigName)
			}

			// Assert no partial output file remains in work.
			entries, _ := os.ReadDir(work)
			for _, e := range entries {
				name := e.Name()
				if name != "clip.mp4" && name != "ffmpeg_log.txt" {
					t.Fatalf("partial output file %q remained after %s", name, sigName)
				}
			}
		})
	}
}

func TestBackgroundCancelRunningAndQueued(t *testing.T) {
	requireTools(t)
	store, bin := isolatedStore(t)
	inPath := absFX(t, "long.mp4")
	work := t.TempDir()

	out1 := filepath.Join(work, "out1.mp4")
	out2 := filepath.Join(work, "out2.mp4")
	// Pre-existing file at out1 must survive cancellation!
	const origContent = "precious-existing-output"
	if err := os.WriteFile(out1, []byte(origContent), 0o600); err != nil {
		t.Fatal(err)
	}

	// Slow re-encode so job 1 stays running while job 2 queues behind it.
	slowArgs := func(out string) []string {
		return []string{"-i", inPath, "-c:v", "libx264", "-preset", "slow", "-crf", "23", "-c:a", "aac", "-y", out}
	}

	j1, err := jobs.StartJob(store, jobs.Plan{
		Kind:       jobs.KindSingle,
		Title:      "Slow encode 1",
		InputLabel: "long.mp4",
		OutputPath: out1,
		WorkDir:    work,
		Steps:      []jobs.PlanStep{{Title: "Encode 1", Cmd: execx.Cmd{Name: "ffmpeg", Args: slowArgs(out1)}, ExpectedSec: 60, WritesOutput: true}},
	})
	if err != nil {
		t.Fatalf("StartJob 1: %v", err)
	}
	waitForJobRunning(t, store, j1.Plan.ID, 10*time.Second)

	j2, err := jobs.StartJob(store, jobs.Plan{
		Kind:       jobs.KindSingle,
		Title:      "Slow encode 2",
		InputLabel: "long.mp4",
		OutputPath: out2,
		WorkDir:    work,
		Steps:      []jobs.PlanStep{{Title: "Encode 2", Cmd: execx.Cmd{Name: "ffmpeg", Args: slowArgs(out2)}, ExpectedSec: 60, WritesOutput: true}},
	})
	if err != nil {
		t.Fatalf("StartJob 2: %v", err)
	}
	// Verify job 2 is queued.
	cur2, _ := store.GetJob(j2.Plan.ID)
	if cur2.State.Status != jobs.StatusQueued {
		t.Fatalf("job 2 status = %q, want queued", cur2.State.Status)
	}

	// Cancel queued job 2 via CLI.
	c2 := exec.Command(bin, "cancel", j2.Plan.ID)
	c2.Env = append(os.Environ(), jobs.EnvStateDir+"="+store.Root())
	if out, err := c2.CombinedOutput(); err != nil {
		t.Fatalf("ffwiz cancel %s failed: %v\n%s", j2.Plan.ID, err, out)
	}
	done2 := waitForJobTerminal(t, store, j2.Plan.ID, 10*time.Second)
	if done2.State.Status != jobs.StatusCancelled {
		t.Fatalf("job 2 status = %q, want cancelled", done2.State.Status)
	}

	// Cancel running job 1 via CLI.
	c1 := exec.Command(bin, "cancel", j1.Plan.ID)
	c1.Env = append(os.Environ(), jobs.EnvStateDir+"="+store.Root())
	if out, err := c1.CombinedOutput(); err != nil {
		t.Fatalf("ffwiz cancel %s failed: %v\n%s", j1.Plan.ID, err, out)
	}
	done1 := waitForJobTerminal(t, store, j1.Plan.ID, 10*time.Second)
	if done1.State.Status != jobs.StatusCancelled {
		t.Fatalf("job 1 status = %q, want cancelled", done1.State.Status)
	}

	// Pre-existing output at out1 must survive intact.
	got, err := os.ReadFile(out1)
	if err != nil || string(got) != origContent {
		t.Fatalf("pre-existing out1 was corrupted: err=%v content=%q", err, string(got))
	}
	// No temp output left behind.
	if _, err := os.Stat(jobs.TempOutputPath(j1.Plan.TempTag, out1)); !os.IsNotExist(err) {
		t.Fatalf("temp output still exists after cancel")
	}
}

func TestBackgroundFailingJob(t *testing.T) {
	requireTools(t)
	store, bin := isolatedStore(t)
	work := t.TempDir()
	outPath := filepath.Join(work, "existing.mp4")
	if err := os.WriteFile(outPath, []byte("keep-me"), 0o600); err != nil {
		t.Fatal(err)
	}

	j, err := jobs.StartJob(store, jobs.Plan{
		Kind:       jobs.KindSingle,
		Title:      "Broken encode",
		InputLabel: "missing.mp4",
		OutputPath: outPath,
		WorkDir:    work,
		Steps: []jobs.PlanStep{
			{Title: "Fail", Cmd: execx.Cmd{Name: "ffmpeg", Args: []string{"-i", filepath.Join(work, "does_not_exist.mp4"), "-y", outPath}}, WritesOutput: true},
		},
	})
	if err != nil {
		t.Fatalf("StartJob: %v", err)
	}
	done := waitForJobTerminal(t, store, j.Plan.ID, 15*time.Second)
	if done.State.Status != jobs.StatusFailed {
		t.Fatalf("status = %q, want failed", done.State.Status)
	}

	// Pre-existing output survives.
	if data, err := os.ReadFile(outPath); err != nil || string(data) != "keep-me" {
		t.Fatalf("existing output damaged: err=%v data=%q", err, string(data))
	}

	// `ffwiz logs <id>` shows ffmpeg stderr.
	cmd := exec.Command(bin, "logs", j.Plan.ID)
	cmd.Env = append(os.Environ(), jobs.EnvStateDir+"="+store.Root())
	logOut, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ffwiz logs failed: %v\n%s", err, logOut)
	}
	if !strings.Contains(string(logOut), "does_not_exist.mp4") {
		t.Fatalf("expected error in logs, got:\n%s", logOut)
	}
}

func TestBackgroundHardKilledWorker(t *testing.T) {
	requireTools(t)
	store, bin := isolatedStore(t)
	inPath := absFX(t, "long.mp4")
	work := t.TempDir()
	outPath := filepath.Join(work, "precious.mp4")
	if err := os.WriteFile(outPath, []byte("intact-before-crash"), 0o600); err != nil {
		t.Fatal(err)
	}

	j, err := jobs.StartJob(store, jobs.Plan{
		Kind:       jobs.KindSingle,
		Title:      "Will be SIGKILLed",
		InputLabel: "long.mp4",
		OutputPath: outPath,
		WorkDir:    work,
		Steps: []jobs.PlanStep{
			{Title: "Encode", Cmd: execx.Cmd{Name: "ffmpeg", Args: []string{"-i", inPath, "-c:v", "libx264", "-preset", "slow", "-y", outPath}}, ExpectedSec: 60, WritesOutput: true},
		},
	})
	if err != nil {
		t.Fatalf("StartJob: %v", err)
	}
	running := waitForJobRunning(t, store, j.Plan.ID, 10*time.Second)

	// Wait until worker has spawned ffmpeg.
	var ffmpegPID int
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if kids := findChildPIDs(running.State.PID, "ffmpeg"); len(kids) > 0 {
			ffmpegPID = kids[0]
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if ffmpegPID == 0 {
		t.Fatalf("worker %d never spawned ffmpeg", running.State.PID)
	}

	// Hard-kill the worker with SIGKILL.
	if err := syscall.Kill(running.State.PID, syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL worker: %v", err)
	}

	// Linux Pdeathsig must kill ffmpeg promptly.
	deadDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadDeadline) && (pidAlive(running.State.PID) || pidAlive(ffmpegPID)) {
		time.Sleep(50 * time.Millisecond)
	}
	if pidAlive(ffmpegPID) {
		_ = syscall.Kill(ffmpegPID, syscall.SIGKILL)
		t.Fatalf("ffmpeg %d survived worker SIGKILL", ffmpegPID)
	}

	// Next `ffwiz status` sweeps and marks job interrupted + cleans temp output.
	stCmd := exec.Command(bin, "status", j.Plan.ID)
	stCmd.Env = append(os.Environ(), jobs.EnvStateDir+"="+store.Root())
	stOut, err := stCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ffwiz status failed: %v\n%s", err, stOut)
	}
	if !strings.Contains(string(stOut), "interrupted") {
		t.Fatalf("expected interrupted status, got:\n%s", stOut)
	}
	if data, err := os.ReadFile(outPath); err != nil || string(data) != "intact-before-crash" {
		t.Fatalf("pre-existing output damaged: err=%v data=%q", err, string(data))
	}
	if _, err := os.Stat(jobs.TempOutputPath(j.Plan.TempTag, outPath)); !os.IsNotExist(err) {
		t.Fatalf("temp output not cleaned by sweep")
	}
}

func TestBackgroundQueueOrder(t *testing.T) {
	requireTools(t)
	store, _ := isolatedStore(t)
	inPath := absFX(t, "basic.mp4")
	work := t.TempDir()
	out1 := filepath.Join(work, "q1.mp4")
	out2 := filepath.Join(work, "q2.mp4")

	j1, err := jobs.StartJob(store, jobs.Plan{
		Kind:       jobs.KindSingle,
		Title:      "Queue 1",
		InputLabel: "basic.mp4",
		OutputPath: out1,
		WorkDir:    work,
		Steps:      []jobs.PlanStep{{Title: "Encode 1", Cmd: execx.Cmd{Name: "ffmpeg", Args: ffx.BuildTrimCmd(inPath, "0", "4", out1).Args}, ExpectedSec: 4, WritesOutput: true}},
	})
	if err != nil {
		t.Fatalf("StartJob 1: %v", err)
	}
	j2, err := jobs.StartJob(store, jobs.Plan{
		Kind:       jobs.KindSingle,
		Title:      "Queue 2",
		InputLabel: "basic.mp4",
		OutputPath: out2,
		WorkDir:    work,
		Steps:      []jobs.PlanStep{{Title: "Encode 2", Cmd: execx.Cmd{Name: "ffmpeg", Args: ffx.BuildTrimCmd(inPath, "0", "4", out2).Args}, ExpectedSec: 4, WritesOutput: true}},
	})
	if err != nil {
		t.Fatalf("StartJob 2: %v", err)
	}

	d1 := waitForJobTerminal(t, store, j1.Plan.ID, 30*time.Second)
	d2 := waitForJobTerminal(t, store, j2.Plan.ID, 30*time.Second)
	if d1.State.Status != jobs.StatusDone || d2.State.Status != jobs.StatusDone {
		t.Fatalf("queue jobs failed: j1=%q j2=%q", d1.State.Status, d2.State.Status)
	}
	if d2.State.StartedAt.Before(d1.State.FinishedAt.Add(-200 * time.Millisecond)) {
		t.Fatalf("job 2 started (%v) before job 1 finished (%v)", d2.State.StartedAt, d1.State.FinishedAt)
	}
	for _, p := range []string{out1, out2} {
		res, err := prober.Probe(context.Background(), p)
		if err != nil || !res.HasVideo() {
			t.Fatalf("output %s invalid: %v", p, err)
		}
	}
}

// retryAfterCleanup runs a finished job again. Its passlog directory or concat
// list no longer exists, so Retry has to bring its own.
func retryAfterCleanup(t *testing.T, store *jobs.Store, first jobs.Job, outPath string) {
	t.Helper()
	if err := os.Remove(outPath); err != nil {
		t.Fatal(err)
	}
	again, err := jobs.Retry(store, first.Plan)
	if err != nil {
		t.Fatalf("Retry: %v", err)
	}
	done := waitForJobTerminal(t, store, again.Plan.ID, 45*time.Second)
	if done.State.Status != jobs.StatusDone {
		t.Fatalf("retry: status=%q err=%q", done.State.Status, done.State.Error)
	}
	for _, p := range again.Plan.TempPaths {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("retry left %s behind", p)
		}
	}
}

func TestBackgroundTwoPassTargetSize(t *testing.T) {
	requireTools(t)
	store, _ := isolatedStore(t)
	inPath := absFX(t, "noaudio.mp4")
	work := t.TempDir()
	outPath := filepath.Join(work, "target_2pass.mp4")
	passDir, err := os.MkdirTemp(work, "ffwiz-passlog-*")
	if err != nil {
		t.Fatal(err)
	}
	passPrefix := filepath.Join(passDir, "pass")
	p1, p2 := ffx.BuildTargetSizeCmds(inPath, 300, "ultrafast", passPrefix, outPath, ffx.StreamLayout{VideoIndex: 0, Known: true}, ffx.ColorProps{})

	j, err := jobs.StartJob(store, jobs.Plan{
		Kind:       jobs.KindSequence,
		Title:      "Compressing video (2-pass)…",
		InputLabel: "noaudio.mp4",
		OutputPath: outPath,
		WorkDir:    work,
		TempPaths:  []string{passDir},
		Steps: []jobs.PlanStep{
			{Title: "Pass 1/2", Cmd: execx.Cmd{Name: "ffmpeg", Args: p1.Args}, ExpectedSec: 6, WritesOutput: false},
			{Title: "Pass 2/2", Cmd: execx.Cmd{Name: "ffmpeg", Args: p2.Args}, ExpectedSec: 6, WritesOutput: true},
		},
	})
	if err != nil {
		t.Fatalf("StartJob: %v", err)
	}
	done := waitForJobTerminal(t, store, j.Plan.ID, 45*time.Second)
	if done.State.Status != jobs.StatusDone {
		t.Fatalf("2-pass failed: status=%q err=%q", done.State.Status, done.State.Error)
	}
	if _, err := os.Stat(passDir); !os.IsNotExist(err) {
		t.Fatalf("passlog dir was not cleaned up")
	}
	retryAfterCleanup(t, store, done, outPath)
	res, err := prober.Probe(context.Background(), outPath)
	if err != nil || !res.HasVideo() {
		t.Fatalf("2-pass output invalid: %v", err)
	}
}

func TestBackgroundLosslessJoin(t *testing.T) {
	requireTools(t)
	store, _ := isolatedStore(t)
	inPath := absFX(t, "noaudio.mp4")
	work := t.TempDir()
	outPath := filepath.Join(work, "joined.mp4")
	listFile, err := os.CreateTemp(work, "ffwiz-concat-*.txt")
	if err != nil {
		t.Fatal(err)
	}
	absIn, _ := filepath.Abs(inPath)
	_, _ = listFile.WriteString(ffx.FormatConcatList([]string{absIn, absIn}))
	listPath := listFile.Name()
	_ = listFile.Close()

	cmd := ffx.BuildLosslessJoinCmd(listPath, outPath, false)
	j, err := jobs.StartJob(store, jobs.Plan{
		Kind:       jobs.KindSequence,
		Title:      "Joining videos (lossless copy)…",
		InputLabel: "2 videos",
		OutputPath: outPath,
		WorkDir:    work,
		TempPaths:  []string{listPath},
		TempFiles:  map[string]string{listPath: ffx.FormatConcatList([]string{absIn, absIn})},
		Steps: []jobs.PlanStep{
			{Title: "Joining videos (lossless copy)…", Cmd: execx.Cmd{Name: "ffmpeg", Args: cmd.Args}, ExpectedSec: 12, WritesOutput: true},
		},
	})
	if err != nil {
		t.Fatalf("StartJob: %v", err)
	}
	done := waitForJobTerminal(t, store, j.Plan.ID, 30*time.Second)
	if done.State.Status != jobs.StatusDone {
		t.Fatalf("lossless join failed: status=%q err=%q", done.State.Status, done.State.Error)
	}
	if _, err := os.Stat(listPath); !os.IsNotExist(err) {
		t.Fatalf("concat list temp file was not cleaned up")
	}
	retryAfterCleanup(t, store, done, outPath)
	res, err := prober.Probe(context.Background(), outPath)
	if err != nil || !res.HasVideo() {
		t.Fatalf("joined output invalid: %v", err)
	}
	dur, ok := res.Duration()
	if !ok || dur < 10 {
		t.Fatalf("expected ~12s joined duration, got %v", dur)
	}
}

func TestBackgroundBatchIncludingTwoPassGIF(t *testing.T) {
	requireTools(t)
	store, _ := isolatedStore(t)
	work := t.TempDir()

	// Generate a tiny 62s 32x32 1fps clip in <0.5s so it triggers the real
	// two-pass GIF palette path (>60s).
	longTiny := filepath.Join(work, "tiny62s.mp4")
	gen := exec.Command("ffmpeg", "-y", "-f", "lavfi", "-i", "color=c=blue:s=32x32:r=1:d=62", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", longTiny)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate tiny62s.mp4: %v\n%s", err, out)
	}

	j, err := jobs.StartJob(store, jobs.Plan{
		Kind:       jobs.KindBatch,
		Title:      "Batch convert (gif)",
		InputLabel: filepath.Base(work),
		OutputPath: work,
		WorkDir:    work,
		Batch: &jobs.BatchPlan{
			Dir:     work,
			Format:  "gif",
			Quality: ffx.QualityMedium,
			Workers: 1,
		},
	})
	if err != nil {
		t.Fatalf("StartJob batch gif: %v", err)
	}
	done := waitForJobTerminal(t, store, j.Plan.ID, 60*time.Second)
	if done.State.Status != jobs.StatusDone || done.State.BatchOK != 1 {
		t.Fatalf("batch gif failed: status=%q ok=%d fail=%d err=%q", done.State.Status, done.State.BatchOK, done.State.BatchFail, done.State.Error)
	}
	gifOut := filepath.Join(work, "tiny62s_batch.gif")
	res, err := prober.Probe(context.Background(), gifOut)
	if err != nil || !res.HasVideo() {
		t.Fatalf("batch gif output invalid: %v", err)
	}
	// Verify no temp palette or .ffwiz-tmp-* files left behind.
	entries, _ := os.ReadDir(work)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".ffwiz-") {
			t.Fatalf("leftover temp file in batch dir: %s", e.Name())
		}
	}
}

func TestBackgroundCompletionLinePTY(t *testing.T) {
	requireTools(t)
	inPath := absFX(t, "noaudio.mp4")

	readPTYLine := func(t *testing.T, master *os.File, wantSubstr string) {
		t.Helper()
		ch := make(chan string, 1)
		go func() {
			buf := make([]byte, 4096)
			var acc strings.Builder
			for {
				n, err := master.Read(buf)
				if n > 0 {
					acc.Write(buf[:n])
					if strings.Contains(acc.String(), wantSubstr) {
						ch <- acc.String()
						return
					}
				}
				if err != nil {
					ch <- acc.String()
					return
				}
			}
		}()
		select {
		case got := <-ch:
			if !strings.Contains(got, wantSubstr) {
				t.Fatalf("PTY output %q does not contain %q", got, wantSubstr)
			}
		case <-time.After(15 * time.Second):
			t.Fatalf("timed out waiting for %q on PTY", wantSubstr)
		}
	}

	t.Run("original_terminal", func(t *testing.T) {
		store, _ := isolatedStore(t)
		master, _, slavePath := openPTY(t)
		work := t.TempDir()
		outPath := filepath.Join(work, "done_orig.mp4")

		j, err := jobs.StartJob(store, jobs.Plan{
			Kind:       jobs.KindSingle,
			Title:      "Trim",
			InputLabel: "noaudio.mp4",
			OutputPath: outPath,
			WorkDir:    work,
			OriginTTY:  slavePath,
			Steps:      []jobs.PlanStep{{Title: "Trim", Cmd: execx.Cmd{Name: "ffmpeg", Args: ffx.BuildTrimCmd(inPath, "0", "2", outPath).Args}, ExpectedSec: 2, WritesOutput: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		readPTYLine(t, master, "ffwiz: done noaudio.mp4 -> done_orig.mp4")
		done := waitForJobTerminal(t, store, j.Plan.ID, 15*time.Second)
		if !done.State.Notified {
			t.Fatal("expected Notified=true after writing to origin PTY")
		}
	})

	t.Run("fallback_terminal", func(t *testing.T) {
		store, _ := isolatedStore(t)
		// Open a fallback PTY and expose ONLY that PTY via a temp scan dir.
		fbMaster, _, fbSlavePath := openPTY(t)
		scanDir := t.TempDir()
		if err := os.Symlink(fbSlavePath, filepath.Join(scanDir, "pts_test")); err != nil {
			t.Fatal(err)
		}
		t.Setenv(jobs.EnvTTYDirs, scanDir)

		work := t.TempDir()
		outPath := filepath.Join(work, "done_fb.mp4")
		j, err := jobs.StartJob(store, jobs.Plan{
			Kind:       jobs.KindSingle,
			Title:      "Trim",
			InputLabel: "noaudio.mp4",
			OutputPath: outPath,
			WorkDir:    work,
			OriginTTY:  "/dev/pts/999999", // gone
			Steps:      []jobs.PlanStep{{Title: "Trim", Cmd: execx.Cmd{Name: "ffmpeg", Args: ffx.BuildTrimCmd(inPath, "0", "2", outPath).Args}, ExpectedSec: 2, WritesOutput: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		readPTYLine(t, fbMaster, "ffwiz: done noaudio.mp4 -> done_fb.mp4")
		done := waitForJobTerminal(t, store, j.Plan.ID, 15*time.Second)
		if !done.State.Notified {
			t.Fatal("expected Notified=true after writing to fallback PTY")
		}
	})

	t.Run("next_start_when_no_terminal", func(t *testing.T) {
		store, _ := isolatedStore(t)
		t.Setenv(jobs.EnvTTYDirs, "") // no fallback TTYs
		work := t.TempDir()
		outPath := filepath.Join(work, "done_next.mp4")
		j, err := jobs.StartJob(store, jobs.Plan{
			Kind:       jobs.KindSingle,
			Title:      "Trim",
			InputLabel: "noaudio.mp4",
			OutputPath: outPath,
			WorkDir:    work,
			OriginTTY:  "/dev/pts/999999", // gone
			Steps:      []jobs.PlanStep{{Title: "Trim", Cmd: execx.Cmd{Name: "ffmpeg", Args: ffx.BuildTrimCmd(inPath, "0", "2", outPath).Args}, ExpectedSec: 2, WritesOutput: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		done := waitForJobTerminal(t, store, j.Plan.ID, 15*time.Second)
		if done.State.Notified {
			t.Fatal("expected Notified=false when no terminal is available")
		}
		pending, err := store.UnnotifiedFinished()
		if err != nil || len(pending) != 1 || pending[0].Plan.ID != j.Plan.ID {
			t.Fatalf("expected job in UnnotifiedFinished, got %+v (err=%v)", pending, err)
		}
	})
}
