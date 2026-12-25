package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fsx8/ffwiz/internal/jobs"
)

func TestSubcommandPrecedence(t *testing.T) {
	for _, sub := range []string{"status", "cancel", "logs", "__worker"} {
		if !isSubcommand(sub) {
			t.Errorf("expected %q to be recognized as subcommand", sub)
		}
	}
	for _, notSub := range []string{"./status", "/tmp/status", "-path", "--print", "movie.mp4"} {
		if isSubcommand(notSub) {
			t.Errorf("expected %q NOT to be recognized as subcommand", notSub)
		}
	}
}

func TestParseStatusArgs(t *testing.T) {
	got, err := parseStatusArgs([]string{"3", "--watch", "--json"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if got.id != "3" || !got.watch || !got.json {
		t.Fatalf("unexpected parsed args: %+v", got)
	}

	got, err = parseStatusArgs([]string{"--json", "7"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if got.id != "7" || !got.json || got.watch {
		t.Fatalf("unexpected parsed args: %+v", got)
	}

	if _, err := parseStatusArgs([]string{"--bogus"}); err == nil {
		t.Fatal("expected error on unknown flag")
	}
}

func TestSubcommandsDoNotCreateFFmpegLog(t *testing.T) {
	work := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(work); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv(jobs.EnvStateDir, stateDir)

	var out, errBuf bytes.Buffer
	if code := runStatus(nil, &out, &errBuf); code != 0 {
		t.Fatalf("status exit %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "No background jobs") {
		t.Fatalf("unexpected empty status: %q", out.String())
	}

	// Create a job and check status --json and logs.
	store, err := jobs.OpenAt(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	j, err := store.CreateJob(jobs.Plan{Kind: jobs.KindSingle, Title: "Test", InputLabel: "a.mp4"})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(store.LogPath(j.Plan.ID), []byte("ffmpeg line 1\n"), 0o600)

	out.Reset()
	errBuf.Reset()
	if code := runStatus([]string{j.Plan.ID, "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("status --json exit %d: %s", code, errBuf.String())
	}
	var parsed jobs.Job
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out.String())
	}
	if parsed.Plan.ID != j.Plan.ID {
		t.Fatalf("got ID %q, want %q", parsed.Plan.ID, j.Plan.ID)
	}

	out.Reset()
	errBuf.Reset()
	if code := runLogs([]string{j.Plan.ID}, &out, &errBuf); code != 0 {
		t.Fatalf("logs exit %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "ffmpeg line 1") {
		t.Fatalf("unexpected logs output: %q", out.String())
	}

	if _, err := os.Stat(filepath.Join(work, "ffmpeg_log.txt")); !os.IsNotExist(err) {
		t.Fatalf("subcommands must not create ffmpeg_log.txt")
	}
}
