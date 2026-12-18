//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

func TestGifSinglePassProducesValidGif(t *testing.T) {
	requireTools(t)
	out := filepath.Join(t.TempDir(), "out.gif")
	cmd := ffx.BuildGifSinglePassCmd(fx(t, "join_a.mp4"), out)
	runFFmpeg(t, 2*time.Minute, cmd.Args)

	res := probeFile(t, out)
	v := firstStream(t, res, "video")
	if v.CodecName != "gif" {
		t.Fatalf("codec = %s, want gif", v.CodecName)
	}
}

func TestLosslessJoinProducesSummedDuration(t *testing.T) {
	requireTools(t)
	in, err := filepath.Abs(fx(t, "join_a.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	inRes := probeFile(t, in)
	dur, _ := inRes.Duration()

	listPath := filepath.Join(t.TempDir(), "concat.txt")
	if err := os.WriteFile(listPath, []byte(ffx.FormatConcatList([]string{in, in})), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "joined_lossless.mp4")
	cmd := ffx.BuildLosslessJoinCmd(listPath, out, true)
	runFFmpeg(t, 2*time.Minute, cmd.Args)

	res := probeFile(t, out)
	assertDuration(t, res, dur*2, 0.5)
	if v := firstStream(t, res, "video"); v.CodecName != "h264" {
		t.Fatalf("codec = %s, want h264", v.CodecName)
	}
}

func TestAccurateTrimDeepHybridSeekExactDuration(t *testing.T) {
	requireTools(t)
	// basic.mp4 is 20s; cutting 12.0 -> 15.5 triggers the hybrid seek (>10s).
	in := fx(t, "basic.mp4")
	inRes := probeFile(t, in)
	out := filepath.Join(t.TempDir(), "deep_accurate.mp4")
	cmd := ffx.BuildAccurateTrimCmd(in, "00:00:12", "00:00:15.500", out, streamLayoutFromProbe(inRes))
	runFFmpeg(t, 2*time.Minute, cmd.Args)

	res := probeFile(t, out)
	assertDuration(t, res, 3.5, 0.25)
}
