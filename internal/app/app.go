package app

import (
	"context"
	"fmt"
	"log"
	"runtime"
	"sync"

	"github.com/fsx8/ffwiz/internal/execx"
	"github.com/fsx8/ffwiz/internal/ffprobe"
	"github.com/fsx8/ffwiz/internal/jobs"
)

type Config struct {
	Logger      *log.Logger
	Runner      execx.Runner
	Prober      ffprobe.Prober
	InitialPath string
	// BaseCtx is cancelled when the process receives SIGHUP/SIGTERM/SIGINT so
	// every active ffmpeg, ffprobe, and encoder-detection child is terminated
	// cleanly without orphaning. Defaults to context.Background() when nil.
	BaseCtx context.Context
	// Teardown tracks in-flight foreground runners so signal shutdown waits
	// for child death and partial-output/temp-file cleanup before exiting.
	Teardown *sync.WaitGroup
	// Store provides access to background jobs state. Optional (nil disables
	// background-job conflict checks in isolated unit tests).
	Store *jobs.Store
	// InitialNotices are one-time completion/interruption lines to display
	// when the TUI starts.
	InitialNotices []string
}

func (c Config) baseCtx() context.Context {
	if c.BaseCtx != nil {
		return c.BaseCtx
	}
	return context.Background()
}

func (c Config) teardownAdd() {
	if c.Teardown != nil {
		c.Teardown.Add(1)
	}
}

func (c Config) teardownDone() {
	if c.Teardown != nil {
		c.Teardown.Done()
	}
}

func CheckFFmpegFFprobe(ctx context.Context, runner execx.Runner) error {
	bins := []string{"ffmpeg", "ffprobe"}
	errs := make([]error, len(bins))
	var wg sync.WaitGroup
	wg.Add(len(bins))
	for i, bin := range bins {
		go func(idx int, name string) {
			defer wg.Done()
			_, _, err := runner.Run(ctx, execx.Cmd{Name: name, Args: []string{"-version"}})
			errs[idx] = err
		}(i, bin)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			// Include the underlying error so "permission denied" or a broken
			// PATH entry is distinguishable from a plain missing binary.
			return fmt.Errorf("%s not found in PATH (%v).\nInstall ffmpeg (includes ffprobe) and ensure it is in PATH.\n%s",
				bins[i], err, installHint())
		}
	}
	return nil
}

func installHint() string {
	switch runtime.GOOS {
	case "windows":
		return "Windows: choco install ffmpeg  OR  scoop install ffmpeg\nSee https://ffmpeg.org/download.html"
	case "darwin":
		return "macOS: brew install ffmpeg\nSee https://ffmpeg.org/download.html"
	default:
		return "Linux: install via your package manager (e.g. apt/yum/pacman)\nSee https://ffmpeg.org/download.html"
	}
}
