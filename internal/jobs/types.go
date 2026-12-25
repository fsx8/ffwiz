package jobs

import (
	"time"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

const (
	PlanVersion  = 1
	StateVersion = 1
	MaxHistory   = 50
	// MaxConcurrency bounds the queue limit.
	MaxConcurrency = 8
)

type JobKind string

const (
	KindSingle   JobKind = "single"
	KindSequence JobKind = "sequence"
	KindBatch    JobKind = "batch"
)

type JobStatus string

const (
	StatusQueued      JobStatus = "queued"
	StatusRunning     JobStatus = "running"
	StatusDone        JobStatus = "done"
	StatusFailed      JobStatus = "failed"
	StatusCancelled   JobStatus = "cancelled"
	StatusInterrupted JobStatus = "interrupted"
)

func (s JobStatus) IsActive() bool {
	return s == StatusQueued || s == StatusRunning
}

func (s JobStatus) IsTerminal() bool {
	return s == StatusDone || s == StatusFailed || s == StatusCancelled || s == StatusInterrupted
}

// PlanStep is one ffmpeg invocation inside a single or multi-step job.
type PlanStep struct {
	Title         string    `json:"title"`
	Cmd           execx.Cmd `json:"cmd"`
	ExpectedSec   float64   `json:"expected_sec,omitempty"`
	Indeterminate bool      `json:"indeterminate,omitempty"`
	// WritesOutput is true when this step writes the job's final output
	// (the last argument of Cmd.Args). Pass 1 of a 2-pass encode writes
	// to /dev/null / NUL and has WritesOutput=false.
	WritesOutput bool `json:"writes_output,omitempty"`
}

// BatchPlan captures all serializable settings needed to execute a batch
// conversion outside the Bubble Tea model.
type BatchPlan struct {
	Dir     string                `json:"dir"`
	Format  string                `json:"format"`
	Quality ffx.BatchVideoQuality `json:"quality"`
	Files   []string              `json:"files,omitempty"`
	Workers int                   `json:"workers,omitempty"`

	// Encode holds the pre-resolved video/audio settings chosen on the
	// pre-flight screen (if any).
	HasVideoEncode bool               `json:"has_video_encode,omitempty"`
	HasAudioEncode bool               `json:"has_audio_encode,omitempty"`
	Video          *ffx.VideoSettings `json:"video,omitempty"`
	// VideoHDR is the choice for HDR/10-bit files: the encoder that suits an
	// 8-bit file may not be able to write 10-bit.
	VideoHDR *ffx.VideoSettings `json:"video_hdr,omitempty"`
	Audio    *ffx.AudioSettings `json:"audio,omitempty"`
}

// Plan is the immutable, versioned specification of a background job.
type Plan struct {
	Version int    `json:"version"`
	ID      string `json:"id"`
	// TempTag names the job's unfinished files. The ID alone is not unique in a
	// folder: two containers that share it each count their jobs from 1.
	TempTag    string     `json:"temp_tag"`
	Kind       JobKind    `json:"kind"`
	Title      string     `json:"title"`
	InputLabel string     `json:"input_label"`
	OutputPath string     `json:"output_path"`
	WorkDir    string     `json:"work_dir"`
	Steps      []PlanStep `json:"steps,omitempty"`
	TempPaths  []string   `json:"temp_paths,omitempty"`
	// TempFiles holds the content of those TempPaths that are files, so that
	// Retry can recreate them. The others are directories.
	TempFiles map[string]string `json:"temp_files,omitempty"`
	Batch     *BatchPlan        `json:"batch,omitempty"`
	OriginTTY string            `json:"origin_tty,omitempty"`
	// OriginPIDs are the processes on the console a Windows job came from.
	OriginPIDs  []uint32  `json:"origin_pids,omitempty"`
	CopyText    string    `json:"copy_text,omitempty"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// ChildProc identifies a process of a job. The start time guards against a
// PID that was reused; only macOS needs and records it.
type ChildProc struct {
	PID       int   `json:"pid"`
	StartTime int64 `json:"start_time,omitempty"`
}

// State is the mutable runtime state of a job, written atomically by the worker.
type State struct {
	Version int       `json:"version"`
	ID      string    `json:"id"`
	Status  JobStatus `json:"status"`

	PID int `json:"pid,omitempty"`
	// Children are the running ffmpeg/ffprobe processes; Batch has several.
	Children []ChildProc `json:"children,omitempty"`

	StartedAt  time.Time `json:"started_at,omitempty"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`

	StepIndex   int     `json:"step_index,omitempty"`
	StepCount   int     `json:"step_count,omitempty"`
	StepTitle   string  `json:"step_title,omitempty"`
	Progress    float64 `json:"progress,omitempty"` // 0..1
	OutTimeSec  float64 `json:"out_time_sec,omitempty"`
	ExpectedSec float64 `json:"expected_sec,omitempty"`
	Speed       float64 `json:"speed,omitempty"`
	ETASec      float64 `json:"eta_sec,omitempty"`

	BatchIndex   int    `json:"batch_index,omitempty"`
	BatchTotal   int    `json:"batch_total,omitempty"`
	BatchFile    string `json:"batch_file,omitempty"`
	BatchStage   string `json:"batch_stage,omitempty"`
	BatchOK      int    `json:"batch_ok,omitempty"`
	BatchFail    int    `json:"batch_fail,omitempty"`
	BatchSkipped int    `json:"batch_skipped,omitempty"`
	BatchWarned  int    `json:"batch_warned,omitempty"`

	// TempOutputs are the unfinished files currently being written.
	TempOutputs []string `json:"temp_outputs,omitempty"`
	ExitCode    int      `json:"exit_code,omitempty"`
	Error       string   `json:"error,omitempty"`
	Summary     string   `json:"summary,omitempty"`
	Notified    bool     `json:"notified,omitempty"`
}

// Job combines a job's immutable Plan and current State.
type Job struct {
	Plan  Plan  `json:"plan"`
	State State `json:"state"`
	Alive bool  `json:"alive"`
}

// Config holds user-adjustable background job settings.
type Config struct {
	Concurrency      int  `json:"concurrency"`
	NotifyOnComplete bool `json:"notify_on_complete"`
}

func DefaultConfig() Config {
	return Config{
		Concurrency:      1,
		NotifyOnComplete: true,
	}
}
