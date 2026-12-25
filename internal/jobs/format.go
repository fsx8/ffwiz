package jobs

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// SanitizeTerminalText strips all C0/C1 control characters, DEL, and ANSI/OSC
// escape sequences from untrusted text (such as filenames) before writing to
// a terminal or formatting a completion line.
func SanitizeTerminalText(s string) string {
	clean := true
	for i := 0; i < len(s); {
		b := s[i]
		if b < 0x80 {
			if b < 0x20 || b == 0x7f {
				clean = false
				break
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size == 1) || (r >= 0x80 && r <= 0x9f) {
			clean = false
			break
		}
		i += size
	}
	if clean {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	r := []rune(s)
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c == 0x1b: // ESC
			if i+1 >= len(r) {
				i = len(r)
				break
			}
			i++
			switch r[i] {
			case '[': // CSI
				for i++; i < len(r); i++ {
					if r[i] >= 0x40 && r[i] <= 0x7e {
						break
					}
				}
			case ']': // OSC
				for ; i < len(r); i++ {
					if r[i] == 0x07 {
						break
					}
					if r[i] == 0x1b && i+1 < len(r) && r[i+1] == '\\' {
						i++
						break
					}
				}
			default:
				j := i
				intermediates := 0
				for ; j < len(r) && r[j] >= 0x20 && r[j] <= 0x2f; j++ {
					intermediates++
				}
				if intermediates > 0 && j < len(r) && r[j] >= 0x30 && r[j] <= 0x7e {
					i = j
				}
			}
		case c < 0x20 || c == 0x7f || (c >= 0x80 && c <= 0x9f):
			// strip control characters including \r, \n, \t
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// TruncateLabel shortens s to at most n characters.
func TruncateLabel(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// FormatDurationShort formats a duration concisely like "23m10s", "1h02m05s", "42s".
func FormatDurationShort(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int(d.Seconds() + 0.5)
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	switch {
	case h > 0:
		return fmt.Sprintf("%dh%02dm%02ds", h, m, s)
	case m > 0:
		return fmt.Sprintf("%dm%02ds", m, s)
	default:
		return fmt.Sprintf("%ds", s)
	}
}

// FormatCompletionLine builds the single plain completion line for a finished job.
func FormatCompletionLine(j Job) string {
	in := SanitizeTerminalText(j.Plan.InputLabel)
	if in == "" {
		in = SanitizeTerminalText(j.Plan.Title)
	}
	out := SanitizeTerminalText(filepath.Base(j.Plan.OutputPath))
	elapsed := time.Duration(0)
	if !j.State.StartedAt.IsZero() && !j.State.FinishedAt.IsZero() {
		elapsed = j.State.FinishedAt.Sub(j.State.StartedAt)
	} else if !j.Plan.SubmittedAt.IsZero() && !j.State.FinishedAt.IsZero() {
		elapsed = j.State.FinishedAt.Sub(j.Plan.SubmittedAt)
	}

	switch j.State.Status {
	case StatusDone:
		if j.Plan.Kind == KindBatch {
			if j.State.BatchFail > 0 {
				return fmt.Sprintf("ffwiz: done batch %s (%d ok, %d failed, %d skipped, %s)",
					in, j.State.BatchOK, j.State.BatchFail, j.State.BatchSkipped, FormatDurationShort(elapsed))
			}
			return fmt.Sprintf("ffwiz: done batch %s (%d files, %s)",
				in, j.State.BatchOK, FormatDurationShort(elapsed))
		}
		if out != "" && out != "." {
			return fmt.Sprintf("ffwiz: done %s -> %s (%s)", in, out, FormatDurationShort(elapsed))
		}
		return fmt.Sprintf("ffwiz: done %s (%s)", in, FormatDurationShort(elapsed))
	case StatusFailed:
		return fmt.Sprintf("ffwiz: FAILED %s - see: ffwiz logs %s", in, j.Plan.ID)
	case StatusInterrupted:
		return fmt.Sprintf("ffwiz: interrupted %s - see: ffwiz status %s", in, j.Plan.ID)
	case StatusCancelled:
		return fmt.Sprintf("ffwiz: cancelled %s (#%s)", in, j.Plan.ID)
	default:
		return ""
	}
}

// FormatJobProgress returns a compact progress string for status tables and UI lists.
func FormatJobProgress(j Job) string {
	st := j.State
	switch st.Status {
	case StatusQueued:
		return "queued"
	case StatusDone:
		if j.Plan.Kind == KindBatch {
			return fmt.Sprintf("100%% (%d ok, %d fail, %d skip)", st.BatchOK, st.BatchFail, st.BatchSkipped)
		}
		return "100%"
	case StatusFailed:
		return "failed"
	case StatusCancelled:
		return "cancelled"
	case StatusInterrupted:
		return "interrupted"
	}

	// Running
	var parts []string
	if j.Plan.Kind == KindBatch {
		if st.BatchTotal > 0 && st.BatchIndex > 0 {
			parts = append(parts, fmt.Sprintf("file %d/%d", st.BatchIndex, st.BatchTotal))
		}
		if st.Progress > 0 {
			parts = append(parts, fmt.Sprintf("%3.0f%%", st.Progress*100))
		}
	} else {
		if st.StepCount > 1 {
			parts = append(parts, fmt.Sprintf("pass %d/%d", st.StepIndex+1, st.StepCount))
		}
		if st.Progress > 0 {
			parts = append(parts, fmt.Sprintf("%3.0f%%", st.Progress*100))
		} else if st.OutTimeSec > 0 {
			parts = append(parts, FormatDurationShort(time.Duration(st.OutTimeSec*float64(time.Second))))
		}
	}
	if st.Speed > 0 {
		parts = append(parts, fmt.Sprintf("%.1fx", st.Speed))
	}
	if st.ETASec > 0 {
		parts = append(parts, "ETA "+FormatDurationShort(time.Duration(st.ETASec*float64(time.Second))))
	}
	if len(parts) == 0 {
		return "starting…"
	}
	return strings.Join(parts, "  ")
}

// FormatStatusTable formats a human-readable summary of all jobs for `ffwiz status`.
func FormatStatusTable(jobs []Job) string {
	if len(jobs) == 0 {
		return "No background jobs.\n"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%-4s  %-11s  %-30s  %s\n", "ID", "STATUS", "JOB", "PROGRESS")
	for _, j := range jobs {
		label := SanitizeTerminalText(j.Plan.InputLabel)
		if label == "" {
			label = SanitizeTerminalText(j.Plan.Title)
		}
		label = TruncateLabel(label, 30)
		fmt.Fprintf(&sb, "%-4s  %-11s  %-30s  %s\n",
			j.Plan.ID, string(j.State.Status), label, FormatJobProgress(j))
	}
	return sb.String()
}

// FormatJobDetail formats a detailed multi-line status view for `ffwiz status <id>`.
func FormatJobDetail(j Job) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Job #%s  [%s]\n", j.Plan.ID, j.State.Status)
	fmt.Fprintf(&sb, "Title:   %s\n", SanitizeTerminalText(j.Plan.Title))
	if j.Plan.InputLabel != "" {
		fmt.Fprintf(&sb, "Input:   %s\n", SanitizeTerminalText(j.Plan.InputLabel))
	}
	if j.Plan.OutputPath != "" {
		fmt.Fprintf(&sb, "Output:  %s\n", SanitizeTerminalText(j.Plan.OutputPath))
	}
	if j.Plan.Kind == KindSequence && j.State.StepCount > 1 {
		fmt.Fprintf(&sb, "Pass:    %d/%d", j.State.StepIndex+1, j.State.StepCount)
		if j.State.StepTitle != "" {
			fmt.Fprintf(&sb, " (%s)", SanitizeTerminalText(j.State.StepTitle))
		}
		sb.WriteByte('\n')
	}
	if j.Plan.Kind == KindBatch {
		if j.State.BatchTotal > 0 {
			fmt.Fprintf(&sb, "Files:   %d/%d", j.State.BatchIndex, j.State.BatchTotal)
			if j.State.BatchFile != "" {
				fmt.Fprintf(&sb, " (%s)", SanitizeTerminalText(j.State.BatchFile))
			}
			sb.WriteByte('\n')
		}
		fmt.Fprintf(&sb, "Counts:  OK %d  Failed %d  Skipped %d\n",
			j.State.BatchOK, j.State.BatchFail, j.State.BatchSkipped)
	}
	fmt.Fprintf(&sb, "Progress: %s\n", FormatJobProgress(j))
	if !j.State.StartedAt.IsZero() {
		end := time.Now()
		if !j.State.FinishedAt.IsZero() {
			end = j.State.FinishedAt
		}
		fmt.Fprintf(&sb, "Elapsed: %s\n", FormatDurationShort(end.Sub(j.State.StartedAt)))
	}
	if j.State.Error != "" {
		fmt.Fprintf(&sb, "Error:   %s\n", SanitizeTerminalText(j.State.Error))
	}
	return sb.String()
}
