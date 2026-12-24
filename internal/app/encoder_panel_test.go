package app

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

// hwTracksWizard is a tracks wizard with one H.264 video and one 5.1 E-AC-3
// audio track on a machine with VAAPI.
func hwTracksWizard() *tracksWizard {
	m := newTracksWizard(Config{}, "/tmp/clip.mkv")
	m.loading = false
	m.caps["hevc_vaapi"] = encoderStatus{available: true, tenBit: true}
	m.caps["h264_vaapi"] = encoderStatus{available: true}
	m.tracks = []trackView{
		{Track: ffx.Track{Index: 0, Type: ffx.TrackVideo, Codec: "h264"}, Width: 1920, Height: 800},
		{Track: ffx.Track{Index: 1, Type: ffx.TrackAudio, Codec: "eac3", Channels: 6, ChannelLayout: "5.1(side)"}, Channels: 6},
	}
	m.actions = map[int]ffx.TrackActionInfo{0: {Action: ffx.ActionKeep}, 1: {Action: ffx.ActionKeep}}
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	return m
}

func TestTracksCodecChooserDefaultsToHardware(t *testing.T) {
	linuxOnly(t)
	m := hwTracksWizard()
	m.Update(keyMsg("c"))
	m.Update(keyMsg("enter")) // HEVC is listed first

	v := m.actions[0].Video
	if v == nil || v.Encoder != "hevc_vaapi" || v.Level != ffx.LevelMedium {
		t.Fatalf("video settings = %+v, want hevc_vaapi at Medium", v)
	}
	if !strings.Contains(m.View(), "CONVERT:hevc_vaapi qp") {
		t.Fatalf("the track line must show the chosen settings:\n%s", m.View())
	}
}

func TestTracksEncoderSettingsFromChooser(t *testing.T) {
	linuxOnly(t)
	for name, open := range map[string]func(*tracksWizard){
		"s key": func(m *tracksWizard) { m.Update(keyMsg("s")) },
		"menu entry": func(m *tracksWizard) {
			for {
				if it, ok := m.codecList.SelectedItem().(codecItem); ok && it.settings {
					break
				}
				m.Update(keyMsg("down"))
			}
			// The entry opens with the codec highlighted last; go back to
			// HEVC inside the panel.
			m.Update(keyMsg("enter"))
			for m.panel.video.Info().Codec != ffx.CodecHEVC {
				m.Update(keyMsg("right"))
			}
		},
	} {
		m := hwTracksWizard()
		m.Update(keyMsg("c"))
		open(m)
		if m.step != "encoder" {
			t.Fatalf("%s: step = %q, want encoder", name, m.step)
		}
		m.Update(keyMsg("down"))  // engine
		m.Update(keyMsg("right")) // hardware -> software
		m.Update(keyMsg("down"))  // quality
		m.Update(keyMsg("left"))  // Medium -> High
		m.Update(keyMsg("enter"))

		v := m.actions[0].Video
		if m.step != "tracks" || v == nil || v.Encoder != "libx265" || v.Level != ffx.LevelHigh {
			t.Fatalf("%s: step=%q settings=%+v, want libx265 High", name, m.step, v)
		}
	}
}

func TestTracksEncoderPanelEscKeepsTrack(t *testing.T) {
	linuxOnly(t)
	m := hwTracksWizard()
	m.Update(keyMsg("c"))
	m.Update(keyMsg("s"))
	m.Update(keyMsg("esc"))
	if m.step != "codec" {
		t.Fatalf("esc from the panel returns to the chooser, got %q", m.step)
	}
	m.Update(keyMsg("esc"))
	if m.step != "tracks" || m.actions[0].Action != ffx.ActionKeep {
		t.Fatalf("cancelling must not convert: step=%q action=%q", m.step, m.actions[0].Action)
	}
}

func TestTracksAudioSettingsBitrateAndDownmix(t *testing.T) {
	linuxOnly(t)
	m := hwTracksWizard()
	m.cursor = 1
	m.Update(keyMsg("c"))
	m.Update(keyMsg("s")) // AAC is highlighted
	m.Update(keyMsg("down"))
	m.Update(keyMsg("right")) // bitrate: auto -> 64k
	m.Update(keyMsg("down"))
	m.Update(keyMsg("right")) // channels: keep -> stereo
	m.Update(keyMsg("enter"))

	a := m.actions[1].Audio
	if a == nil || a.Codec != "aac" || a.BitrateKbps != 64 || a.Channels != 2 {
		t.Fatalf("audio settings = %+v, want aac 64k stereo", a)
	}
}

func TestAudioSettingsReachTheCommand(t *testing.T) {
	tracks := []ffx.Track{{Index: 1, Type: ffx.TrackAudio, Codec: "eac3", Channels: 6, ChannelLayout: "5.1(side)"}}
	cmd := ffx.BuildInteractiveConvertCmd("in.mkv", "out.mkv", tracks,
		map[int]ffx.TrackActionInfo{0: {Action: ffx.ActionConvert, Codec: "aac"}})
	// Keeping 5.1 relabels the side layout and targets a surround bitrate.
	for flag, want := range map[string]string{"-b:a:0": "384k", "-filter:a:0": "aformat=channel_layouts=5.1"} {
		if got := flagValue(cmd.Args, flag); got != want {
			t.Fatalf("%s = %q, want %q", flag, got, want)
		}
	}
}

func TestSplitArgs(t *testing.T) {
	got, err := splitArgs(`-tune film -metadata title="My Movie"`)
	want := []string{"-tune", "film", "-metadata", "title=My Movie"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("splitArgs = %q, %v", got, err)
	}
	if again, err := splitArgs(joinArgs(got)); err != nil || !slices.Equal(again, want) {
		t.Fatalf("joinArgs must round-trip, got %q, %v", again, err)
	}
	for _, bad := range []string{`-x "open`, "film"} {
		if _, err := splitArgs(bad); err == nil {
			t.Fatalf("%q must be rejected", bad)
		}
	}
}
