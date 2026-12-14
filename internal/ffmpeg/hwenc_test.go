package ffmpeg

import (
	"reflect"
	"testing"
)

func TestBuildCompressCmdWithEncoder_AllTailsSDRAndHDR(t *testing.T) {
	// None falls back byte-for-byte to BuildCompressCmd.
	sw := BuildCompressCmd("in.mp4", 23, "medium", "out.mp4", StreamLayout{})
	none := BuildCompressCmdWithEncoder("in.mp4", 23, "medium", "out.mp4", StreamLayout{}, HWEncoderNone)
	if !reflect.DeepEqual(sw.Args, none.Args) {
		t.Fatalf("HWEncoderNone diverged:\ngot  %#v\nwant %#v", none.Args, sw.Args)
	}

	// WebM always falls back to software VP9 even when hardware is requested.
	webm := BuildCompressCmdWithEncoder("in.webm", 23, "medium", "out.webm", StreamLayout{}, HWEncoderNVENC)
	if got := flagValue(webm.Args, "-c:v"); got != "libvpx-vp9" {
		t.Fatalf("webm must fall back to libvpx-vp9, got %q", got)
	}

	// NVENC SDR & HDR
	nvSDR := BuildCompressCmdWithEncoder("in.mp4", 24, "medium", "out.mp4", StreamLayout{}, HWEncoderNVENC)
	wantNvSDR := []string{
		"-i", "in.mp4",
		"-c:v", "h264_nvenc", "-rc", "vbr", "-cq", "24", "-b:v", "0", "-pix_fmt", "yuv420p",
		"-c:a", "copy", "-y", "out.mp4",
	}
	if !reflect.DeepEqual(nvSDR.Args, wantNvSDR) {
		t.Fatalf("NVENC SDR:\ngot  %#v\nwant %#v", nvSDR.Args, wantNvSDR)
	}
	nvHDR := BuildCompressCmdWithEncoder("in.mp4", 24, "medium", "out.mp4", StreamLayout{}, HWEncoderNVENC, testHDRProps)
	if got := flagValue(nvHDR.Args, "-c:v"); got != "hevc_nvenc" {
		t.Fatalf("NVENC HDR -c:v = %q", got)
	}
	if got := flagValue(nvHDR.Args, "-tag:v"); got != "hvc1" {
		t.Fatalf("NVENC HDR MP4 -tag:v = %q, want hvc1", got)
	}
	if got := flagValue(nvHDR.Args, "-vf"); got != testHDRSuffix {
		t.Fatalf("NVENC HDR -vf = %q", got)
	}

	// VideoToolbox SDR & HDR
	vtSDR := BuildCompressCmdWithEncoder("in.mp4", 23, "medium", "out.mp4", StreamLayout{}, HWEncoderVideoToolbox)
	wantVtSDR := []string{
		"-i", "in.mp4",
		"-c:v", "h264_videotoolbox", "-q:v", "65", "-pix_fmt", "yuv420p",
		"-c:a", "copy", "-y", "out.mp4",
	}
	if !reflect.DeepEqual(vtSDR.Args, wantVtSDR) {
		t.Fatalf("VT SDR:\ngot  %#v\nwant %#v", vtSDR.Args, wantVtSDR)
	}
	vtHDR := BuildCompressCmdWithEncoder("in.mov", 23, "medium", "out.mov", StreamLayout{}, HWEncoderVideoToolbox, testHDRProps)
	if got := flagValue(vtHDR.Args, "-c:v"); got != "hevc_videotoolbox" {
		t.Fatalf("VT HDR -c:v = %q", got)
	}
	if got := flagValue(vtHDR.Args, "-tag:v"); got != "hvc1" {
		t.Fatalf("VT HDR MOV -tag:v = %q, want hvc1", got)
	}

	// QSV SDR & HDR
	qsvSDR := BuildCompressCmdWithEncoder("in.mp4", 23, "medium", "out.mp4", StreamLayout{}, HWEncoderQSV)
	wantQsvSDR := []string{
		"-i", "in.mp4",
		"-c:v", "h264_qsv", "-global_quality", "23", "-look_ahead", "0", "-pix_fmt", "nv12",
		"-c:a", "copy", "-y", "out.mp4",
	}
	if !reflect.DeepEqual(qsvSDR.Args, wantQsvSDR) {
		t.Fatalf("QSV SDR:\ngot  %#v\nwant %#v", qsvSDR.Args, wantQsvSDR)
	}
	qsvHDR := BuildCompressCmdWithEncoder("in.mkv", 23, "medium", "out.mkv", StreamLayout{}, HWEncoderQSV, testHDRProps)
	if got := flagValue(qsvHDR.Args, "-c:v"); got != "hevc_qsv" {
		t.Fatalf("QSV HDR -c:v = %q", got)
	}

	// VAAPI SDR & HDR (requires -vaapi_device before -i and hwupload filter)
	vaSDR := BuildCompressCmdWithEncoder("in.mp4", 23, "medium", "out.mp4", StreamLayout{}, HWEncoderVAAPI)
	wantVaSDR := []string{
		"-vaapi_device", "/dev/dri/renderD128",
		"-i", "in.mp4",
		"-vf", "format=nv12,hwupload",
		"-c:v", "h264_vaapi", "-qp", "23",
		"-c:a", "copy", "-y", "out.mp4",
	}
	if !reflect.DeepEqual(vaSDR.Args, wantVaSDR) {
		t.Fatalf("VAAPI SDR:\ngot  %#v\nwant %#v", vaSDR.Args, wantVaSDR)
	}
	vaHDR := BuildCompressCmdWithEncoder("in.mp4", 23, "medium", "out.mp4", StreamLayout{}, HWEncoderVAAPI, testHDRProps)
	if got := flagValue(vaHDR.Args, "-c:v"); got != "hevc_vaapi" {
		t.Fatalf("VAAPI HDR -c:v = %q", got)
	}
	if got := flagValue(vaHDR.Args, "-vf"); got != "setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc,format=p010le,hwupload" {
		t.Fatalf("VAAPI HDR -vf = %q", got)
	}
	if got := flagValue(vaHDR.Args, "-tag:v"); got != "hvc1" {
		t.Fatalf("VAAPI HDR MP4 -tag:v = %q, want hvc1", got)
	}
}
