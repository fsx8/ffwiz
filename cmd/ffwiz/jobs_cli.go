package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/fsx8/ffwiz/internal/jobs"
)

// isSubcommand reports whether arg is one of ffwiz's top-level subcommands.
// Subcommands win over same-named files in the CWD; users can still open a
// file named "status" via "./status" or "-path status".
func isSubcommand(arg string) bool {
	switch arg {
	case "status", "cancel", "logs", "__worker":
		return true
	default:
		return false
	}
}

func runSubcommand(name string, args []string, stdout, stderr io.Writer) int {
	switch name {
	case "status":
		return runStatus(args, stdout, stderr)
	case "cancel":
		return runCancel(args, stdout, stderr)
	case "logs":
		return runLogs(args, stdout, stderr)
	case "__worker":
		return runWorker(args, stderr)
	default:
		fmt.Fprintf(stderr, "unknown subcommand: %s\n", name)
		return 2
	}
}

type statusArgs struct {
	id    string
	watch bool
	json  bool
}

func parseStatusArgs(args []string) (statusArgs, error) {
	var out statusArgs
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--watch", "-watch", "-w":
			out.watch = true
		case "--json", "-json":
			out.json = true
		case "-h", "--help":
			return out, flag.ErrHelp
		default:
			if strings.HasPrefix(a, "-") {
				return out, fmt.Errorf("unknown flag %q", a)
			}
			if out.id != "" {
				return out, fmt.Errorf("unexpected argument %q", a)
			}
			out.id = a
		}
	}
	return out, nil
}

func runStatus(args []string, stdout, stderr io.Writer) int {
	parsed, err := parseStatusArgs(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stdout, "usage: ffwiz status [id] [--watch] [--json]")
			return 0
		}
		fmt.Fprintf(stderr, "ffwiz status: %v\nusage: ffwiz status [id] [--watch] [--json]\n", err)
		return 2
	}

	store, err := jobs.Open()
	if err != nil {
		fmt.Fprintf(stderr, "ffwiz status: %v\n", err)
		return 1
	}

	renderOnce := func() (done bool, code int) {
		_, _ = store.Sweep()
		if parsed.id != "" {
			j, err := store.GetJob(parsed.id)
			if err != nil {
				fmt.Fprintf(stderr, "ffwiz status: job %q not found\n", parsed.id)
				return true, 1
			}
			if parsed.json {
				enc := json.NewEncoder(stdout)
				enc.SetIndent("", "  ")
				_ = enc.Encode(j)
			} else {
				fmt.Fprint(stdout, jobs.FormatJobDetail(j))
			}
			return j.State.Status.IsTerminal(), 0
		}

		all, err := store.ListJobs()
		if err != nil {
			fmt.Fprintf(stderr, "ffwiz status: %v\n", err)
			return true, 1
		}
		if parsed.json {
			if all == nil {
				all = []jobs.Job{}
			}
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(all)
		} else {
			fmt.Fprint(stdout, jobs.FormatStatusTable(all))
		}
		anyActive := false
		for _, j := range all {
			if j.State.Status.IsActive() && j.Alive {
				anyActive = true
				break
			}
		}
		return !anyActive, 0
	}

	if !parsed.watch {
		_, code := renderOnce()
		return code
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	isTTY := false
	if f, ok := stdout.(*os.File); ok {
		if fi, err := f.Stat(); err == nil && (fi.Mode()&os.ModeCharDevice) != 0 {
			isTTY = true
		}
	}

	for {
		if isTTY && !parsed.json {
			fmt.Fprint(stdout, "\033[H\033[2J")
		}
		done, code := renderOnce()
		if done || code != 0 {
			return code
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0
		case <-timer.C:
		}
	}
}

func runCancel(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(stderr, "usage: ffwiz cancel <id>")
		if len(args) == 1 {
			return 0
		}
		return 2
	}
	id := args[0]
	store, err := jobs.Open()
	if err != nil {
		fmt.Fprintf(stderr, "ffwiz cancel: %v\n", err)
		return 1
	}
	_, _ = store.Sweep()

	j, err := store.GetJob(id)
	if err != nil {
		fmt.Fprintf(stderr, "ffwiz cancel: job %q not found\n", id)
		return 1
	}
	if j.State.Status.IsTerminal() {
		fmt.Fprintf(stdout, "Job #%s is already %s.\n", id, j.State.Status)
		return 0
	}
	if err := store.RequestCancel(id); err != nil {
		fmt.Fprintf(stderr, "ffwiz cancel: %v\n", err)
		return 1
	}

	// Wait briefly for the worker to observe the cancel file and exit.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cur, err := store.GetJob(id); err == nil && cur.State.Status.IsTerminal() {
			if cur.State.Status == jobs.StatusCancelled {
				fmt.Fprintf(stdout, "Cancelled job #%s.\n", id)
			} else { // it ended before the request reached it
				fmt.Fprintf(stdout, "Job #%s is already %s.\n", id, cur.State.Status)
			}
			return 0
		}
		time.Sleep(100 * time.Millisecond)
	}
	fmt.Fprintf(stdout, "Cancel requested for job #%s.\n", id)
	return 0
}

func runLogs(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(stderr, "usage: ffwiz logs <id>")
		if len(args) == 1 {
			return 0
		}
		return 2
	}
	id := args[0]
	store, err := jobs.Open()
	if err != nil {
		fmt.Fprintf(stderr, "ffwiz logs: %v\n", err)
		return 1
	}
	_, _ = store.Sweep()
	if _, err := store.LoadPlan(id); err != nil {
		fmt.Fprintf(stderr, "ffwiz logs: job %q not found\n", id)
		return 1
	}
	content, err := store.ReadLog(id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stdout, "No log output yet for job #%s.\n", id)
			return 0
		}
		fmt.Fprintf(stderr, "ffwiz logs: %v\n", err)
		return 1
	}
	// The log quotes file names and tags, which must not control the terminal.
	for line := range strings.Lines(content) {
		fmt.Fprintln(stdout, jobs.SanitizeTerminalText(strings.ReplaceAll(line, "\t", "    ")))
	}
	return 0
}

func runWorker(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("__worker", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var jobID string
	fs.StringVar(&jobID, "job", "", "job id")
	if err := fs.Parse(args); err != nil || jobID == "" {
		return 2
	}
	store, err := jobs.Open()
	if err != nil {
		return 1
	}
	return jobs.RunWorker(store, jobID)
}
