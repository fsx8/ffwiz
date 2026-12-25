package app

import (
	"context"
	"slices"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

// coverScreen stands for whatever was pushed on top of a wizard.
type coverScreen struct{}

func (coverScreen) Init() tea.Cmd                       { return nil }
func (coverScreen) Update(tea.Msg) (tea.Model, tea.Cmd) { return coverScreen{}, nil }
func (coverScreen) View() string                        { return "" }

func TestRootDeliversCapsToCoveredWizard(t *testing.T) {
	w := newCompressWizard(Config{Runner: hwProbeRunner{}}, "in.mkv")
	root := &rootModel{stack: []tea.Model{w, coverScreen{}}}
	root.Update(capsMsg{caps: softwareCaps(), owner: w})
	if !w.enc.capsReady {
		t.Fatal("the covered wizard never got its detection result")
	}
}

func TestLeavingAScreenCancelsDetection(t *testing.T) {
	w := newCompressWizard(Config{Runner: hwProbeRunner{}}, "in.mkv")
	ctx, cancel := context.WithCancel(context.Background())
	w.enc.capsCancel = cancel
	root := &rootModel{stack: []tea.Model{coverScreen{}, w}}
	root.Update(popMsg{})
	if ctx.Err() == nil {
		t.Fatal("detection still runs after its screen was left")
	}
}

func TestSplitArgsRejectsUnquotedValue(t *testing.T) {
	if _, err := splitArgs("-metadata title=My Movie"); err == nil {
		t.Fatal("the stray word would become another output file")
	}
	if _, err := splitArgs("-an -tune film -itsoffset -5"); err != nil {
		t.Fatal(err)
	}
}

func TestLimitAudioReplacesUnavailableChoice(t *testing.T) {
	p := newAudioPanel("", ffx.AudioSettings{Codec: "libvorbis"}, 2, true)
	p.limitAudio(encoderCaps{"libvorbis": {}})
	if p.audio.Codec != "aac" || slices.Contains(p.audioCodecs, "libvorbis") {
		t.Fatalf("codec = %q, offered %v", p.audio.Codec, p.audioCodecs)
	}
}

func TestUnansweredDetectionIsNotConclusive(t *testing.T) {
	if _, conclusive := probeEncoders(context.Background(), hwProbeRunner{}, linuxEnv(nil)); conclusive {
		t.Fatal("an empty encoder list must be asked for again")
	}
	if _, conclusive := probeEncoders(context.Background(), hwProbeRunner{listed: allListed}, linuxEnv(nil)); !conclusive {
		t.Fatal("encoders that fail their trial are a real answer")
	}
}

// Without an HEVC encoder in this ffmpeg, the default is one that exists.
func TestDefaultCodecSkipsMissingEncoders(t *testing.T) {
	caps := encoderCaps{"libx264": {available: true}, "libvpx": {available: true}}
	if got := defaultCodec(caps, "linux", "out.mp4", true, true); got != ffx.CodecH264 {
		t.Fatalf("mp4 default = %s", got)
	}
	if got := defaultCodec(caps, "linux", "out.webm", false, false); got != ffx.CodecVP8 {
		t.Fatalf("webm default = %s", got)
	}
}

func TestJoinArgsRoundTripsBothQuotes(t *testing.T) {
	want := []string{"-metadata", `title=Alice's "Film"`}
	got, err := splitArgs(joinArgs(want))
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("round trip = %q, %v", got, err)
	}
}

// The VAAPI speed setting is offered and applied on Intel only.
func TestVAAPISpeedIsIntelOnly(t *testing.T) {
	runner := hwProbeRunner{listed: allListed, ok: "hevc_vaapi"}
	for _, intel := range []bool{true, false} {
		env := linuxEnv(nil)
		env.intel = intel
		caps := detectEncoders(context.Background(), runner, env)
		v := caps.adapt(ffx.DefaultVideoSettings("hevc_vaapi"))
		if v.SpeedDial != intel {
			t.Fatalf("intel=%v: SpeedDial = %v", intel, v.SpeedDial)
		}
		p := newVideoPanel("", caps, ffx.ColorProps{}, v)
		if got := slices.Contains(p.fields(), "speed"); got != intel {
			t.Fatalf("intel=%v: speed row shown = %v", intel, got)
		}
	}
}
