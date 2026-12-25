package app

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

// audioCopy is the panel's "leave the audio alone" codec choice.
const audioCopy = "copy"

var audioCodecChoices = []string{"aac", "eac3", "ac3", "libopus", "libmp3lame", "libvorbis", "flac"}

var audioBitrates = []int{0, 64, 96, 128, 160, 192, 256, 320, 384, 448, 512, 640}

func audioCodecLabel(codec string) string {
	switch codec {
	case audioCopy:
		return "Copy (unchanged)"
	case "aac":
		return "AAC"
	case "eac3":
		return "E-AC-3"
	case "ac3":
		return "AC-3"
	case "libopus":
		return "Opus"
	case "libmp3lame":
		return "MP3"
	case "libvorbis":
		return "Vorbis"
	case "flac":
		return "FLAC"
	}
	return codec
}

func channelsLabel(n int) string {
	switch n {
	case 1:
		return "Mono"
	case 2:
		return "Stereo"
	case 6:
		return "5.1"
	case 8:
		return "7.1"
	}
	return fmt.Sprintf("%d channels", n)
}

// videoSummary is the one-line description of a video choice.
func videoSummary(s ffx.VideoSettings) string {
	e := s.Info()
	engine := engineLabel(e.Engine)
	if e.Engine == ffx.EngineSoftware {
		engine += " " + e.Name
	}
	level := s.Level.Label()
	if s.Custom {
		level = "Custom"
	}
	return fmt.Sprintf("%s · %s · %s (%s %d)", e.Codec.Label(), engine, level, e.QualityName, s.QualityValue())
}

// audioSummary is the one-line description of an audio choice.
func audioSummary(s ffx.AudioSettings, sourceChannels int) string {
	if s.Codec == audioCopy {
		return audioCodecLabel(audioCopy)
	}
	parts := []string{audioCodecLabel(s.Codec)}
	if br := s.EffectiveBitrateKbps(sourceChannels); br > 0 {
		parts = append(parts, strconv.Itoa(br)+"k")
	}
	if n := s.OutputChannels(sourceChannels); n > 0 {
		parts = append(parts, channelsLabel(n))
	}
	return strings.Join(parts, " · ")
}

// splitArgs tokenizes user-typed ffmpeg options, honoring single and double
// quotes. No shell is involved, so nothing else is interpreted.
func splitArgs(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	quote, has := rune(0), false
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
				continue
			}
			cur.WriteRune(r)
		case r == '\'' || r == '"':
			quote, has = r, true
		case unicode.IsSpace(r):
			if has || cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
				has = false
			}
		default:
			cur.WriteRune(r)
		}
	}
	if quote != 0 {
		return nil, errors.New("unbalanced quote in extra arguments")
	}
	if has || cur.Len() > 0 {
		out = append(out, cur.String())
	}
	if len(out) > 0 && !strings.HasPrefix(out[0], "-") {
		return nil, fmt.Errorf("extra arguments must start with an option, got %q", out[0])
	}
	// An option takes at most one value, so a second bare word is a value
	// that needed quotes; ffmpeg would write it as another output file.
	for i := 1; i < len(out); i++ {
		if !strings.HasPrefix(out[i], "-") && !strings.HasPrefix(out[i-1], "-") {
			return nil, fmt.Errorf("%q is not an option; quote values that contain spaces", out[i])
		}
	}
	return out, nil
}

func joinArgs(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		switch {
		case a != "" && !strings.ContainsAny(a, " \t'\""):
			quoted[i] = a
		case !strings.Contains(a, "\""):
			quoted[i] = `"` + a + `"`
		case !strings.Contains(a, "'"):
			quoted[i] = "'" + a + "'"
		default:
			// splitArgs joins adjacent quoted parts: each double quote
			// gets single quotes of its own.
			quoted[i] = `"` + strings.ReplaceAll(a, `"`, `"'"'"`) + `"`
		}
	}
	return strings.Join(quoted, " ")
}

// hardwareNote renders why there is no hardware encoder, wrapped so the
// remedy at its end survives a narrow terminal.
func hardwareNote(reason string) string {
	return styleWarn.Width(74).Render("No hardware encoder. " + reason)
}

type panelResult int

const (
	panelOpen panelResult = iota
	panelApplied
	panelCancelled
)

