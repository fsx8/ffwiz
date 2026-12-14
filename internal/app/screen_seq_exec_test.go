package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fsx8/ffwiz/internal/execx"
)

type seqFakeRunner struct {
	calls    []execx.Cmd
	failStep int // 0-based step index to fail; <0 = succeed all
}

func (f *seqFakeRunner) Run(ctx context.Context, cmd execx.Cmd) (string, string, error) {
	return "", "", nil
}

func (f *seqFakeRunner) RunStreaming(ctx context.Context, cmd execx.Cmd, onStdout, onStderr func(string)) (int, error) {
	idx := len(f.calls)
	f.calls = append(f.calls, cmd)
	if onStderr != nil {
		onStderr("stderr from step")
	}
	if f.failStep == idx {
		return 1, errors.New("boom")
	}
	return 0, nil
}

func TestSeqExecModel_RunsStepsAndCleansUp(t *testing.T) {
	tmpDir := t.TempDir()
	marker := filepath.Join(tmpDir, "pass.log")
	if err := os.WriteFile(marker, []byte("stats"), 0o644); err != nil {
		t.Fatal(err)
	}
	runner := &seqFakeRunner{failStep: -1}
	cleaned := false
	steps := []seqExecStep{
		{title: "Pass 1", cmd: execx.Cmd{Name: "ffmpeg", Args: []string{"-i", "in.mp4", "-pass", "1", "-f", "null", "-"}}},
		{title: "Pass 2", cmd: execx.Cmd{Name: "ffmpeg", Args: []string{"-i", "in.mp4", "-pass", "2", "-y", filepath.Join(tmpDir, "out.mp4")}}},
	}
	m := newSeqExecScreen(Config{Runner: runner}, steps, 10*time.Second, func() {
		cleaned = true
		_ = os.RemoveAll(tmpDir)
	})
	m.Init()

	select {
	case <-m.exitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("seqExecModel did not finish")
	}
	if len(runner.calls) != 2 {
		t.Fatalf("expected 2 ffmpeg calls, got %d", len(runner.calls))
	}
	if !cleaned {
		t.Fatal("expected cleanup hook to run")
	}
	if _, err := os.Stat(tmpDir); !os.IsNotExist(err) {
		t.Fatalf("expected temp dir to be removed, stat err = %v", err)
	}
}

func TestSeqExecModel_StopsAfterFailedPassAndCleansUp(t *testing.T) {
	runner := &seqFakeRunner{failStep: 0}
	cleaned := false
	steps := []seqExecStep{
		{title: "Pass 1", cmd: execx.Cmd{Name: "ffmpeg", Args: []string{"-i", "in.mp4", "-f", "null", "-"}}},
		{title: "Pass 2", cmd: execx.Cmd{Name: "ffmpeg", Args: []string{"-i", "in.mp4", "-y", "out.mp4"}}},
	}
	m := newSeqExecScreen(Config{Runner: runner}, steps, 10*time.Second, func() { cleaned = true })
	m.Init()

	select {
	case <-m.exitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("seqExecModel did not finish")
	}
	if len(runner.calls) != 1 {
		t.Fatalf("expected pass 2 to be skipped after pass 1 failed, got %d calls", len(runner.calls))
	}
	if !cleaned {
		t.Fatal("expected cleanup hook to run even on failure")
	}
}
