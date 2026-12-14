package execx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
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
	var b bytes.Buffer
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
	var b bytes.Buffer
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
		var b bytes.Buffer
		b.WriteString(ShellQuote(c.Name))
		for _, a := range c.Args {
			b.WriteByte(' ')
			b.WriteString(shellQuoteWithVar(a, passDir, "$PASSDIR"))
		}
		return b.String()
	}
	return `PASSDIR=$(mktemp -d) && (trap 'rm -rf "$PASSDIR"' EXIT; ` + render(p1) + ` && ` + render(p2) + `)`
}

// shellQuoteWithVar shell-quotes arg while replacing every occurrence of
// literal needle with an unquoted double-quoted shell variable expansion
// (e.g. `"$PASSDIR"`).
func shellQuoteWithVar(arg, needle, shellVar string) string {
	if needle == "" || !bytes.Contains([]byte(arg), []byte(needle)) {
		return ShellQuote(arg)
	}
	var b bytes.Buffer
	rest := arg
	for {
		idx := bytes.Index([]byte(rest), []byte(needle))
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

type runner struct{}

func New() Runner { return runner{} }

// waitDelay bounds os/exec's Wait once the process exits or the context
// is cancelled: exec's managed copying goroutines get this long to reach
// EOF before their pipe ends are force-closed, so a grandchild inheriting
// the output pipes cannot hang the caller forever. The machinery only
// applies to I/O that exec itself copies (Run's buffers, RunStreaming's
// io.Pipes) — StdoutPipe/StderrPipe hand an *os.File straight to the
// child and leave exec without copying goroutines to bound.
const waitDelay = 5 * time.Second

func prepareCmd(c *exec.Cmd) {
	setProcessGroup(c)
	c.WaitDelay = waitDelay
}

func (runner) Run(ctx context.Context, cmd Cmd) (string, string, error) {
	c := exec.CommandContext(ctx, cmd.Name, cmd.Args...)
	prepareCmd(c)
	var outBuf, errBuf bytes.Buffer
	c.Stdout = &outBuf
	c.Stderr = &errBuf
	err := c.Run()
	return outBuf.String(), errBuf.String(), err
}

func (runner) RunStreaming(ctx context.Context, cmd Cmd, onStdout, onStderr func(line string)) (int, error) {
	c := exec.CommandContext(ctx, cmd.Name, cmd.Args...)
	prepareCmd(c)

	// The child's output is routed through io.Pipes rather than
	// StdoutPipe/StderrPipe. StdoutPipe would pass the pipe write-end to
	// the child as a raw *os.File, leaving exec without copying
	// goroutines — then a grandchild inheriting the write-ends after the
	// process exits keeps the readers from ever seeing EOF, and WaitDelay
	// (which exists precisely to bound that) never applies because it only
	// guards exec-managed copying goroutines. With the io.Pipes, exec
	// copies the child's output itself, Wait returns within waitDelay of
	// the process exiting (force-closing exec's pipe end, classified as
	// exec.ErrWaitDelay), and every byte the child produced before exiting
	// is forwarded to the readers before Wait returns — no tail loss.
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	c.Stdout = outW
	c.Stderr = errW

	if err := c.Start(); err != nil {
		outR.Close()
		outW.Close()
		errR.Close()
		errW.Close()
		return 0, err
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		scanLines(outR, onStdout)
	}()
	go func() {
		defer wg.Done()
		scanLines(errR, onStderr)
	}()

	// Wait runs concurrently with the readers: exec's copying goroutines
	// serialize the data through the io.Pipes, so Wait closing exec's side
	// of the kernel pipes cannot race with these reads (unlike
	// StdoutPipe, where Wait closes the very descriptors the caller
	// reads). Cancelling the context kills the whole process group
	// (platform-specific Cancel), so a cancelled run exits here too.
	waitCh := make(chan error, 1)
	go func() { waitCh <- c.Wait() }()

	waitErr := <-waitCh

	// Unblock the readers if Wait gave up on them (a grandchild still
	// holding the write-ends); a no-op once they saw EOF.
	outR.Close()
	errR.Close()
	wg.Wait()
	outW.Close()
	errW.Close()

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
	flush := func() {
		cb(lineBuf.String())
		lineBuf.Reset()
	}
	// skipLF folds a LF directly following a CR into the same line end.
	skipLF := false
	for {
		n, readErr := r.Read(buf)
		if n > 0 {
			for _, ch := range buf[:n] {
				if skipLF {
					skipLF = false
					if ch == '\n' {
						continue
					}
				}
				switch ch {
				case '\n':
					flush()
				case '\r':
					// Bare CR is a line end too (e.g. ffmpeg status output
					// when -nostats is absent); fold a following LF.
					flush()
					skipLF = true
				default:
					lineBuf.WriteByte(ch)
				}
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