// encoderPanel edits one video or audio encode choice. It is a component of
// the wizard showing it, not a screen of its own.
type encoderPanel struct {
	title string
	isVid bool
	goos  string

	caps   encoderCaps
	color  ffx.ColorProps
	codecs []ffx.VideoCodec // video codecs the output can hold
	video  ffx.VideoSettings

	noDecode bool // decoding is not configurable for this command

	audio          ffx.AudioSettings
	audioCodecs    []string
	sourceChannels int

	cursor   int
	advanced bool
	value    textinput.Model
	extra    textinput.Model
	err      string
}

// availableCodecs lists the video codecs with at least one working encoder.
func availableCodecs(caps encoderCaps, goos string) []ffx.VideoCodec {
	var out []ffx.VideoCodec
	for _, c := range ffx.VideoCodecs {
		if len(caps.encodersFor(c, goos, false)) > 0 {
			out = append(out, c)
		}
	}
	return out
}

func newVideoPanel(title string, caps encoderCaps, color ffx.ColorProps, current ffx.VideoSettings) encoderPanel {
	p := encoderPanel{title: title, isVid: true, goos: runtime.GOOS, caps: caps, color: color, video: current}
	p.codecs = availableCodecs(caps, p.goos)
	p.initInputs(current.ExtraArgs)
	if current.Custom {
		p.value.SetValue(strconv.Itoa(current.CustomValue))
	}
	return p
}

// newAudioPanel edits an audio choice; allowCopy offers leaving it untouched.
func newAudioPanel(title string, current ffx.AudioSettings, sourceChannels int, allowCopy bool) encoderPanel {
	p := encoderPanel{title: title, goos: runtime.GOOS, audio: current, sourceChannels: sourceChannels}
	p.audioCodecs = audioCodecChoices
	if allowCopy {
		p.audioCodecs = append([]string{audioCopy}, audioCodecChoices...)
	}
	p.initInputs(current.ExtraArgs)
	return p
}

// limitAudio drops the audio encoders this ffmpeg does not have, replacing
// the selected one if it is among them.
func (p *encoderPanel) limitAudio(caps encoderCaps) {
	p.audioCodecs = slices.DeleteFunc(slices.Clone(p.audioCodecs), func(name string) bool {
		return !caps.offersAudio(name)
	})
	if !caps.offersAudio(p.audio.Codec) {
		if i := slices.IndexFunc(p.audioCodecs, func(n string) bool { return n != audioCopy }); i >= 0 {
			p.audio.Codec, p.audio.BitrateKbps = p.audioCodecs[i], 0
		}
	}
}

func (p *encoderPanel) initInputs(extra []string) {
	p.value = newShortInput("")
	p.extra = newPathInput()
	p.extra.Placeholder = "e.g. -tune film"
	p.extra.SetValue(joinArgs(extra))
}

// fields lists the visible rows in order.
func (p *encoderPanel) fields() []string {
	if p.isVid {
		f := []string{"codec", "engine", "quality"}
		if e := p.video.Info(); len(e.Speeds) > 0 && (e.Engine != ffx.EngineVAAPI || p.caps[e.Name].speedDial) {
			f = append(f, "speed")
		}
		f = append(f, "advanced")
		if p.advanced {
			f = append(f, "value")
			if p.video.Info().TenBit && p.caps.canTenBit(p.video.Encoder) {
				f = append(f, "depth")
			}
			if engine := p.video.Info().Engine; (engine == ffx.EngineVAAPI || engine == ffx.EngineNVENC) && !p.noDecode {
				f = append(f, "decode")
			}
			f = append(f, "extra")
		}
		return f
	}
	f := []string{"codec"}
	if p.audio.Codec == audioCopy {
		return f
	}
	if !ffx.AudioCodecLossless(p.audio.Codec) {
		f = append(f, "bitrate")
	}
	f = append(f, "channels", "advanced")
	if p.advanced {
		f = append(f, "extra")
	}
	return f
}

func (p *encoderPanel) current() string {
	f := p.fields()
	p.cursor = min(max(p.cursor, 0), len(f)-1)
	return f[p.cursor]
}

func (p *encoderPanel) typing() bool { return textInputFocused(p.value, p.extra) }

func (p *encoderPanel) focus() {
	p.value.Blur()
	p.extra.Blur()
	switch p.current() {
	case "value":
		p.value.Focus()
	case "extra":
		p.extra.Focus()
	}
}

// cycle returns the neighbor of cur in list, wrapping around.
func cycle[T comparable](list []T, cur T, delta int) T {
	if len(list) == 0 {
		return cur
	}
	i := slices.Index(list, cur)
	if i < 0 {
		return list[0]
	}
	return list[focusStep(i, len(list), delta)]
}

