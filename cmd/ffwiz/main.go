package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fsx8/ffwiz/internal/app"
	"github.com/fsx8/ffwiz/internal/execx"
	"github.com/fsx8/ffwiz/internal/ffprobe"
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
	// Non-interactive dry-run print mode: handled before top-level flag.Parse
	// so action-specific flags (e.g. --crf, --start, --end) parse cleanly and
	// no TUI or log file is touched.
	if len(os.Args) > 1 && (os.Args[1] == "--print" || os.Args[1] == "-print") {
		runner := execx.New()
		prober := ffprobe.NewCached(ffprobe.New(runner))
		os.Exit(runPrint(context.Background(), prober, os.Args[2:], os.Stdout, os.Stderr))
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

	model := app.New(app.Config{
		Logger:      logger,
		Runner:      runner,
		Prober:      prober,
		InitialPath: absInitial,
	})

	prog := tea.NewProgram(model, tea.WithAltScreen())
	if _, err := prog.Run(); err != nil {
		if !errors.Is(err, context.Canceled) {
			fmt.Fprintln(os.Stderr, "fatal:", err)
		}
		os.Exit(1)
	}
}
