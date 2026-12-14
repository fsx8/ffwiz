package app

import (
	tea "github.com/charmbracelet/bubbletea"
	"path/filepath"
	"strings"
	"testing"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	"github.com/fsx8/ffwiz/internal/ffprobe"
)

// sameArgs compares two argument slices element-wise.
func sameArgs(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func audioCheckOf(t *testing.T, cmd tea.Cmd) audioCheckDoneMsg {
	t.Helper()
	for _, msg := range msgsOf(cmd) {
		if c, ok := msg.(audioCheckDoneMsg); ok {
			return c
		}
	}
	t.Fatal("no audioCheckDoneMsg produced")
	return audioCheckDoneMsg{}
}

func TestExtractAudio_HappyPathRunsExtractCmd(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "clip.mkv")
	in := filepath.Join(dir, "clip.mkv")
	cfg := Config{Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{in: videoWithAudio("10")}}}
	m := newExtractAudioWizard(cfg, in)

	m.Update(audioCheckOf(t, m.Init()))
	if m.loading {
		t.Fatal("the audio check must clear the loading state")
	}
	if !m.hasAudio {
		t.Fatal("expected the audio check to find audio")
	}

	m.Update(keyMsg("enter")) // format -> output
	if m.mode != "output" {
		t.Fatalf("enter on the format step must advance to the output step, got %q", m.mode)
	}
	if want := ffx.ExtractAudioOutputName(in, "mp3"); m.out.Value() != want {
		t.Fatalf("default output = %q, want %q", m.out.Value(), want)
	}

	_, cmd := m.Update(keyMsg("enter")) // output -> exec
	em := execOfPush(t, cmd)
	wantCmd := ffx.BuildExtractAudioCmd(in, "mp3", filepath.Join(dir, "clip_audio.mp3"), 1)
	if !sameArgs(em.cmd.Args, wantCmd.Args) {
		t.Fatalf("exec args:\ngot  %#v\nwant %#v", em.cmd.Args, wantCmd.Args)
	}
	if got := em.cmd.Name; got != "ffmpeg" {
		t.Fatalf("exec command = %q, want ffmpeg", got)
	}
}

func TestExtractAudio_NoAudioSurfacesWarningAndBlocks(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "silent.mp4")
	in := filepath.Join(dir, "silent.mp4")
	silent := &ffprobe.ProbeResult{
		Streams: []ffprobe.Stream{{Index: 0, CodecType: "video", CodecName: "h264"}},
	}
	cfg := Config{Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{in: silent}}}
	m := newExtractAudioWizard(cfg, in)

	m.Update(audioCheckOf(t, m.Init()))
	if m.loading {
		t.Fatal("the audio check must clear the loading state")
	}
	if m.hasAudio {
		t.Fatal("a video-only file must report no audio")
	}
	if m.err == "" {
		t.Fatal("the no-audio finding must surface as a warning")
	}
	if !strings.Contains(m.View(), "no audio stream found") {
		t.Fatalf("the view must explain the missing audio:\n%s", m.View())
	}

	_, cmd := m.Update(keyMsg("enter"))
	if hasMsg[pushMsg](msgsOf(cmd)) {
		t.Fatal("enter must not run an extract on a file without audio")
	}
}

func TestExtractAudio_MultiTrackPickerAndCopyMode(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "movie.mkv")
	in := filepath.Join(dir, "movie.mkv")
	multi := &ffprobe.ProbeResult{
		Format: ffprobe.Format{Duration: "10"},
		Streams: []ffprobe.Stream{
			{Index: 0, CodecType: "video", CodecName: "hevc"},
			{Index: 1, CodecType: "audio", CodecName: "dts", SampleRate: "48000", Channels: 6, Tags: map[string]string{"language": "eng", "title": "DTS 5.1"}},
			{Index: 2, CodecType: "audio", CodecName: "eac3", SampleRate: "48000", Channels: 6, Tags: map[string]string{"language": "deu", "title": "EAC3 5.1"}},
		},
	}
	cfg := Config{Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{in: multi}}}
	m := newExtractAudioWizard(cfg, in)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})

	m.Update(audioCheckOf(t, m.Init()))
	if m.mode != "track" {
		t.Fatalf("multi-audio file must open track picker first, got mode=%q", m.mode)
	}
	if !strings.Contains(m.View(), "EAC3 5.1") {
		t.Fatalf("track picker must display track titles:\n%s", m.View())
	}

	// Pick second audio track (index 2, eac3).
	m.Update(keyMsg("down"))
	m.Update(keyMsg("enter")) // track -> format
	if m.mode != "format" {
		t.Fatalf("expected format mode after picking track, got %q", m.mode)
	}

	// Esc from format returns to track picker.
	m.Update(keyMsg("esc"))
	if m.mode != "track" {
		t.Fatalf("esc from format on multi-track file must return to track picker, got %q", m.mode)
	}
	m.Update(keyMsg("enter")) // back to format

	// Select copy (index 3: mp3, flac, wav, copy).
	m.Update(keyMsg("down"))
	m.Update(keyMsg("down"))
	m.Update(keyMsg("down"))
	m.Update(keyMsg("enter")) // format -> output
	if m.mode != "output" {
		t.Fatalf("expected output mode, got %q", m.mode)
	}
	if got, want := m.out.Value(), "movie_audio.eac3"; got != want {
		t.Fatalf("copy default output = %q, want %q", got, want)
	}

	// Incompatible extension in copy mode is refused with a clear message.
	m.out.SetValue("movie_audio.mp3")
	_, badCmd := m.Update(keyMsg("enter"))
	if hasMsg[pushMsg](msgsOf(badCmd)) {
		t.Fatal("copy mode must refuse incompatible container extension")
	}
	if !strings.Contains(m.err, "cannot stream-copy") {
		t.Fatalf("expected clear refusal message, got %q", m.err)
	}

	// Valid native extension succeeds with -map 0:2 -c:a copy.
	m.out.SetValue("movie_audio.eac3")
	_, cmd := m.Update(keyMsg("enter"))
	em := execOfPush(t, cmd)
	wantCmd := ffx.BuildExtractAudioCmd(in, "copy", filepath.Join(dir, "movie_audio.eac3"), 2)
	if !sameArgs(em.cmd.Args, wantCmd.Args) {
		t.Fatalf("exec args:\ngot  %#v\nwant %#v", em.cmd.Args, wantCmd.Args)
	}
}
