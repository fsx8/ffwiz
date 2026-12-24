package ffmpeg

import (
	"slices"
	"strings"
	"testing"
)

func chosen(encoder string, color ColorProps) Reencode {
	v := DefaultVideoSettings(encoder)
	return Reencode{Color: color, Video: &v}
}

func joined(c Cmd) string { return strings.Join(c.Args, " ") }

func mustContain(t *testing.T, c Cmd, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(joined(c), p) {
			t.Errorf("command lacks %q:\n%s", p, joined(c))
		}
	}
}

func mustNotContain(t *testing.T, c Cmd, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(joined(c), p) {
			t.Errorf("command must not contain %q:\n%s", p, joined(c))
		}
	}
}

func oneVideo() StreamLayout {
	return StreamLayout{Known: true, VideoIndex: 0, AudioCodecs: []string{"aac"}}
}

// Filters run on frames in system memory, so a VAAPI edit decodes on the GPU
// without keeping the frames there and uploads them after filtering.
func TestFilteredEncodeOnVAAPI(t *testing.T) {
	opt := chosen("hevc_vaapi", ColorProps{})
	opt.Video.ExtraArgs = []string{"-compression_level", "1"}
	cmd := BuildRotateCmd("in.mp4", 90, "out.mp4", oneVideo(), opt)
	mustContain(t, cmd,
		"-hwaccel vaapi -hwaccel_device va -filter_hw_device va -i in.mp4",
		"-vf transpose=1,format=nv12,hwupload",
		"-c:v hevc_vaapi", "-tag:v hvc1", "-c:a:0 copy", "-compression_level 1 -y out.mp4")
	mustNotContain(t, cmd, "-hwaccel_output_format", "libx264")

	opt.Video.SoftwareDecode = true
	mustContain(t, BuildRotateCmd("in.mp4", 90, "out.mp4", oneVideo(), opt), "-vaapi_device "+VAAPIDevice+" -i in.mp4")
}

// A WebM output cannot hold HEVC, whatever was chosen for another name.
func TestFilteredEncodeFollowsContainer(t *testing.T) {
	cmd := BuildResizeCmd("in.webm", -2, 720, "out.webm", oneVideo(), chosen("hevc_vaapi", ColorProps{}))
	mustContain(t, cmd, "-c:v libvpx-vp9")
	mustNotContain(t, cmd, "vaapi")
}

func TestBurnSubtitlesKeepsFilterOrder(t *testing.T) {
	hdr := ColorProps{PixFmt: "yuv420p10le", Transfer: "smpte2084"}
	cmd := BuildBurnSubtitlesCmd("in.mkv", "subs.srt", 0, "out.mkv", oneVideo(), chosen("hevc_nvenc", hdr))
	mustContain(t, cmd, "-vf subtitles=subs.srt,setparams=color_trc=smpte2084,format=p010le", "-c:v hevc_nvenc", "-profile:v main10")
}

// An exact trim filters nothing, so it stays on the GPU throughout.
func TestAccurateTrimKeepsFramesOnGPU(t *testing.T) {
	cmd := BuildAccurateTrimCmd("in.mp4", "1", "2", "out.mp4", oneVideo(), chosen("h264_vaapi", ColorProps{}))
	mustContain(t, cmd, "-hwaccel_output_format vaapi", "scale_vaapi=format=nv12", "-c:v h264_vaapi")

	audioOnly := StreamLayout{Known: true, VideoIndex: -1, AudioCodecs: []string{"aac"}}
	mustNotContain(t, BuildAccurateTrimCmd("in.m4a", "1", "2", "out.m4a", audioOnly, chosen("h264_vaapi", ColorProps{})),
		"vaapi", "-c:v")
}

func TestJoinUploadsAfterConcat(t *testing.T) {
	v := DefaultVideoSettings("hevc_vaapi")
	audio := AudioSettings{Codec: "libopus"}
	inputs := []JoinInput{
		{Path: "a.mp4", HasAudio: true, Width: 640, Height: 360, SAR: "1:1"},
		{Path: "b.mp4", HasAudio: true, Width: 320, Height: 240, SAR: "1:1"},
	}
	cmd := BuildJoinCmd(inputs, "out.mkv", JoinTargets{Width: 640, Height: 360, SampleRate: "48000", Video: &v, Audio: &audio})
	mustContain(t, cmd, "-vaapi_device", "concat=n=2:v=1:a=1[vc][a];[vc]format=nv12,hwupload[v]",
		"-map [v]", "-c:v hevc_vaapi", "-c:a libopus -b:a 160k")
	mustNotContain(t, cmd, "-pix_fmt", "libx264")
}

