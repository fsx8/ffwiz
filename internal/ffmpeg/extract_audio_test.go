package ffmpeg

import (
	"reflect"
	"testing"
)

func TestCopyAudioExtFor(t *testing.T) {
	cases := []struct {
		codec string
		want  string
	}{
		{"aac", "m4a"},
		{"alac", "m4a"},
		{"mp3", "mp3"},
		{"opus", "opus"},
		{"vorbis", "ogg"},
		{"flac", "flac"},
		{"ac3", "ac3"},
		{"eac3", "eac3"},
		{"dts", "mka"},
		{"truehd", "mka"},
		{"pcm_s16le", "mka"},
		{"pcm_s24le", "mka"},
		{"unknown", "mka"},
	}
	for _, c := range cases {
		if got := CopyAudioExtFor(c.codec); got != c.want {
			t.Fatalf("CopyAudioExtFor(%q) = %q, want %q", c.codec, got, c.want)
		}
	}
}

func TestCanCopyAudioToOutput(t *testing.T) {
	cases := []struct {
		codec string
		out   string
		want  bool
	}{
		{"aac", "out.m4a", true},
		{"aac", "out.mp3", false},
		{"dts", "out.mka", true},
		{"dts", "out.m4a", false},
		{"dts", "out.mp4", false},
		{"opus", "out.opus", true},
		{"opus", "out.webm", true},
		{"opus", "out.m4a", false},
		{"vorbis", "out.ogg", true},
		{"flac", "out.flac", true},
		{"flac", "out.m4a", false},
		{"pcm_s24le", "out.wav", true},
		{"pcm_s24le", "out.mka", true},
		{"aac", "out.wav", false},
		{"eac3", "out.eac3", true},
		{"ac3", "out.ac3", true},
	}
	for _, c := range cases {
		if got := CanCopyAudioToOutput(c.codec, c.out); got != c.want {
			t.Fatalf("CanCopyAudioToOutput(%q, %q) = %v, want %v", c.codec, c.out, got, c.want)
		}
	}
}

func TestBuildExtractAudioCmd_CopyMode(t *testing.T) {
	cmd := BuildExtractAudioCmd("in.mkv", "copy", "out.mka", 2)
	want := []string{"-i", "in.mkv", "-map", "0:2", "-c:a", "copy", "-y", "out.mka"}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("got  %#v\nwant %#v", cmd.Args, want)
	}

	auto := BuildExtractAudioCmd("in.mkv", "copy", "out.m4a", -1)
	wantAuto := []string{"-i", "in.mkv", "-vn", "-c:a", "copy", "-y", "out.m4a"}
	if !reflect.DeepEqual(auto.Args, wantAuto) {
		t.Fatalf("got  %#v\nwant %#v", auto.Args, wantAuto)
	}
}
