package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	ffprobe "github.com/fsx8/ffwiz/internal/ffprobe"
)

// Esc must never climb past the wizard's start directory: after browsing
// to a sibling (or any unrelated subtree) of startDir, walking up would
// ascend to "/" and never pop, leaving Esc trapped.
func TestJoinWizard_EscFromSiblingDirectoryPops(t *testing.T) {
	base := t.TempDir()
	start := filepath.Join(base, "start")
	sibling := filepath.Join(base, "sibling")
	for _, d := range []string{start, sibling} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m := newJoinWizard(Config{}, start)

	m.Update(keyMsg("down")) // cursor to ".."
	m.Update(keyMsg("enter"))
	if m.dir != base {
		t.Fatalf("dir = %q, want %q", m.dir, base)
	}
	m.Update(keyMsg("down")) // cursor to sibling
	m.Update(keyMsg("enter"))
	if m.dir != sibling {
		t.Fatalf("dir = %q, want %q", m.dir, sibling)
	}

	// startDir does not lie inside the sibling: Esc must leave the wizard.
	_, cmd := m.Update(keyMsg("esc"))
	if !hasMsg[popMsg](msgsOf(cmd)) {
		t.Fatal("esc from a sibling of the start directory must pop, not climb towards /")
	}
}

// Esc inside a descendant of startDir walks up one level at a time and
// only pops once the start directory itself is reached.
func TestJoinWizard_EscFromDeepDescendantWalksUpOneLevel(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	deep := filepath.Join(sub, "deeper")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	m := newJoinWizard(Config{}, root)

	m.Update(keyMsg("down"))
	m.Update(keyMsg("enter")) // -> root/sub
	m.Update(keyMsg("down"))
	m.Update(keyMsg("enter")) // -> root/sub/deeper

	m.Update(keyMsg("esc"))
	if m.dir != sub {
		t.Fatalf("esc must walk up one level, dir = %q want %q", m.dir, sub)
	}
	m.Update(keyMsg("esc"))
	if m.dir != root {
		t.Fatalf("esc must walk up one level, dir = %q want %q", m.dir, root)
	}
	_, cmd := m.Update(keyMsg("esc"))
	if !hasMsg[popMsg](msgsOf(cmd)) {
		t.Fatal("esc at the start directory must pop the screen")
	}
}

// The join picker must accept the same video family the rest of the app
// lists; TV recordings (.ts/.m2ts) and legacy containers were missing.
func TestJoinWizard_ListsAllCommonVideoExtensions(t *testing.T) {
	dir := t.TempDir()
	names := []string{
		"clip.m4v", "clip.ts", "clip.m2ts", "clip.mpg",
		"clip.mpeg", "clip.flv", "clip.wmv", "clip.ogv",
	}
	for _, n := range names {
		writeFile(t, dir, n)
	}
	m := newJoinWizard(Config{}, dir)
	for _, n := range names {
		found := false
		for _, it := range m.list.Items() {
			if ji, ok := it.(*joinItem); ok && ji.name == n {
				found = true
			}
		}
		if !found {
			t.Errorf("%s must be listed as joinable", n)
		}
	}
}

// probe of a rotated anamorphic clip: the target must be the SAR-adjusted
// display geometry (1080x1920 display of the 1920x1080 coded frame,
// widened by 64:45), not the coded landscape pixels.
func TestJoinWizard_TargetUsesDisplayDimensionsAndSAR(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.mp4")
	writeFile(t, dir, "b.mp4")
	resA := videoWithAudio("10")
	resA.Streams[0].Width = 1920
	resA.Streams[0].Height = 1080
	resA.Streams[0].SampleAspectRatio = "64:45"
	resA.Streams[0].SideData = []ffprobe.StreamSideData{{SideDataType: "DisplayMatrix", Rotation: -90}}
	cfg := Config{Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{
		filepath.Join(dir, "a.mp4"): resA,
		filepath.Join(dir, "b.mp4"): videoWithAudio("12"),
	}}}
	m := newJoinWizard(cfg, dir)

	m.Update(keyMsg("down"))
	m.Update(keyMsg(" "))
	m.Update(keyMsg("down"))
	m.Update(keyMsg(" "))
	m.Update(keyMsg("enter"))           // -> output
	_, cmd := m.Update(keyMsg("enter")) // -> probing
	var probe joinProbeMsg
	for _, msg := range msgsOf(cmd) {
		if p, ok := msg.(joinProbeMsg); ok {
			probe = p
		}
	}
	if probe.err != nil {
		t.Fatalf("probe failed: %v", probe.err)
	}
	// DisplayDims swaps to 1080x1920 (±90° autorotation); 1080 * 64/45
	// widens to 1536.
	if probe.target.Width != 1536 || probe.target.Height != 1920 {
		t.Fatalf("target must be the SAR-adjusted display geometry, got %+v", probe.target)
	}
}

