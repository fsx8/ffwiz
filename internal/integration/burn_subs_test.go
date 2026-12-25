//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

func TestBurnSubtitlesExternalWithApostropheAndSpecialChars(t *testing.T) {
	requireTools(t)
	requireSubtitlesFilter(t)
	tmp := t.TempDir()

	// Mandatory apostrophe + space + colon + brackets + comma in subtitle filename.
	subBytes, err := os.ReadFile(fx(t, "subs.srt"))
	if err != nil {
		t.Fatal(err)
	}
	trickySub := filepath.Join(tmp, "it's a: [tricky], sub.srt")
	if err := os.WriteFile(trickySub, subBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	in := fx(t, "subs.mkv")
	inRes := probeFile(t, in)
	out := filepath.Join(tmp, "burned_ext.mp4")

	cmd := ffx.BuildBurnSubtitlesCmd(in, trickySub, 0, out, streamLayoutFromProbe(inRes))
	runFFmpeg(t, 2*time.Minute, cmd.Args)

	outRes := probeFile(t, out)
	if v := firstStream(t, outRes, "video"); v.CodecName != "h264" {
		t.Fatalf("video codec = %s, want h264", v.CodecName)
	}
	if a := firstStream(t, outRes, "audio"); a.CodecName != "aac" {
		t.Fatalf("audio codec = %s, want aac", a.CodecName)
	}
	if got := len(streamsOfType(outRes, "subtitle")); got != 0 {
		t.Fatalf("burn-in must drop soft subtitle tracks, got %d", got)
	}
	assertDuration(t, outRes, durationOf(t, inRes), 0.5)
}

func TestBurnSubtitlesEmbeddedWithApostropheAndHDR(t *testing.T) {
	requireTools(t)
	requireSubtitlesFilter(t)
	tmp := t.TempDir()

	// Embedded subtitle from a video file whose own path contains an apostrophe.
	mkvBytes, err := os.ReadFile(fx(t, "subs.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	trickyMkv := filepath.Join(tmp, "director's cut.mkv")
	if err := os.WriteFile(trickyMkv, mkvBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	inRes := probeFile(t, trickyMkv)
	out := filepath.Join(tmp, "burned_emb.mkv")

	cmd := ffx.BuildBurnSubtitlesCmd(trickyMkv, "", 0, out, streamLayoutFromProbe(inRes))
	runFFmpeg(t, 2*time.Minute, cmd.Args)

	outRes := probeFile(t, out)
	if v := firstStream(t, outRes, "video"); v.CodecName != "h264" {
		t.Fatalf("video codec = %s, want h264", v.CodecName)
	}
	if got := len(streamsOfType(outRes, "subtitle")); got != 0 {
		t.Fatalf("burn-in must drop soft subtitle tracks, got %d", got)
	}
	assertDuration(t, outRes, durationOf(t, inRes), 0.5)

	// HDR 10-bit video + external subtitle preserves 10-bit HEVC + HDR10 signaling.
	hdrIn := fx(t, "hdr_small.mkv")
	hdrRes := probeFile(t, hdrIn)
	hdrOut := filepath.Join(tmp, "hdr_burned.mkv")
	absSub, err := filepath.Abs(fx(t, "subs.srt"))
	if err != nil {
		t.Fatal(err)
	}
	props := hdrPropsFromProbe(*hdrRes.FirstVideo())
	hdrCmd := ffx.BuildBurnSubtitlesCmd(hdrIn, absSub, 0, hdrOut, streamLayoutFromProbe(hdrRes), props)
	runFFmpeg(t, 3*time.Minute, hdrCmd.Args)

	hdrOutRes := probeFile(t, hdrOut)
	hv := firstStream(t, hdrOutRes, "video")
	if hv.CodecName != "hevc" || hv.PixFmt != "yuv420p10le" {
		t.Fatalf("HDR burn-in video = %s %s, want hevc yuv420p10le", hv.CodecName, hv.PixFmt)
	}
	if hv.ColorTransfer != "smpte2084" {
		t.Fatalf("HDR transfer = %s, want smpte2084", hv.ColorTransfer)
	}
}