func TestBatchWithChosenEncoder(t *testing.T) {
	info := BatchStreamInfo{AudioCodecs: []string{"aac", "dts"}, AudioLayouts: []string{"stereo", "5.1(side)"}, AudioChannels: []int{2, 6}}

	// Keeping the audio converts only what MP4 cannot hold.
	cmd := BuildBatchConvertCmd("in.mkv", "out.mp4", "mp4", QualityMedium, true, info, chosen("h264_nvenc", ColorProps{}))
	mustContain(t, cmd, "-c:v h264_nvenc", "-c:a:0 copy", "-c:a:1 aac")

	opt := chosen("libx265", ColorProps{})
	opt.Audio = &AudioSettings{Codec: "aac"}
	mustContain(t, BuildBatchConvertCmd("in.mkv", "out.mp4", "mp4", QualityLow, true, info, opt),
		"-c:v libx265", "-b:a:0 192k", "-b:a:1 384k", "-filter:a:1 aformat=channel_layouts=5.1")

	// The copy preset has no encode to configure.
	mustNotContain(t, BuildBatchConvertCmd("in.mkv", "out.mkv", "mkv", QualitySame, true, info, opt), "libx265")
}

func TestEffectsAudioChoice(t *testing.T) {
	opt := chosen("libx265", ColorProps{})
	opt.Audio = &AudioSettings{Codec: "libopus", BitrateKbps: 96}
	opt.SourceChannels = 6
	for _, cmd := range []Cmd{
		BuildSpeedCmd("in.mkv", 2, true, 1, "out.mkv", opt),
		BuildReverseCmd("in.mkv", true, 1, 4, 4, "out.mkv", opt),
		BuildAudioSpeedCmd("in.mka", 2, 1, "out.mka", opt),
		BuildAudioReverseCmd("in.mka", 1, "out.mka", opt),
		BuildLoudnormCmd("in.mkv", true, 1, 0, 0, 0, "out.mkv", opt),
	} {
		mustContain(t, cmd, "-c:a libopus -b:a 96k", opusLayouts)
	}

	// Automatic bitrate follows the source channels.
	opt.Audio = &AudioSettings{Codec: "aac"}
	mustContain(t, BuildAudioSpeedCmd("in.m4a", 2, 1, "out.m4a", opt), "-c:a aac -b:a 384k")
}

func TestTrialEncodeUsesRealOptions(t *testing.T) {
	for _, e := range VideoEncoders() {
		args := TrialEncodeArgs(e, false)
		i := slices.Index(args, "-c:v")
		if i < 0 || args[i+1] != e.Name || !slices.Contains(args, "-"+e.QualityName) && !slices.Contains(args, "-"+e.QualityName+":v") {
			t.Errorf("%s: trial encode lacks its codec or quality option: %v", e.Name, args)
		}
	}
}

const cudaFrames = "-init_hw_device cuda=cu:0 -hwaccel cuda -hwaccel_device cu -hwaccel_output_format cuda -filter_hw_device cu -i in.mkv"

// Without filters of its own a command keeps NVDEC's frames on the GPU, and
// must not name a pixel format, which would pull them off again.
func TestNVENCKeepsFramesOnGPU(t *testing.T) {
	opt := chosen("hevc_nvenc", ColorProps{})
	cmd := BuildEncodeCmd("in.mkv", "out.mp4", *opt.Video, nil, oneVideo())
	mustContain(t, cmd, cudaFrames,
		"-vf format=nv12|cuda,hwupload,scale_cuda=format=nv12",
		"-c:v hevc_nvenc -rc vbr -cq 23 -b:v 0 -preset p4")
	mustNotContain(t, cmd, "-pix_fmt", "main10")

	// The pipeline failed its trial here: NVDEC still decodes, into system
	// memory.
	opt.Video.NoGPUFrames = true
	cmd = BuildEncodeCmd("in.mkv", "out.mp4", *opt.Video, nil, oneVideo())
	mustContain(t, cmd, "-hwaccel cuda -i in.mkv", "-pix_fmt yuv420p")
	mustNotContain(t, cmd, "scale_cuda", "-hwaccel_output_format")

	opt.Video.SoftwareDecode = true
	mustNotContain(t, BuildEncodeCmd("in.mkv", "out.mp4", *opt.Video, nil, oneVideo()), "-hwaccel")
}

