package execx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

type Cmd struct {
	Name string
	Args []string
}

// ShellQuote quotes a single argument for copy-paste into POSIX shells.
// Simple tokens containing only [A-Za-z0-9_@%+=:,./-] pass through unquoted;
// empty strings and tokens containing spaces, quotes, brackets, globs, or
// shell metacharacters are single-quoted with embedded single quotes escaped.
func ShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		isSafe := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '_' || c == '@' || c == '%' || c == '+' ||
			c == '=' || c == ':' || c == ',' || c == '.' ||
			c == '/' || c == '-'
		if !isSafe {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('\'')
	for i := 0; i < len(s); i++ {
		if s[i] == '\'' {
			b.WriteString(`'\''`)
		} else {
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('\'')
	return b.String()
}

func (c Cmd) String() string {
	var b strings.Builder
	b.WriteString(ShellQuote(c.Name))
	for _, a := range c.Args {
		b.WriteByte(' ')
		b.WriteString(ShellQuote(a))
	}
	return b.String()
}

// FormatTwoPassScript renders a self-contained POSIX shell snippet for a
// two-pass ffmpeg command pair whose passlog paths start with passDir. It
// creates a private temporary directory at execution time (via mktemp -d) and
// removes it on subshell exit, so printed or copied commands never collide or
// reference an already-deleted directory.
func FormatTwoPassScript(p1, p2 Cmd, passDir string) string {
	render := func(c Cmd) string {
		var b strings.Builder
		b.WriteString(ShellQuote(c.Name))
		for _, a := range c.Args {
			b.WriteByte(' ')
			b.WriteString(shellQuoteWithVar(a, passDir, "$PASSDIR"))
		}
		return b.String()
	}
	return `PASSDIR=$(mktemp -d) && (trap 'rm -rf "$PASSDIR"' EXIT; ` + render(p1) + ` && ` + render(p2) + `)`
}

// FormatConcatScript renders a self-contained single-line POSIX shell snippet
// for a lossless concat-demuxer ffmpeg command whose list path contains
// placeholder. Each non-empty line of concatList is passed as a separate
// argument to `printf '%s\n'` so the rendered script contains no raw newlines
// and survives single-line terminal previews (sanitizeDisplay) verbatim.
func FormatConcatScript(concatList string, cmd Cmd, listPlaceholder string) string {
	var b strings.Builder
	b.WriteString(ShellQuote(cmd.Name))
	for _, a := range cmd.Args {
		b.WriteByte(' ')
		b.WriteString(shellQuoteWithVar(a, listPlaceholder, "$CONCATLIST"))
	}
	var lines strings.Builder
	for _, line := range strings.Split(strings.TrimSuffix(concatList, "\n"), "\n") {
		if line == "" {
			continue
		}
		lines.WriteByte(' ')
		lines.WriteString(ShellQuote(line))
	}
	return `CONCATLIST=$(mktemp) && (trap 'rm -f "$CONCATLIST"' EXIT; printf '%s\n'` + lines.String() + ` > "$CONCATLIST" && ` + b.String() + `)`
}

// shellQuoteWithVar shell-quotes arg while replacing every occurrence of
// literal needle with an unquoted double-quoted shell variable expansion
// (e.g. `"$PASSDIR"`).
func shellQuoteWithVar(arg, needle, shellVar string) string {
	if needle == "" || !strings.Contains(arg, needle) {
		return ShellQuote(arg)
	}
	var b strings.Builder
	rest := arg
	for {
		idx := strings.Index(rest, needle)
		if idx < 0 {
			if rest != "" {
				b.WriteString(ShellQuote(rest))
			}
			break
		}
		if idx > 0 {
			b.WriteString(ShellQuote(rest[:idx]))
		}
		b.WriteByte('"')
		b.WriteString(shellVar)
		b.WriteByte('"')
		rest = rest[idx+len(needle):]
	}
	return b.String()
}

type Runner interface {
	Run(ctx context.Context, cmd Cmd) (stdout string, stderr string, err error)
	// RunStreaming delivers split lines from the child's stderr (and stdout,
	// when onStdout is set; nil means drain-and-discard). Either callback may
	// be nil.
	RunStreaming(ctx context.Context, cmd Cmd, onStdout, onStderr func(line string)) (exitCode int, err error)
}

type Options struct {
	// KillOnParentDeath ensures child processes die if the parent process
	// is hard-killed where the OS supports it (Linux Pdeathsig with a locked
	// OS thread; Windows kill-on-close Job Object).
	KillOnParentDeath bool
	// HideWindow suppresses console windows for child processes on Windows.
	HideWindow bool
	// Dir sets the working directory of spawned commands when non-empty.
	Dir string
	// OnStart is called with the child PID right after Start succeeds.
	OnStart func(pid int)
	// OnExit is called with the same PID once the child is gone.
	OnExit func(pid int)
}

type runner struct {
	opts Options
}

func New() Runner { return runner{} }

func NewWithOptions(opts Options) Runner { return runner{opts: opts} }

// waitDelay bounds os/exec's Wait once the process exits or the context
// is cancelled: exec's managed copying goroutines get this long to reach
// EOF before their pipe ends are force-closed, so a grandchild inheriting
// the output pipes cannot hang the caller forever. The machinery only
// applies to I/O that exec itself copies (Run's buffers, RunStreaming's
// io.Pipes) — StdoutPipe/StderrPipe hand an *os.File straight to the
// child and leave exec without copying goroutines to bound.
const waitDelay = 5 * time.Second

func (r runner) prepareCmd(c *exec.Cmd) {
	if r.opts.Dir != "" {
		c.Dir = r.opts.Dir
	}
	setProcessGroup(c, r.opts)
	c.WaitDelay = waitDelay
}

func (r runner) Run(ctx context.Context, cmd Cmd) (string, string, error) {
	if r.opts.KillOnParentDeath && needsLockedOSThread {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
	}
	c := exec.CommandContext(ctx, cmd.Name, cmd.Args...)
	r.prepareCmd(c)
	var outBuf, errBuf bytes.Buffer
	c.Stdout = &outBuf
	c.Stderr = &errBuf
	if err := c.Start(); err != nil {
		return "", "", err
	}
	if r.opts.KillOnParentDeath {
		attachChildToJob(c)
	}
	if r.opts.OnStart != nil && c.Process != nil {
		r.opts.OnStart(c.Process.Pid)
	}
	if r.opts.OnExit != nil && c.Process != nil {
		defer r.opts.OnExit(c.Process.Pid)
	}
	err := c.Wait()
	return outBuf.String(), errBuf.String(), err
}

func (r runner) RunStreaming(ctx context.Context, cmd Cmd, onStdout, onStderr func(line string)) (int, error) {
	if r.opts.KillOnParentDeath && needsLockedOSThread {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
	}
	c := exec.CommandContext(ctx, cmd.Name, cmd.Args...)
	r.prepareCmd(c)

	// The child's output is routed through io.Pipes rather than
	// StdoutPipe/StderrPipe. StdoutPipe would pass the pipe write-end to
	// the child as a raw *os.File, leaving exec without copying
	// goroutines — then a grandchild inheriting the write-ends after the
	// process exits keeps the readers from ever seeing EOF, and WaitDelay
	// (which exists precisely to bound that) never applies because it only
	// guards exec-managed copying goroutines. With io.Pipes (or io.Discard
	// when a callback is nil), exec copies the child's output itself, Wait
	// returns within waitDelay of the process exiting (force-closing exec's
	// pipe end, classified as exec.ErrWaitDelay), and every byte the child
	// produced before exiting is forwarded to the readers before Wait
	// returns — no tail loss.
	var outR, errR *io.PipeReader
	var outW, errW *io.PipeWriter
	if onStdout != nil {
		outR, outW = io.Pipe()
		c.Stdout = outW
	} else {
		c.Stdout = io.Discard
	}
	if onStderr != nil {
		errR, errW = io.Pipe()
		c.Stderr = errW
	} else {
		c.Stderr = io.Discard
	}

	if err := c.Start(); err != nil {
		if outR != nil {
			outR.Close()
			outW.Close()
		}
		if errR != nil {
			errR.Close()
			errW.Close()
		}
		return 0, err
	}
	if r.opts.KillOnParentDeath {
		attachChildToJob(c)
	}
	if r.opts.OnStart != nil && c.Process != nil {
		r.opts.OnStart(c.Process.Pid)
	}
	if r.opts.OnExit != nil && c.Process != nil {
		defer r.opts.OnExit(c.Process.Pid)
	}

	var wg sync.WaitGroup
	if outR != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			scanLines(outR, onStdout)
		}()
	}
	if errR != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			scanLines(errR, onStderr)
		}()
	}

	// Wait runs concurrently with the readers: exec's copying goroutines
	// serialize the data through the io.Pipes, so Wait closing exec's side
	// of the kernel pipes cannot race with these reads (unlike
	// StdoutPipe, where Wait closes the very descriptors the caller
	// reads). Cancelling the context kills the whole process group
	// (platform-specific Cancel), so a cancelled run exits here too.
	waitErr := c.Wait()

	// Unblock the readers if Wait gave up on them (a grandchild still
	// holding the write-ends); a no-op once they saw EOF.
	if outR != nil {
		outR.Close()
	}
	if errR != nil {
		errR.Close()
	}
	wg.Wait()
	if outW != nil {
		outW.Close()
	}
	if errW != nil {
		errW.Close()
	}

	if waitErr != nil {
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			return ee.ExitCode(), fmt.Errorf("command failed (exit %d): %w", ee.ExitCode(), waitErr)
		}
		return 0, waitErr
	}
	return 0, nil
}

func scanLines(r io.Reader, cb func(line string)) {
	if cb == nil {
		_, _ = io.Copy(io.Discard, r)
		return
	}
	buf := make([]byte, 4096)
	var lineBuf bytes.Buffer
	// skipLF folds a LF directly following a CR into the same line end.
	skipLF := false
	for {
		n, readErr := r.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			for len(chunk) > 0 {
				if skipLF {
					skipLF = false
					if chunk[0] == '\n' {
						chunk = chunk[1:]
						continue
					}
				}
				idx := bytes.IndexAny(chunk, "\r\n")
				if idx < 0 {
					lineBuf.Write(chunk)
					break
				}
				if lineBuf.Len() == 0 {
					cb(string(chunk[:idx]))
				} else {
					lineBuf.Write(chunk[:idx])
					cb(lineBuf.String())
					lineBuf.Reset()
				}
				if chunk[idx] == '\r' {
					skipLF = true
				}
				chunk = chunk[idx+1:]
			}
		}
		if readErr != nil {
			if lineBuf.Len() > 0 {
				cb(lineBuf.String())
			}
			break
		}
	}
}
