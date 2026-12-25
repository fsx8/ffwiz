package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fsx8/ffwiz/internal/app"
	"github.com/fsx8/ffwiz/internal/execx"
	"github.com/fsx8/ffwiz/internal/ffprobe"
	"github.com/fsx8/ffwiz/internal/jobs"
)

// version is set at build time via -ldflags "-X main.version=..." (goreleaser).
var version = "dev"

func effectiveVersion() string {
	if version != "dev" {
		return version
	}
	// go install does not pass ldflags; fall back to module version info.
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return version
}

// maxLogBytes caps ffmpeg_log.txt before it is rotated aside on the next
// start.
const maxLogBytes int64 = 5 << 20 // 5 MiB

// rotateLogIfNeeded renames path to path.old (replacing any previous
// rotation) once the file has grown beyond maxBytes, so the appended
// history stays bounded and the next open starts fresh. A missing file is
// not an error.
func rotateLogIfNeeded(path string, maxBytes int64) error {
	fi, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if fi.Size() <= maxBytes {
		return nil
	}
	return os.Rename(path, path+".old")
}

// openLogFile appends to ffmpeg_log.txt in the working directory, falling
// back to a unique file in the system temp dir when the CWD is not writable
// (read-only mounts, owned directories, …). Appending (instead of
// truncating) keeps the history of successive runs and avoids clobbering
// the log of a concurrently running instance; an oversized log is rotated
// to ffmpeg_log.txt.old first so growth stays bounded. Returns nil if
// logging is impossible; a missing log must never keep the app from
// starting.
func openLogFile() *os.File {
	const path = "ffmpeg_log.txt"
	// A failed rotation must never keep the app from starting; the file
	// is then simply appended to as before.
	_ = rotateLogIfNeeded(path, maxLogBytes)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err == nil {
		return f
	}
	f, err = os.CreateTemp("", "ffwiz-ffmpeg_log-*.txt")
	if err != nil {
		return nil
	}
	fmt.Fprintln(os.Stderr, "note: working directory not writable; logging to", f.Name())
	return f
}

func main() {
	// Non-interactive dry-run print mode and background-job subcommands:
	// handled before top-level flag.Parse so no TUI, ffmpeg check, or
	// ffmpeg_log.txt is touched.
	if len(os.Args) > 1 {
		if os.Args[1] == "--print" || os.Args[1] == "-print" {
			runner := execx.New()
			prober := ffprobe.NewCached(ffprobe.New(runner))
			os.Exit(runPrint(context.Background(), prober, os.Args[2:], os.Stdout, os.Stderr))
		}
		if isSubcommand(os.Args[1]) {
			os.Exit(runSubcommand(os.Args[1], os.Args[2:], os.Stdout, os.Stderr))
		}
	}

	var initialPath string
	var showVersion bool
	flag.StringVar(&initialPath, "path", "", "optional file or directory to open directly")
	flag.BoolVar(&showVersion, "version", false, "print version and exit")
	flag.Parse()

	if showVersion {
		fmt.Printf("ffwiz %s\n", effectiveVersion())
		return
	}

	if flag.NArg() > 1 {
		fmt.Fprintln(os.Stderr, "usage: ffwiz [optional_file_or_folder]")
		os.Exit(2)
	}
	if initialPath != "" && flag.NArg() == 1 {
		fmt.Fprintf(os.Stderr, "note: ignoring positional argument %q because -path was given\n", flag.Arg(0))
	}
	if initialPath == "" && flag.NArg() == 1 {
		initialPath = flag.Arg(0)
	}

	var logger *log.Logger
	if logFile := openLogFile(); logFile != nil {
		defer logFile.Close()
		logger = log.New(logFile, "", log.LstdFlags)
	}

	runner := execx.New()
	prober := ffprobe.NewCached(ffprobe.New(runner))

	if err := app.CheckFFmpegFFprobe(context.Background(), runner); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}

	absInitial := ""
	if initialPath != "" {
		p, err := filepath.Abs(initialPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "invalid path:", err)
			os.Exit(1)
		}
		if _, err := os.Stat(p); err != nil {
			fmt.Fprintln(os.Stderr, "error: path does not exist:", p)
			os.Exit(1)
		}
		absInitial = p
	}

	// Open the background job store, sweep any crashed/interrupted jobs,
	// collect one-time unnotified notices, and mark this TTY as hosting
	// an active ffwiz TUI so workers do not scribble over it.
	store, _ := jobs.Open()
	var initialNotices []string
	var tuiLock *jobs.FileLock
	if store != nil {
		_, _ = store.Sweep()
		initialNotices = takeNotices(store)
		tuiLock, _ = store.AcquireTUI(jobs.TUIKey())
	}
	defer func() {
		if tuiLock != nil {
			_ = tuiLock.Unlock()
		}
	}()

	baseCtx, baseCancel := context.WithCancel(context.Background())
	defer baseCancel()
	var teardownWG sync.WaitGroup

	model := app.New(app.Config{
		Logger:         logger,
		Runner:         runner,
		Prober:         prober,
		InitialPath:    absInitial,
		BaseCtx:        baseCtx,
		Teardown:       &teardownWG,
		Store:          store,
		InitialNotices: initialNotices,
	})

	prog := tea.NewProgram(model, tea.WithAltScreen(), tea.WithoutSignalHandler())

	// Handle SIGHUP, SIGTERM, and external SIGINT structurally: cancel
	// baseCtx (killing every running ffmpeg, ffprobe, and encoder probe),
	// wait for partial-output and temp-file cleanup, then terminate the TUI.
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, shutdownSignals()...)
	defer signal.Stop(sigCh)
	var gotSignal atomic.Bool
	sigDone := make(chan struct{})
	go func() {
		defer close(sigDone)
		select {
		case <-sigCh:
			gotSignal.Store(true)
			baseCancel()
			waitWithTimeout(&teardownWG, 5*time.Second)
			prog.Kill()
		case <-baseCtx.Done():
		}
	}()

	_, runErr := prog.Run()
	baseCancel()
	waitWithTimeout(&teardownWG, 5*time.Second)
	<-sigDone

	mainProcess := store != nil && isContainerMain()
	if gotSignal.Load() {
		if mainProcess {
			stopContainerJobs(store)
		}
		os.Exit(1)
	}
	if runErr != nil && !errors.Is(runErr, context.Canceled) {
		fmt.Fprintln(os.Stderr, "fatal:", runErr)
		os.Exit(1)
	}

	// Exiting would take the container, and every background job, with it.
	if mainProcess {
		waitForContainerJobs(store)
	}
}

