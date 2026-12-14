//go:build integration

package integration

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

// Containers with a large non-zero start_time (mid-stream MPEG-TS tunes,
// or an artificial -output_ts_offset) must not break the lossless trim:
// Keyframes returns file-relative times, SnapToKeyframe picks a reachable
// cut point, and BuildTrimCmd's output-side -ss lands exactly there.
// Before the fix the raw stream-absolute pts_time made ffmpeg seek past
// EOF, write an empty output, and exit 0 while the UI reported success.
func TestTrimOffsetContainerStartIsFileRelative(t *testing.T) {
	requireTools(t)

	// Remux basic.mp4 (20s, 2s GOP) with a +101s timestamp offset so the
	// container carries a large start_time.
	in := filepath.Join(t.TempDir(), "shifted.ts")
	runFFmpeg(t, 2*time.Minute, []string{
		"-i", fx(t, "basic.mp4"),
		"-map", "0", "-c", "copy",
		"-output_ts_offset", "101",
		"-f", "mpegts", in,
	})

	res := probeFile(t, in)
	startTime, err := strconv.ParseFloat(strings.TrimSpace(res.Format.StartTime), 64)
	if err != nil {
		t.Fatalf("shifted fixture must carry a parsable start_time: %v", err)
	}
	if startTime < 100 || startTime > 103 {
		t.Fatalf("container start_time = %v, want ~101 (the -output_ts_offset must reach the container)", startTime)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	kf, err := prober.Keyframes(ctx, in, 0)
	if err != nil {
		t.Fatalf("keyframe probe failed: %v", err)
	}
	if len(kf) < 5 {
		t.Fatalf("offset container must expose the keyframe set, got %v", kf)
	}
	if kf[0] < -0.1 || kf[0] > 0.1 {
		t.Fatalf("first keyframe = %v, want ~0 (file-relative, not stream-absolute ~%v)", kf[0], kf[0]+startTime)
	}

	// Mid-file cut 5→9 snaps to the 2s-GOP keyframe at 4 (file-relative).
	snapped := ffx.SnapToKeyframe(5, kf)
	if snapped < 3.9 || snapped > 4.1 {
		t.Fatalf("snap(5) = %v, want ~4", snapped)
	}

	out := filepath.Join(t.TempDir(), "trimmed.ts")
	cmd := ffx.BuildTrimCmd(in, ffx.FormatTimeSpec(snapped), "00:00:09", out)
	runFFmpeg(t, 2*time.Minute, cmd.Args)

	trimmed := probeFile(t, out)
	assertDuration(t, trimmed, 5, 1) // empty output was the reported bug
	if len(streamsOfType(trimmed, "video")) == 0 {
		t.Fatalf("trimmed output lost the video stream: %+v", trimmed.Streams)
	}
	if v := firstStream(t, trimmed, "video"); v.CodecName != "h264" {
		t.Fatalf("trim must stream-copy the video, got %s", v.CodecName)
	}
}
