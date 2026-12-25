package jobs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

// StepsRunOptions configures RunSteps for foreground or background execution.
type StepsRunOptions struct {
	UseTempOutput bool
	TempTag       string // Plan.TempTag
	FinalOutput   string
	TempPaths     []string

	OnStepStart func(index int, step PlanStep)
	OnProgress  func(line string)
	OnStderr    func(line string)
	// OnTempOutput reports a temporary file before it is written (active) and
	// after it is gone.
	OnTempOutput func(path string, active bool)
}

// StepsResult is the outcome of RunSteps.
type StepsResult struct {
	ExitCode int
	Err      error
}

// IsCompleteExit reports whether (exitCode, err) represents a completed ffmpeg
// invocation whose output is valid (including exit 0 paired with
// exec.ErrWaitDelay when a grandchild held pipes open after ffmpeg exited).
func IsCompleteExit(exitCode int, err error) bool {
	if err == nil {
		return true
	}
	return exitCode == 0 && errors.Is(err, exec.ErrWaitDelay)
}

// OutputPathFromArgs extracts the output file named by the last -y flag, or "".
func OutputPathFromArgs(args []string) string {
	out := ""
	for i, a := range args {
		if a == "-y" && i+1 < len(args) {
			out = args[i+1]
		}
	}
	return out
}

// RunSteps executes one or more ffmpeg commands sequentially. Both foreground
// exec/seq screens and the background worker use this implementation.
func RunSteps(ctx context.Context, runner execx.Runner, steps []PlanStep, opts StepsRunOptions) StepsResult {
	defer func() {
		for _, tp := range opts.TempPaths {
			if tp != "" {
				_ = os.RemoveAll(tp)
			}
		}
	}()

	if runner == nil {
		return StepsResult{Err: errors.New("no runner configured")}
	}

	finalOut := opts.FinalOutput
	if finalOut == "" {
		for i := len(steps) - 1; i >= 0; i-- {
			if p := OutputPathFromArgs(steps[i].Cmd.Args); p != "" {
				finalOut = p
				break
			}
		}
	}

	var (
		outExisted  bool
		outModified time.Time
		tmpOut      string
	)
	if opts.UseTempOutput && finalOut != "" {
		tmpOut = TempOutputPath(opts.TempTag, finalOut)
	} else if finalOut != "" {
		if fi, err := os.Stat(finalOut); err == nil {
			outExisted, outModified = true, fi.ModTime()
		}
	}

	cleanupPartial := func() {
		if tmpOut != "" {
			_ = os.Remove(tmpOut)
			if opts.OnTempOutput != nil {
				opts.OnTempOutput(tmpOut, false)
			}
			return
		}
		if finalOut == "" {
			return
		}
		fi, err := os.Stat(finalOut)
		if err != nil {
			return
		}
		if outExisted && fi.ModTime().Equal(outModified) {
			return
		}
		_ = os.Remove(finalOut)
	}

	var wroteTemp bool
	for i, step := range steps {
		if i > 0 && ctx.Err() != nil {
			cleanupPartial()
			return StepsResult{ExitCode: -1, Err: ctx.Err()}
		}

		args := append([]string(nil), step.Cmd.Args...)
		if tmpOut != "" && stepWritesOutput(step, finalOut) {
			if replaceLastOutputArg(args, finalOut, tmpOut) {
				wroteTemp = true
				if opts.OnTempOutput != nil {
					opts.OnTempOutput(tmpOut, true)
				}
			}
		}

		if opts.OnStepStart != nil {
			opts.OnStepStart(i, step)
		}

		streamCmd := execx.Cmd{Name: step.Cmd.Name, Args: ffx.AddProgressArgs(args)}
		exitCode, err := runner.RunStreaming(ctx, streamCmd, opts.OnProgress, opts.OnStderr)
		if err != nil {
			if IsCompleteExit(exitCode, err) {
				// Exit 0 with ErrWaitDelay: output is complete.
				continue
			}
			cleanupPartial()
			return StepsResult{ExitCode: exitCode, Err: err}
		}
	}

	if wroteTemp && tmpOut != "" && finalOut != "" {
		if err := commitOutput(tmpOut, finalOut); err != nil {
			_ = os.Remove(tmpOut)
			if opts.OnTempOutput != nil {
				opts.OnTempOutput(tmpOut, false)
			}
			return StepsResult{ExitCode: 1, Err: err}
		}
		if opts.OnTempOutput != nil {
			opts.OnTempOutput(tmpOut, false)
		}
	}

	return StepsResult{}
}

// commitOutput gives a finished file its real name. It is flushed first:
// otherwise a power cut could leave a truncated file under that name.
func commitOutput(tmp, final string) error {
	syncFile(tmp)
	return ReplaceFile(tmp, final)
}

// syncFile flushes a file to disk, best effort (some network filesystems
// refuse).
func syncFile(path string) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return
	}
	_ = f.Sync()
	_ = f.Close()
}

func stepWritesOutput(step PlanStep, finalOut string) bool {
	if finalOut == "" {
		return false
	}
	if step.WritesOutput {
		return true
	}
	if len(step.Cmd.Args) > 0 && step.Cmd.Args[len(step.Cmd.Args)-1] == finalOut {
		return true
	}
	return false
}

func replaceLastOutputArg(args []string, finalOut, tmpOut string) bool {
	for i := len(args) - 1; i >= 0; i-- {
		if args[i] == finalOut {
			args[i] = tmpOut
			return true
		}
	}
	return false
}
