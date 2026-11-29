//go:build integration

package integration

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fsx8/ffwiz/internal/execx"
	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

// makeJoinClip generates a short lavfi test clip with a tone; inputOpts
// precede the first -i (per-input options), outOpts are output options
// (e.g. a -vf setsar override).
func makeJoinClip(t *testing.T, path string, inputOpts, outOpts []string) {
	t.Helper()
	args := append([]string{}, inputOpts...)
	args = append(args,
		"-f", "lavfi", "-i", "testsrc2=size=320x240:rate=15:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2",
	)
	args = append(args, outOpts...)
	args = append(args,
		"-c:v", "libx264", "-crf", "30", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest", "-y", path,
	)
	runFFmpeg(t, 2*time.Minute, args)
}

// ffmpegMajor parses the leading major version from `ffmpeg -version`; ok
// is false for unrecognized spellings (git builds), in which case callers
// attempt anyway and fail loudly instead of skipping.
func ffmpegMajor(t *testing.T) (int, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, _, err := runner.Run(ctx, execx.Cmd{Name: "ffmpeg", Args: []string{"-version"}})
	if err != nil {
		return 0, false
	}
	fields := strings.Fields(out)
	for i, f := range fields {
		if f != "version" || i+1 >= len(fields) {
			continue
		}
		ver := strings.TrimPrefix(strings.TrimPrefix(fields[i+1], "n"), "N")
		major, err := strconv.ParseInt(strings.SplitN(ver, ".", 2)[0], 10, 64)
		if err != nil || major <= 0 {
			return 0, false
		}
		return int(major), true
	}
	return 0, false
}

// requireDisplayRotation skips when ffmpeg predates 6.1, which introduced
// the -display_rotation input option the rotated fixture needs.
func requireDisplayRotation(t *testing.T) {
	t.Helper()
	if major, ok := ffmpegMajor(t); ok && major < 6 {
		t.Skipf("ffmpeg %d lacks -display_rotation (needs >= 6.1)", major)
	}
}

// A square-pixel first input fixes the target at its pixel geometry; the
// anamorphic segment must arrive there undistorted, in square pixels, and
// the output must be playable by hardware players (yuv420p, SAR 1:1).
func TestJoinSquareAndAnamorphicInputs(t *testing.T) {
	requireTools(t)
	dir := t.TempDir()
	square := filepath.Join(dir, "square.mp4")
	anamorphic := filepath.Join(dir, "anamorphic.mp4")
	makeJoinClip(t, square, nil, nil)
	makeJoinClip(t, anamorphic, nil, []string{"-vf", "setsar=64/45"})

	// Fixture sanity: the anamorphic clip really carries 64:45.
	av := firstStream(t, probeFile(t, anamorphic), "video")
	if av.SampleAspectRatio != "64:45" {
		t.Fatalf("anamorphic fixture must carry SAR 64:45, got %q", av.SampleAspectRatio)
	}

	out := filepath.Join(dir, "joined.mp4")
	cmd := ffx.BuildJoinCmd(
		[]ffx.JoinInput{joinInput(t, square), joinInput(t, anamorphic)},
		out, joinTargetFromFirst(t, square),
	)
	runFFmpeg(t, 4*time.Minute, cmd.Args)

	v := firstStream(t, probeFile(t, out), "video")
	if v.SampleAspectRatio != "1:1" {
		t.Fatalf("joined output must have square pixels, SAR = %s", v.SampleAspectRatio)
	}
	if v.Width != 320 || v.Height != 240 {
		t.Fatalf("join must target the SAR-adjusted target geometry 320x240, got %dx%d", v.Width, v.Height)
	}
	if v.PixFmt != "yuv420p" {
		t.Fatalf("join must pin yuv420p, got %s", v.PixFmt)
	}
}

