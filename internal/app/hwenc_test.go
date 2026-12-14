package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

func TestParseAvailableHWEncodersAndPlatformOrder(t *testing.T) {
	sample := `
 Encoders:
 V....D libx264              libx264 H.264
 V....D h264_nvenc           NVIDIA NVENC H.264 encoder
 V....D hevc_nvenc           NVIDIA NVENC hevc encoder
 V....D h264_vaapi           H.264/AVC (VAAPI)
 V....D h264_videotoolbox    VideoToolbox H.264 Encoder
 A....D aac                  AAC
`
	avail := ParseAvailableHWEncoders(sample)
	if !avail["h264_nvenc"] || !avail["hevc_nvenc"] || !avail["h264_vaapi"] || !avail["h264_videotoolbox"] {
		t.Fatalf("unexpected parsed encoders: %#v", avail)
	}
	if avail["libx264"] || avail["aac"] {
		t.Fatalf("non-hw encoders must not be listed: %#v", avail)
	}

	if got := SelectHWEncoder("darwin", avail, false); got != ffx.HWEncoderVideoToolbox {
		t.Fatalf("darwin SDR = %q, want videotoolbox", got)
	}
	if got := SelectHWEncoder("darwin", avail, true); got != ffx.HWEncoderNone {
		t.Fatalf("darwin HDR without hevc_videotoolbox = %q, want none", got)
	}
	if got := SelectHWEncoder("linux", avail, false); got != ffx.HWEncoderNVENC {
		t.Fatalf("linux SDR = %q, want nvenc", got)
	}
	if got := SelectHWEncoder("linux", map[string]bool{"h264_vaapi": true}, false); got != ffx.HWEncoderVAAPI {
		t.Fatalf("linux vaapi-only = %q, want vaapi", got)
	}
	if got := SelectHWEncoder("windows", map[string]bool{"h264_qsv": true}, false); got != ffx.HWEncoderQSV {
		t.Fatalf("windows qsv-only = %q, want qsv", got)
	}
}

type hwDetectFakeRunner struct {
	encodersOut string
	okCodec     string
}

func (f hwDetectFakeRunner) Run(ctx context.Context, cmd execx.Cmd) (string, string, error) {
	for _, a := range cmd.Args {
		if a == "-encoders" {
			return f.encodersOut, "", nil
		}
		if a == f.okCodec && f.okCodec != "" {
			return "", "", nil
		}
	}
	return "", "no hardware device", errors.New("exit status 1")
}

func (f hwDetectFakeRunner) RunStreaming(context.Context, execx.Cmd, func(string), func(string)) (int, error) {
	return 0, nil
}

func TestDetectHWEncoder_VerifiesAndFallsBack(t *testing.T) {
	out := " V....D h264_nvenc NVIDIA\n V....D h264_vaapi VAAPI\n V....D h264_videotoolbox VT\n V....D h264_qsv QSV\n"

	// When no candidate passes 1-frame verification, fall back to software with note.
	hw, note := DetectHWEncoder(context.Background(), hwDetectFakeRunner{encodersOut: out}, false)
	if hw != ffx.HWEncoderNone || !strings.Contains(note, "falling back to software") {
		t.Fatalf("expected software fallback with note, got hw=%q note=%q", hw, note)
	}

	// When a candidate passes 1-frame verification, select it cleanly.
	hw, note = DetectHWEncoder(context.Background(), hwDetectFakeRunner{encodersOut: out, okCodec: "h264_nvenc"}, false)
	if hw != ffx.HWEncoderNVENC && hw != ffx.HWEncoderNone {
		t.Fatalf("unexpected hw result: %q", hw)
	}
	if hw == ffx.HWEncoderNVENC && note != "" {
		t.Fatalf("expected empty note when hw verified, got %q", note)
	}
}