func TestNVENCTenBit(t *testing.T) {
	hdr := ColorProps{Transfer: "smpte2084", PixFmt: "yuv420p10le"}
	for encoder, profile := range map[string]bool{"hevc_nvenc": true, "av1_nvenc": false} {
		cmd := BuildEncodeCmd("in.mkv", "out.mkv", *chosen(encoder, hdr).Video, nil, oneVideo(), hdr)
		mustContain(t, cmd, cudaFrames,
			"setparams=color_trc=smpte2084,format=p010|cuda,hwupload,scale_cuda=format=p010", "-c:v "+encoder)
		if got := strings.Contains(joined(cmd), "-profile:v main10"); got != profile {
			t.Errorf("%s: main10 profile = %v, want %v:\n%s", encoder, got, profile, joined(cmd))
		}
	}
}

// Filtered edits decode on the GPU and take the frames back for the filters.
func TestFilteredEncodeOnNVENC(t *testing.T) {
	opt := chosen("h264_nvenc", ColorProps{})
	cmd := BuildRotateCmd("in.mp4", 90, "out.mp4", oneVideo(), opt)
	mustContain(t, cmd, "-hwaccel cuda -i in.mp4", "-vf transpose=1", "-pix_fmt yuv420p")
	mustNotContain(t, cmd, "scale_cuda", "-hwaccel_output_format")

	opt.Video.SoftwareDecode = true
	mustNotContain(t, BuildRotateCmd("in.mp4", 90, "out.mp4", oneVideo(), opt), "-hwaccel")
}

// Frames only stay on a GPU when every video encode takes them from it.
func TestMixedEnginesDoNotShareFrames(t *testing.T) {
	for _, pair := range [][2]string{{"hevc_nvenc", "libx264"}, {"hevc_nvenc", "hevc_vaapi"}, {"hevc_vaapi", "libx264"}} {
		args, onGPU := encodeInputArgs([]VideoSettings{DefaultVideoSettings(pair[0]), DefaultVideoSettings(pair[1])})
		if onGPU {
			t.Errorf("%v: frames must not stay on the GPU: %v", pair, args)
		}
	}
}

// The trial must run the same filter chain as the real command, from the
// other bit depth so that the GPU has to convert.
func TestTrialGPUFrameArgs(t *testing.T) {
	e, _ := LookupVideoEncoder("hevc_nvenc")
	for tenBit, filter := range map[bool]string{
		false: "-vf format=p010,hwupload,format=nv12|cuda,hwupload,scale_cuda=format=nv12",
		true:  "-vf format=nv12,hwupload,format=p010|cuda,hwupload,scale_cuda=format=p010",
	} {
		cmd := Cmd{Args: TrialGPUFrameArgs(e, tenBit)}
		mustContain(t, cmd, "-init_hw_device cuda=cu:0", filter, "-c:v hevc_nvenc")
		mustNotContain(t, cmd, "-pix_fmt")
	}
}

// One choice for every track must not upmix the narrower ones.
func TestBlanketAudioIsPerTrack(t *testing.T) {
	cmd := Cmd{Args: blanketAudioArgs(AudioSettings{Codec: "ac3"}, "out.mkv", 8, 8, 2)}
	mustContain(t, cmd, "-c:a:0 ac3 -b:a:0 640k -ac:a:0 6", "-c:a:1 ac3 -b:a:1 192k")
	mustNotContain(t, cmd, "-ac:a:1", "-ac ")

	// A codec limit applies even when no downmix was asked for.
	mustContain(t, Cmd{Args: blanketAudioArgs(AudioSettings{Codec: "libmp3lame"}, "out.mkv", 6)}, "-ac 2")
}

// Without probe data the chosen audio still honors the downmix and the
// container's codec.
func TestUnmappedEncodeAudio(t *testing.T) {
	audio := &AudioSettings{Codec: "flac", Channels: 2, ExtraArgs: []string{"-ar", "48000"}}
	cmd := BuildEncodeCmd("in.mkv", "out.mp4", DefaultVideoSettings("libx264"), audio, StreamLayout{})
	mustContain(t, cmd, "-c:a aac -b:a 192k -ac 2")
	if got := strings.Count(joined(cmd), "-ar 48000"); got != 1 {
		t.Fatalf("extra args appear %d times:\n%s", got, joined(cmd))
	}
}