// setEncoder switches encoder, dropping the values that only meant something
// for the previous one.
func (p *encoderPanel) setEncoder(name string) {
	if name == p.video.Encoder {
		return
	}
	p.video.Encoder = name
	p.video.Speed = ""
	p.video.Custom, p.video.CustomValue = false, 0
	p.value.SetValue("")
	if !p.video.Info().TenBit || !p.caps.canTenBit(name) {
		p.video.BitDepth = 0
	}
}

func (p *encoderPanel) change(delta int) {
	p.err = ""
	switch p.current() {
	case "codec":
		if p.isVid {
			codec := cycle(p.codecs, p.video.Info().Codec, delta)
			if codec != p.video.Info().Codec {
				p.setEncoder(p.caps.bestEncoder(codec, p.goos, p.color.HDR()))
			}
			return
		}
		p.audio.Codec = cycle(p.audioCodecs, p.audio.Codec, delta)
		p.audio.BitrateKbps = 0
		if p.audio.Channels > ffx.MaxChannels(p.audio.Codec) {
			p.audio.Channels = 0
		}
	case "engine":
		var names []string
		for _, e := range p.caps.encodersFor(p.video.Info().Codec, p.goos, false) {
			names = append(names, e.Name)
		}
		p.setEncoder(cycle(names, p.video.Encoder, delta))
	case "quality":
		if p.video.Custom {
			p.video.Custom = false
			p.value.SetValue("")
			return
		}
		p.video.Level = cycle(ffx.QualityLevels, p.video.Level, delta)
	case "speed":
		e := p.video.Info()
		speed := p.video.Speed
		if speed == "" {
			speed = e.DefaultSpeed
		}
		p.video.Speed = cycle(e.Speeds, speed, delta)
	case "advanced":
		p.advanced = !p.advanced
	case "depth":
		p.video.BitDepth = cycle([]int{0, 8, 10}, p.video.BitDepth, delta)
	case "decode":
		p.video.SoftwareDecode = !p.video.SoftwareDecode
	case "bitrate":
		p.audio.BitrateKbps = cycle(audioBitrates, p.audio.BitrateKbps, delta)
	case "channels":
		choices := []int{0}
		for _, n := range []int{8, 6, 2, 1} {
			if (p.sourceChannels == 0 || n < p.sourceChannels) && n <= ffx.MaxChannels(p.audio.Codec) {
				choices = append(choices, n)
			}
		}
		p.audio.Channels = cycle(choices, p.audio.Channels, delta)
	}
}

// apply validates the typed fields and folds them into the settings.
func (p *encoderPanel) apply() bool {
	extra, err := splitArgs(p.extra.Value())
	if err != nil {
		p.err = err.Error()
		return false
	}
	if !p.isVid {
		p.audio.ExtraArgs = extra
		return true
	}
	p.video.ExtraArgs = extra
	p.video.Custom, p.video.CustomValue = false, 0
	if raw := strings.TrimSpace(p.value.Value()); raw != "" {
		e := p.video.Info()
		n, err := strconv.Atoi(raw)
		if err != nil || n < e.MinValue || n > e.MaxValue {
			p.err = fmt.Sprintf("%s must be an integer between %d and %d", e.QualityName, e.MinValue, e.MaxValue)
			return false
		}
		p.video.Custom, p.video.CustomValue = true, n
	}
	return true
}

func (p *encoderPanel) update(msg tea.Msg) (panelResult, tea.Cmd) {
	if km, ok := msg.(tea.KeyMsg); ok {
		switch km.String() {
		case "esc":
			return panelCancelled, nil
		case "enter":
			if p.current() == "advanced" {
				p.change(1)
				return panelOpen, nil
			}
			if p.apply() {
				return panelApplied, nil
			}
			return panelOpen, nil
		case "up", "shift+tab":
			p.cursor = focusStep(p.cursor, len(p.fields()), -1)
			p.focus()
			return panelOpen, textinput.Blink
		case "down", "tab":
			p.cursor = focusStep(p.cursor, len(p.fields()), 1)
			p.focus()
			return panelOpen, textinput.Blink
		case "left", "right", " ":
			if !p.typing() {
				delta := 1
				if km.String() == "left" {
					delta = -1
				}
				p.change(delta)
				return panelOpen, nil
			}
		}
	}
	var cmd tea.Cmd
	switch p.current() {
	case "value":
		p.value, cmd = p.value.Update(msg)
	case "extra":
		p.extra, cmd = p.extra.Update(msg)
	}
	return panelOpen, cmd
}

