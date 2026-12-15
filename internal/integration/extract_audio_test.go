//go:build integration

package integration

import (
	"path/filepath"
	"testing"
	"time"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

func TestExtractAudioLosslessCopyMultiTrack(t *testing.T) {
	requireTools(t)

	// multiaudio.mkv has video #0, audio #1 (eng aac), audio #2 (deu aac).
	in := fx(t, "multiaudio.mkv")
	inRes := probeFile(t, in)
	audios := streamsOfType(inRes, "audio")
	if len(audios) < 2 {
		t.Fatalf("expected >=2 audio streams in multiaudio.mkv, got %d", len(audios))
	}
	second := audios[1]
	ext := ffx.CopyAudioExtFor(second.CodecName)
	out := filepath.Join(t.TempDir(), "track2."+ext)

	cmd := ffx.BuildExtractAudioCmd(in, "copy", out, second.Index)
	runFFmpeg(t, 2*time.Minute, cmd.Args)

	outRes := probeFile(t, out)
	if len(streamsOfType(outRes, "video")) != 0 {
		t.Fatal("extracted audio must contain no video streams")
	}
	a := firstStream(t, outRes, "audio")
	if a.CodecName != second.CodecName {
		t.Fatalf("copied audio codec = %s, want %s", a.CodecName, second.CodecName)
	}
	assertDuration(t, outRes, 6, 0.5)
}

func TestExtractAudioLosslessCopyDTSAndEAC3(t *testing.T) {
	requireTools(t)
	in := fx(t, "hdr4k.mkv")
	inRes := probeFile(t, in)
	audios := streamsOfType(inRes, "audio")
	if len(audios) < 2 {
		t.Fatalf("expected >=2 audio streams in hdr4k.mkv, got %d", len(audios))
	}

	// Track 0: DTS 5.1 -> .mka
	dts := audios[0]
	dtsOut := filepath.Join(t.TempDir(), "dts."+ffx.CopyAudioExtFor(dts.CodecName))
	runFFmpeg(t, 2*time.Minute, ffx.BuildExtractAudioCmd(in, "copy", dtsOut, dts.Index).Args)
	dtsRes := probeFile(t, dtsOut)
	if a := firstStream(t, dtsRes, "audio"); a.CodecName != "dts" || a.Channels != 6 {
		t.Fatalf("copied DTS = %s %dch, want dts 6ch", a.CodecName, a.Channels)
	}

	// Track 1: EAC3 5.1 -> .eac3
	eac3 := audios[1]
	eac3Out := filepath.Join(t.TempDir(), "eac3."+ffx.CopyAudioExtFor(eac3.CodecName))
	runFFmpeg(t, 2*time.Minute, ffx.BuildExtractAudioCmd(in, "copy", eac3Out, eac3.Index).Args)
	eac3Res := probeFile(t, eac3Out)
	if a := firstStream(t, eac3Res, "audio"); a.CodecName != "eac3" || a.Channels != 6 {
		t.Fatalf("copied EAC3 = %s %dch, want eac3 6ch", a.CodecName, a.Channels)
	}
}
