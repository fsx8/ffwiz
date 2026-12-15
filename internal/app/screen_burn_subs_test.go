package app

import (
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fsx8/ffwiz/internal/ffprobe"
)

func burnProbeOf(t *testing.T, cmd tea.Cmd) burnSubProbeMsg {
	t.Helper()
	for _, msg := range msgsOf(cmd) {
		if p, ok := msg.(burnSubProbeMsg); ok {
			return p
		}
	}
	t.Fatal("no burnSubProbeMsg produced")
	return burnSubProbeMsg{}
}

func TestBurnSubsWizard_EmbeddedSubSkipsBitmapIndex(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "movie.mkv")
	res := &ffprobe.ProbeResult{
		Format: ffprobe.Format{Duration: "10"},
		Streams: []ffprobe.Stream{
			{Index: 0, CodecType: "video", CodecName: "h264"},
			{Index: 1, CodecType: "audio", CodecName: "aac"},
			{Index: 2, CodecType: "subtitle", CodecName: "hdmv_pgs_subtitle", Tags: map[string]string{"language": "eng"}},         // si=0 (bitmap, skipped)
			{Index: 3, CodecType: "subtitle", CodecName: "subrip", Tags: map[string]string{"language": "deu", "title": "German"}}, // si=1
		},
	}
	m := newBurnSubsWizard(Config{Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{in: res}}}, in)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m.Update(burnProbeOf(t, m.Init()))

	if m.bitmapCount != 1 {
		t.Fatalf("expected bitmapCount=1, got %d", m.bitmapCount)
	}
	// First selectable item must be si=1 (not si=0!).
	m.Update(keyMsg("enter")) // source -> output
	if m.step != "output" || m.subIdx != 1 || m.subFile != "" {
		t.Fatalf("expected embedded si=1 on output step, got step=%q subIdx=%d subFile=%q", m.step, m.subIdx, m.subFile)
	}
	_, cmd := m.Update(keyMsg("enter"))
	em := execOfPush(t, cmd)
	if !strings.Contains(flagValue(em.cmd.Args, "-vf"), ":si=1") {
		t.Fatalf("expected :si=1 in -vf, got %#v", em.cmd.Args)
	}
}

func TestBurnSubsWizard_ExternalSubtitleEscapesApostrophe(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "movie.mp4")
	writeFile(t, dir, "movie.mp4")
	writeFile(t, dir, "it's.srt")
	res := &ffprobe.ProbeResult{
		Format:  ffprobe.Format{Duration: "10"},
		Streams: []ffprobe.Stream{{Index: 0, CodecType: "video", CodecName: "h264"}},
	}
	m := newBurnSubsWizard(Config{Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{in: res}}}, in)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m.Update(burnProbeOf(t, m.Init()))

	// Only option is "Choose external subtitle file…".
	m.Update(keyMsg("enter")) // -> browse
	if m.step != "browse" {
		t.Fatalf("expected browse step, got %q", m.step)
	}
	m.Update(keyMsg("down"))  // ".." -> it's.srt
	m.Update(keyMsg("enter")) // -> output
	if m.step != "output" || filepath.Base(m.subFile) != "it's.srt" {
		t.Fatalf("expected output step with it's.srt, got step=%q subFile=%q", m.step, m.subFile)
	}
	_, cmd := m.Update(keyMsg("enter"))
	em := execOfPush(t, cmd)
	if vf := flagValue(em.cmd.Args, "-vf"); !strings.Contains(vf, `it\\\'s.srt`) {
		t.Fatalf("expected escaped apostrophe in -vf, got %q", vf)
	}
}