// row renders one labeled choice.
func (p *encoderPanel) row(field, label, value, hint string) string {
	line := fmt.Sprintf("%-13s‹ %s ›", label, value)
	if p.current() == field {
		line = styleBold.Render("> " + line)
	} else {
		line = "  " + line
	}
	if hint != "" {
		line += "  " + styleMuted.Render(hint)
	}
	return line + "\n"
}

func (p *encoderPanel) inputRow(field, label string, in textinput.Model, hint string) string {
	marker := "  "
	if p.current() == field {
		marker = "> "
	}
	line := fmt.Sprintf("%s%-13s%s", marker, label, in.View())
	if hint != "" {
		line += "  " + styleMuted.Render(hint)
	}
	return line + "\n"
}

func (p *encoderPanel) view() string {
	var sb strings.Builder
	sb.WriteString(styleBold.Render(p.title) + "\n\n")
	for _, f := range p.fields() {
		switch f {
		case "codec":
			if p.isVid {
				sb.WriteString(p.row(f, "Codec", p.video.Info().Codec.Label(), ""))
			} else {
				sb.WriteString(p.row(f, "Codec", audioCodecLabel(p.audio.Codec), ""))
			}
		case "engine":
			e := p.video.Info()
			label, hint := "Software ("+e.Name+")", "slower, smallest files for the quality"
			if e.Engine != ffx.EngineSoftware {
				label = "Hardware (" + engineLabel(e.Engine) + ")"
				hint = "much faster, can need more space than software"
			}
			sb.WriteString(p.row(f, "Engine", label, hint))
		case "quality":
			level := p.video.Level.Label()
			value := fmt.Sprintf("%s %d", p.video.Info().QualityName, p.video.QualityValue())
			if strings.TrimSpace(p.value.Value()) != "" {
				level, value = "Custom", p.video.Info().QualityName+" "+strings.TrimSpace(p.value.Value())
			}
			sb.WriteString(p.row(f, "Quality", level, value))
		case "speed":
			speed := p.video.Speed
			if speed == "" {
				speed = p.video.Info().DefaultSpeed + " (default)"
			}
			sb.WriteString(p.row(f, "Speed", speed, ""))
		case "bitrate":
			effective := p.audio.EffectiveBitrateKbps(p.sourceChannels)
			value := fmt.Sprintf("Auto (%dk)", effective)
			if chosen := p.audio.BitrateKbps; chosen > 0 {
				value = fmt.Sprintf("%dk", chosen)
				if effective < chosen {
					value += fmt.Sprintf(" (codec limit %dk)", effective)
				}
			}
			sb.WriteString(p.row(f, "Bitrate", value, ""))
		case "channels":
			value := "Keep"
			if p.audio.Channels > 0 {
				value = "Downmix to " + channelsLabel(p.audio.Channels)
			} else if n := p.audio.OutputChannels(p.sourceChannels); n > 0 && n < p.sourceChannels {
				value = "Downmix to " + channelsLabel(n) + " (codec limit)"
			}
			sb.WriteString(p.row(f, "Channels", value, ""))
		case "advanced":
			arrow := "▸"
			if p.advanced {
				arrow = "▾"
			}
			line := "  Advanced " + arrow
			if p.current() == f {
				line = styleBold.Render("> Advanced " + arrow)
			}
			sb.WriteString(line + "\n")
		case "value":
			e := p.video.Info()
			direction := "lower is better"
			if e.HigherIsBetter {
				direction = "higher is better"
			}
			sb.WriteString(p.inputRow(f, "Exact "+e.QualityName, p.value,
				fmt.Sprintf("%d-%d, %s; blank = use Quality", e.MinValue, e.MaxValue, direction)))
		case "depth":
			value := "Same as source"
			if p.video.BitDepth > 0 {
				value = fmt.Sprintf("%d-bit", p.video.BitDepth)
			}
			sb.WriteString(p.row(f, "Bit depth", value, ""))
		case "decode":
			value := "GPU"
			if p.video.SoftwareDecode {
				value = "CPU"
			}
			sb.WriteString(p.row(f, "Decoding", value, ""))
		case "extra":
			sb.WriteString(p.inputRow(f, "Extra args", p.extra, "added to the ffmpeg output options"))
		}
	}
	if p.isVid {
		if reason := p.caps.hardwareProblem(p.video.Info().Codec, p.goos); reason != "" {
			sb.WriteString("\n" + hardwareNote(reason) + "\n")
		}
	}
	sb.WriteString(renderErrLine(p.err))
	sb.WriteString("\n" + styleMuted.Render("↑/↓ field • ←/→ change • Enter apply • Esc cancel"))
	return sb.String()
}
