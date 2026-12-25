package execx

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestTrackedRunnerIsAwaited(t *testing.T) {
	if os.Getenv("FFWIZ_TEST_SLEEP") != "" {
		time.Sleep(time.Minute)
		return
	}
	t.Setenv("FFWIZ_TEST_SLEEP", "1")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	var inFlight InFlight
	if !inFlight.Wait(0) {
		t.Fatal("nothing is running yet")
	}
	started := make(chan int, 1)
	exited := false
	r := Tracked(NewWithOptions(Options{
		OnStart: func(pid int) { started <- pid },
		OnExit:  func(int) { exited = true },
	}), &inFlight)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_, _, _ = r.Run(ctx, Cmd{Name: self, Args: []string{"-test.run=^TestTrackedRunnerIsAwaited$"}})
	}()
	<-started
	if inFlight.Wait(50 * time.Millisecond) {
		t.Fatal("Wait returned while the probe was running")
	}
	cancel()
	if !inFlight.Wait(10 * time.Second) {
		t.Fatal("the cancelled probe was not reported as gone")
	}
	if !exited {
		t.Fatal("OnExit was not called")
	}
}
