package app

import (
	"context"
	"fmt"
	"log"
	"runtime"
	"sync"

	"github.com/fsx8/ffwiz/internal/execx"
	"github.com/fsx8/ffwiz/internal/ffprobe"
)

type Config struct {
	Logger      *log.Logger
	Runner      execx.Runner
	Prober      ffprobe.Prober
	InitialPath string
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