// Same pair, anamorphic input first: the target itself must be the
// SAR-adjusted display geometry (454x240), not the raw pixel width.
func TestJoinAnamorphicFirstAdjustsTargetToDisplayGeometry(t *testing.T) {
	requireTools(t)
	dir := t.TempDir()
	anamorphic := filepath.Join(dir, "anamorphic.mp4")
	square := filepath.Join(dir, "square.mp4")
	makeJoinClip(t, anamorphic, nil, []string{"-vf", "setsar=64/45"})
	makeJoinClip(t, square, nil, nil)

	// Mirror the join wizard's target choice: the first input's display
	// width 320 * 64/45 = 455.1 -> 455, rounded down to the even 454.
	target := ffx.JoinTargets{Width: 454, Height: 240}
	if a := streamsOfType(probeFile(t, anamorphic), "audio"); len(a) > 0 {
		target.SampleRate = a[0].SampleRate
	}

	out := filepath.Join(dir, "joined.mp4")
	cmd := ffx.BuildJoinCmd(
		[]ffx.JoinInput{joinInput(t, anamorphic), joinInput(t, square)},
		out, target,
	)
	runFFmpeg(t, 4*time.Minute, cmd.Args)

	v := firstStream(t, probeFile(t, out), "video")
	if v.Width != 454 || v.Height != 240 {
		t.Fatalf("join must target the display geometry 454x240, got %dx%d", v.Width, v.Height)
	}
	if v.SampleAspectRatio != "1:1" {
		t.Fatalf("joined output must have square pixels, SAR = %s", v.SampleAspectRatio)
	}
}

// A rotated phone-style input (landscape-coded frames + DisplayMatrix
// rotation) must produce portrait-oriented output: decode-time
// autorotation bakes the rotation into the frames before the filtergraph,
// and the join target follows the display dimensions.
func TestJoinRotatedInputYieldsPortraitOutput(t *testing.T) {
	requireTools(t)
	requireDisplayRotation(t)
	dir := t.TempDir()
	base := filepath.Join(dir, "rotated_base.mp4")
	rotated := filepath.Join(dir, "rotated.mp4")
	normal := filepath.Join(dir, "normal.mp4")
	makeJoinClip(t, base, nil, nil)
	makeJoinClip(t, normal, nil, nil)
	// Bake rotation metadata in via stream copy: coded pixels stay
	// 320x240, the container gains a 90° DisplayMatrix.
	runFFmpeg(t, time.Minute, []string{
		"-display_rotation", "90", "-i", base, "-c", "copy", "-y", rotated,
	})

	// Fixture sanity: the rotation really reached the container.
	probe := probeFile(t, rotated)
	v := probe.FirstVideo()
	if v == nil {
		t.Fatal("rotated fixture has no video stream")
	}
	if !v.IsVerticallyRotated() {
		t.Fatalf("rotated fixture must carry a ±90/270 DisplayMatrix rotation, got %+v", v.SideData)
	}
	w, h := v.DisplayDims() // autorotation turns the 320x240 frames portrait
	if w >= h {
		t.Fatalf("display dims must be portrait-oriented, got %dx%d", w, h)
	}

	// Target like the join wizard derives it: display dims of the first
	// input, square pixels.
	target := ffx.JoinTargets{Width: w, Height: h}
	if a := streamsOfType(probe, "audio"); len(a) > 0 {
		target.SampleRate = a[0].SampleRate
	}

	out := filepath.Join(dir, "joined.mp4")
	cmd := ffx.BuildJoinCmd(
		[]ffx.JoinInput{joinInput(t, rotated), joinInput(t, normal)},
		out, target,
	)
	runFFmpeg(t, 4*time.Minute, cmd.Args)

	res := probeFile(t, out)
	vOut := firstStream(t, res, "video")
	if vOut.Width != w || vOut.Height != h {
		t.Fatalf("join must bake autorotation into %dx%d output, got %dx%d", w, h, vOut.Width, vOut.Height)
	}
	if vOut.SampleAspectRatio != "1:1" {
		t.Fatalf("joined output must have square pixels, SAR = %s", vOut.SampleAspectRatio)
	}
	if vOut.RotationDeg() != 0 {
		t.Fatalf("re-encoded output must not carry rotation metadata, got %d°", vOut.RotationDeg())
	}
}