// Joining re-encodes to 8-bit SDR, so an HDR probe fixture must show the
// crush note on the confirm view.
func TestJoinWizard_ConfirmShowsCrushNoteForHDR(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.mp4")
	writeFile(t, dir, "b.mp4")
	resHDR := videoWithAudio("10")
	resHDR.Streams[0].ColorTransfer = "smpte2084"
	resHDR.Streams[0].PixFmt = "yuv420p10le"
	cfg := Config{Prober: &fakeProber{results: map[string]*ffprobe.ProbeResult{
		filepath.Join(dir, "a.mp4"): resHDR,
		filepath.Join(dir, "b.mp4"): videoWithAudio("12"),
	}}}
	m := newJoinWizard(cfg, dir)

	m.Update(keyMsg("down"))
	m.Update(keyMsg(" "))
	m.Update(keyMsg("down"))
	m.Update(keyMsg(" "))
	m.Update(keyMsg("enter"))           // -> output
	_, cmd := m.Update(keyMsg("enter")) // -> probing
	var probe joinProbeMsg
	for _, msg := range msgsOf(cmd) {
		if p, ok := msg.(joinProbeMsg); ok {
			probe = p
		}
	}
	if probe.err != nil {
		t.Fatalf("probe failed: %v", probe.err)
	}
	m.Update(probe)
	if m.step != "confirm" {
		t.Fatalf("expected confirm step, got %q", m.step)
	}
	view := m.confirmView()
	if !strings.Contains(view, "washed out") {
		t.Fatalf("confirm view must show the HDR crush note:\n%s", view)
	}
	if !strings.Contains(view, "HDR10") {
		t.Fatalf("crush note should name the source format:\n%s", view)
	}
}

// Plain 8-bit SDR input stays note-free.
func TestJoinWizard_ConfirmHidesCrushNoteForSDR(t *testing.T) {
	m := newJoinWizard(Config{}, t.TempDir())
	m.inputs = []ffx.JoinInput{
		{Path: "/x/a.mp4", HasAudio: true},
		{Path: "/x/b.mp4", HasAudio: true},
	}
	m.target = ffx.JoinTargets{Width: 640, Height: 360, SampleRate: "48000"}
	m.transfer, m.pixFmt = "", "yuv420p"
	if strings.Contains(m.confirmView(), "washed out") {
		t.Fatal("plain 8-bit SDR input must not show the crush note")
	}
}

// An unset SAR ("0:1") must widen nothing; junk SARs must not crash the
// probe.
func TestDisplayWidth(t *testing.T) {
	cases := []struct {
		sar  string
		want int
	}{
		{"", 320},
		{"0:1", 320},
		{"1:1", 320},
		{"64:45", 455}, // 320 * 64/45 = 455.1 -> round 455
		{"2", 640},     // bare numerator: den defaults to 1
		{"junk", 320},
		{"0:0", 320},
		{"-2:1", 320},
	}
	for _, c := range cases {
		if got := displayWidth(320, c.sar); got != c.want {
			t.Errorf("displayWidth(320, %q) = %d, want %d", c.sar, got, c.want)
		}
	}
}

// insideStartDir is the Esc walk-up guard: strictly inside the subtree,
// nothing else (the start itself, parents, siblings, prefix-adjacent
// names, a "/" start directory) matches.
func TestInsideStartDir(t *testing.T) {
	cases := []struct {
		dir, start string
		want       bool
	}{
		{"/a", "/a", false},       // the start itself
		{"/a/b", "/a", true},      // descendant
		{"/a/b/c", "/a", true},    // deeper descendant
		{"/ab", "/a", false},      // prefix-adjacent sibling
		{"/a/b/../c", "/a", true}, // cleaned detour stays inside
		{"/a/../b", "/a", false},  // a detour that lands outside
		{"/a-b", "/a", false},     // dash-sibling must not prefix-match
		{"/x/y", "/", true},       // a "/" start: everything is inside
		{"/", "/", false},         // ...including "/" itself
		{"/", "/a", false},        // parent of the start pops
	}
	for _, c := range cases {
		if got := insideStartDir(c.dir, c.start); got != c.want {
			t.Errorf("insideStartDir(%q, %q) = %v, want %v", c.dir, c.start, got, c.want)
		}
	}
}

// Esc one level ABOVE the start directory (user browsed up past it) pops
// instead of climbing further.
func TestJoinWizard_EscAboveStartDirectoryPops(t *testing.T) {
	base := t.TempDir()
	start := filepath.Join(base, "start")
	if err := os.Mkdir(start, 0o755); err != nil {
		t.Fatal(err)
	}
	m := newJoinWizard(Config{}, start)

	m.Update(keyMsg("down")) // cursor to ".."
	m.Update(keyMsg("enter"))
	if m.dir != base {
		t.Fatalf("dir = %q, want %q", m.dir, base)
	}
	_, cmd := m.Update(keyMsg("esc"))
	if !hasMsg[popMsg](msgsOf(cmd)) {
		t.Fatal("esc above the start directory must pop, not climb further")
	}
}

// Guard against a regression: an erroring probe still carries no target.
func TestJoinWizard_ProbeErrorCarriesNoCrushFields(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{Prober: &fakeProber{err: map[string]error{
		filepath.Join(dir, "x.mp4"): errors.New("boom"),
	}}}
	m := newJoinWizard(cfg, dir)
	cmd := m.probeCmd([]string{filepath.Join(dir, "x.mp4")})
	var probe joinProbeMsg
	for _, msg := range msgsOf(cmd) {
		if p, ok := msg.(joinProbeMsg); ok {
			probe = p
		}
	}
	if probe.err == nil || probe.transfer != "" || probe.pixFmt != "" {
		t.Fatalf("expected bare error probe, got %+v", probe)
	}
}
