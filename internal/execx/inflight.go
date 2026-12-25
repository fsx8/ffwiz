package execx

import (
	"context"
	"sync"
	"time"
)

// InFlight counts running work so that shutdown can wait for it. Unlike a
// sync.WaitGroup, work may start while somebody is already waiting.
type InFlight struct {
	mu   sync.Mutex
	n    int
	idle chan struct{} // closed when n returns to 0
}

func (f *InFlight) Add() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n == 0 {
		f.idle = make(chan struct{})
	}
	f.n++
}

func (f *InFlight) Done() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n--
	if f.n == 0 {
		close(f.idle)
	}
}

// Wait blocks until nothing is running and reports whether that happened
// within timeout.
func (f *InFlight) Wait(timeout time.Duration) bool {
	deadline := time.After(timeout)
	for {
		f.mu.Lock()
		n, idle := f.n, f.idle
		f.mu.Unlock()
		if n == 0 {
			return true
		}
		select {
		case <-idle:
		case <-deadline:
			return false
		}
	}
}

type trackedRunner struct {
	Runner
	inFlight *InFlight
}

// Tracked returns a Runner that counts every command, probes included, in f
// until its process is gone. It is a pointer so that it can be a map key, as the
// encoder detection cache needs.
func Tracked(r Runner, f *InFlight) Runner { return &trackedRunner{r, f} }

func (r *trackedRunner) Run(ctx context.Context, cmd Cmd) (string, string, error) {
	r.inFlight.Add()
	defer r.inFlight.Done()
	return r.Runner.Run(ctx, cmd)
}

func (r *trackedRunner) RunStreaming(ctx context.Context, cmd Cmd, onStdout, onStderr func(line string)) (int, error) {
	r.inFlight.Add()
	defer r.inFlight.Done()
	return r.Runner.RunStreaming(ctx, cmd, onStdout, onStderr)
}
