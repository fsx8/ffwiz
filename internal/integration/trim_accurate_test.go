//go:build integration

package integration

import (
	"path/filepath"
	"testing"
	"time"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

func TestTrimAccurateMidGOPExactDurationSDRAndHDR(t *testing.T) {
	requireTools(t)

	// basic.mp4 has keyframes every 2s (0, 2, 4, ...). Cutting 1.0 -> 3.5
	// frame-accurately must land right at ~2.5s (unlike lossless which snaps to 0s -> 3.5s).
	in := fx(t, "basic.mp4")
	inRes := probeFile(t, in)
	out := filepath.Join(t.TempDir(), "basic_accurate.mp4")
	cmd := ffx.BuildAccurateTrimCmd(in, "00:00:01", "00:00:03.500", out, streamLayoutFromProbe(inRes))
	runFFmpeg(t, 2*time.Minute, cmd.Args)

	outRes := probeFile(t, out)
	if v := firstStream(t, outRes, "video"); v.CodecName != "h264" {
		t.Fatalf("video codec = %s, want h264", v.CodecName)
	}
	if a := firstStream(t, outRes, "audio"); a.CodecName != "aac" {
		t.Fatalf("audio codec = %s, want aac", a.CodecName)
	}
	assertDuration(t, outRes, 2.5, 0.25)

	// HDR 10-bit source stays 10-bit HEVC with HDR10 signaling intact.
	hdrIn := fx(t, "hdr_small.mkv")
	hdrRes := probeFile(t, hdrIn)
	hdrOut := filepath.Join(t.TempDir(), "hdr_accurate.mkv")
	props := hdrPropsFromProbe(*hdrRes.FirstVideo())
	hdrCmd := ffx.BuildAccurateTrimCmd(hdrIn, "00:00:01", "00:00:03.500", hdrOut, streamLayoutFromProbe(hdrRes), props)
	runFFmpeg(t, 3*time.Minute, hdrCmd.Args)

	hdrOutRes := probeFile(t, hdrOut)
	hv := firstStream(t, hdrOutRes, "video")
	if hv.CodecName != "hevc" || hv.PixFmt != "yuv420p10le" {
		t.Fatalf("HDR accurate trim video = %s %s, want hevc yuv420p10le", hv.CodecName, hv.PixFmt)
	}
	if hv.ColorTransfer != "smpte2084" {
		t.Fatalf("HDR transfer = %s, want smpte2084", hv.ColorTransfer)
	}
	assertDuration(t, hdrOutRes, 2.5, 0.25)
}