// takeNotices returns the lines about finished jobs that no terminal has shown
// yet, and marks them as shown.
func takeNotices(store *jobs.Store) []string {
	pending, err := store.UnnotifiedFinished()
	if err != nil {
		return nil
	}
	cfg := jobs.LoadConfig()
	var lines []string
	for _, j := range pending {
		if cfg.NotifyOnComplete || j.State.Status == jobs.StatusInterrupted {
			if line := jobs.FormatCompletionLine(j); line != "" {
				lines = append(lines, line)
			}
		}
		_ = store.MarkNotified(j.Plan.ID)
	}
	return lines
}

func waitWithTimeout(wg *sync.WaitGroup, timeout time.Duration) {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

// isContainerMain reports whether the container ends when ffwiz exits: it is
// PID 1, or the only child of the init that `docker run --init` adds.
func isContainerMain() bool {
	if !jobs.InDocker() {
		return false
	}
	if os.Getpid() == 1 {
		return true
	}
	comm, err := os.ReadFile("/proc/1/comm")
	if err != nil || os.Getppid() != 1 {
		return false
	}
	switch strings.TrimSpace(string(comm)) {
	case "docker-init", "tini", "catatonit":
		return true
	}
	return false
}

// stopContainerJobs lets the workers clean up before the container goes away:
// their unfinished files are in a mounted folder, but the state that would
// allow a later cleanup is not.
func stopContainerJobs(store *jobs.Store) {
	deadline := time.Now().Add(8 * time.Second) // docker stop allows 10 s
	signalled := map[string]bool{}
	for time.Now().Before(deadline) {
		reapZombies()
		active, err := store.ActiveJobs()
		if err != nil || len(active) == 0 {
			return
		}
		for _, j := range active {
			// The held lock proves that the PID still belongs to the worker.
			if !signalled[j.Plan.ID] && j.State.PID > 0 {
				signalled[j.Plan.ID] = true
				terminateProcess(j.State.PID)
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func waitForContainerJobs(store *jobs.Store) {
	active, err := store.ActiveJobs()
	if err != nil || len(active) == 0 {
		return
	}
	host, _ := os.Hostname()
	if host == "" {
		host = "<container>"
	}
	fmt.Printf("ffwiz: %d background job(s) still running. Container will exit when they finish.\n", len(active))
	fmt.Printf("Check progress with: docker exec %s ffwiz status\n", host)
	fmt.Println("Ctrl+C stops the jobs. To leave them running: Ctrl+P Ctrl+Q")

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, shutdownSignals()...)
	defer signal.Stop(sigCh)

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		reapZombies()
		_, _ = store.Sweep()
		active, err = store.ActiveJobs()
		// Workers leave this terminal to ffwiz while it runs.
		for _, line := range takeNotices(store) {
			fmt.Println(line)
		}
		if err != nil || len(active) == 0 {
			return
		}
		select {
		case <-sigCh:
			stopContainerJobs(store)
			return
		case <-ticker.C:
		}
	}
}
