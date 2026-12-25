package jobs

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Retry starts a finished job again from zero as a new job.
func Retry(store *Store, plan Plan) (Job, error) {
	fresh, err := retryPlan(plan)
	if err != nil {
		return Job{}, err
	}
	job, err := StartJob(store, fresh)
	if err != nil {
		removeAll(fresh.TempPaths)
	}
	return job, err
}

// retryPlan copies a plan and recreates its temporary paths, which the first
// run deleted. Only the base name changes, so replacing that in the arguments
// also works where the path was escaped for ffmpeg.
func retryPlan(plan Plan) (Plan, error) {
	plan.ID = ""
	plan.SubmittedAt = time.Time{}
	plan.OriginTTY = "" // the line belongs to the terminal that retried
	plan.OriginPIDs = nil

	var paths, renames []string
	files := map[string]string{}
	for _, old := range plan.TempPaths {
		content, isFile := plan.TempFiles[old]
		fresh, err := recreateTemp(filepath.Dir(old), content, isFile)
		if err != nil {
			removeAll(paths)
			return Plan{}, err
		}
		paths = append(paths, fresh)
		if isFile {
			files[fresh] = content
		}
		renames = append(renames, filepath.Base(old), filepath.Base(fresh))
	}
	plan.TempPaths, plan.TempFiles = paths, files

	replacer := strings.NewReplacer(renames...)
	steps := make([]PlanStep, len(plan.Steps))
	for i, step := range plan.Steps {
		args := make([]string, len(step.Cmd.Args))
		for k, a := range step.Cmd.Args {
			args[k] = replacer.Replace(a)
		}
		step.Cmd.Args = args
		steps[i] = step
	}
	plan.Steps = steps
	return plan, nil
}

func recreateTemp(dir, content string, isFile bool) (string, error) {
	if !isFile {
		return os.MkdirTemp(dir, "ffwiz-retry-*")
	}
	f, err := os.CreateTemp(dir, "ffwiz-retry-*.txt")
	if err != nil {
		return "", err
	}
	_, werr := f.WriteString(content)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(f.Name())
		return "", werr
	}
	return f.Name(), nil
}

func removeAll(paths []string) {
	for _, p := range paths {
		if p != "" {
			_ = os.RemoveAll(p)
		}
	}
}
