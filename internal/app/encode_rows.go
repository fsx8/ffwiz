package app

import (
	"context"
	"github.com/charmbracelet/bubbles/textinput"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
)

const (
	videoRow = iota + 1
	audioRow
)

const capsPendingMsg = "still checking which encoders work here; try again in a moment"

// encodeSpec describes the re-encode a wizard is about to run.
type encodeSpec struct {
	level ffx.QualityLevel
	// shrink marks a job that is about size: it defaults to HEVC even where
	// only the CPU can do it.
	shrink bool
	color  ffx.ColorProps
	// hdrNote is the probe's note about an HDR or 10-bit source.
	hdrNote string

	video bool // show the video row
	audio bool // show the audio row
	// audioDefault is the starting audio choice; copyAudio offers leaving
	// the audio untouched.
	audioDefault   ffx.AudioSettings
	copyAudio      bool
	sourceChannels int   // widest source audio track; 0 = unknown
	trackChannels  []int // per audio track, where each one is converted
	noDecode       bool  // the command's decoding is not configurable
}

// reencodeSpec is the spec of an edit that re-encodes the video and leaves
// the audio alone.
func reencodeSpec(level ffx.QualityLevel, color ffx.ColorProps, hdrNote string) encodeSpec {
	return encodeSpec{level: level, color: color, hdrNote: hdrNote, video: true}
}

// encodeRows is what a wizard's last step shows about its re-encode: the
// video and audio choice, each opening the shared settings panel. Until the
// user applies a choice, the default follows the source, the output name and
// what this machine can do.
type encodeRows struct {
	caps       encoderCaps
	capsReady  bool
	capsCancel context.CancelFunc
	config     Config

	spec  encodeSpec
	video *ffx.VideoSettings // nil until the user chose
	audio *ffx.AudioSettings

	focus   int // 0 = the wizard's own control, else videoRow or audioRow
	panel   encoderPanel
	editing bool
}

func newEncodeRows(cfg Config) encodeRows {
	e := encodeRows{config: cfg}
	if cfg.Runner == nil {
		e.caps, e.capsReady = softwareCaps(), true
	}
	return e
}

// detect starts finding the usable encoders, if that is still to be done.
func (e *encodeRows) detect(owner any) tea.Cmd {
	if e.capsReady {
		return nil
	}
	ctx, cancel := context.WithCancel(e.config.baseCtx())
	e.capsCancel = cancel
	return detectCapsCmd(ctx, e.config.Runner, owner)
}

func (e *encodeRows) cancelDetect() {
	if e.capsCancel != nil {
		e.capsCancel()
		e.capsCancel = nil
	}
}

// gotCaps folds in a detection result meant for this wizard.
func (e *encodeRows) gotCaps(msg capsMsg, owner any) bool {
	if msg.owner != nil && msg.owner != owner {
		return false
	}
	e.caps, e.capsReady = msg.caps, true
	return true
}

// reset starts over for a new run of the wizard's last step.
func (e *encodeRows) reset(spec encodeSpec) {
	e.spec = spec
	e.video, e.audio = nil, nil
	e.focus, e.editing = 0, false
}

// hasHardware reports whether a GPU can encode the codec here.
func (c encoderCaps) hasHardware(codec ffx.VideoCodec, goos string) bool {
	list := c.encodersFor(codec, goos, false)
	return len(list) > 0 && list[0].Engine != ffx.EngineSoftware
}

// canTenBit reports whether detection allows 10-bit with an encoder; unknown
// encoders are left to ffmpeg.
func (c encoderCaps) canTenBit(name string) bool {
	st, ok := c[name]
	return !ok || st.tenBit
}

// adapt keeps the settings within what the encoder can do here: the bit depth,
// whether frames may stay on the GPU, and whether it takes a speed setting.
func (c encoderCaps) adapt(v ffx.VideoSettings) ffx.VideoSettings {
	st, ok := c[v.Encoder]
	if !ok {
		return v
	}
	if !st.tenBit {
		v.BitDepth = 8
	}
	v.NoGPUFrames = st.noGPUFrames
	v.SpeedDial = st.speedDial
	return v
}

// defaultCodec is HEVC wherever the output container takes it, except that
// quick SDR edits stay with H.264 when only the CPU could encode HEVC. A codec
// this ffmpeg cannot encode at all is never the default.
func defaultCodec(caps encoderCaps, goos, outputPath string, hdr, shrink bool) ffx.VideoCodec {
	ext := strings.ToLower(filepath.Ext(outputPath))
	switch {
	case ext == ".webm":
		if len(caps.encodersFor(ffx.CodecVP9, goos, false)) == 0 {
			return ffx.CodecVP8
		}
		return ffx.CodecVP9
	case !slices.Contains([]string{".mp4", ".mov", ".m4v", ".mkv", ".ts", ".m2ts"}, ext):
		return ffx.CodecH264
	case len(caps.encodersFor(ffx.CodecHEVC, goos, false)) == 0:
		return ffx.CodecH264
	case hdr || shrink || caps.hasHardware(ffx.CodecHEVC, goos):
		return ffx.CodecHEVC
	}
	return ffx.CodecH264
}

// chosenVideo is the video choice for an output path, as the row shows it.
func (e *encodeRows) chosenVideo(outPath string) ffx.VideoSettings {
	return e.caps.adapt(e.requestedVideo(outPath))
}

// requestedVideo is the choice before this machine's limits are applied, which
// is what the panel edits.
func (e *encodeRows) requestedVideo(outPath string) ffx.VideoSettings {
	if e.video != nil {
		return *e.video
	}
	hdr := e.spec.color.HDR()
	codec := defaultCodec(e.caps, runtime.GOOS, outPath, hdr, e.spec.shrink)
	v := ffx.DefaultVideoSettings(e.caps.bestEncoder(codec, runtime.GOOS, hdr))
	v.Level = e.spec.level
	return v
}

func (e *encodeRows) chosenAudio() ffx.AudioSettings {
	if e.audio != nil {
		return *e.audio
	}
	return e.spec.audioDefault
}

// option is what the generator gets for an output path.
func (e *encodeRows) option(outPath string) ffx.Reencode {
	r := ffx.Reencode{Color: e.spec.color, SourceChannels: e.spec.sourceChannels, TrackChannels: e.spec.trackChannels}
	if e.spec.video {
		v := e.chosenVideo(outPath)
		r.Video = &v
	}
	if a := e.chosenAudio(); e.spec.audio && a.Codec != audioCopy {
		r.Audio = &a
	}
	return r
}

func (e *encodeRows) rows() []int {
	var rows []int
	if e.spec.video {
		rows = append(rows, videoRow)
	}
	if e.spec.audio {
		rows = append(rows, audioRow)
	}
	return rows
}

// move shifts the cursor between the wizard's own control and the rows.
func (e *encodeRows) move(delta int) {
	stops := append([]int{0}, e.rows()...)
	i := max(slices.Index(stops, e.focus), 0)
	e.focus = stops[focusStep(i, len(stops), delta)]
}

// open shows the settings panel of one row.
func (e *encodeRows) open(row int, outPath string) {
	e.focus = row
	e.editing = true
	if row == audioRow {
		a := e.chosenAudio()
		if a.Codec != audioCopy {
			a.Codec = ffx.ResolveAudioCodec(a.Codec, outPath)
		}
		e.panel = newAudioPanel("Audio encoder · all tracks", a, e.spec.sourceChannels, e.spec.copyAudio)
		e.panel.limitAudio(e.caps)
		return
	}
	e.panel = newVideoPanel("Video encoder", e.caps, e.spec.color, e.requestedVideo(outPath))
	e.panel.noDecode = e.spec.noDecode
}

// key handles the keys that belong to the rows; false leaves the key to the
// wizard.
func (e *encodeRows) key(msg tea.KeyMsg, outPath string) bool {
	rows := e.rows()
	if len(rows) == 0 {
		return false
	}
	switch msg.String() {
	case "tab", "down":
		e.move(1)
	case "shift+tab", "up":
		e.move(-1)
	case "ctrl+e":
		if !e.capsReady {
			return true
		}
		e.open(rows[0], outPath)
	case "enter":
		if e.focus == 0 {
			return false
		}
		if !e.capsReady {
			return true
		}
		e.open(e.focus, outPath)
	default:
		return false
	}
	return true
}

// update drives the open settings panel.
func (e *encodeRows) update(msg tea.Msg) (panelResult, tea.Cmd) {
	result, cmd := e.panel.update(msg)
	switch result {
	case panelApplied:
		e.editing = false
		if e.panel.isVid {
			v := e.panel.video
			e.video = &v
		} else {
			a := e.panel.audio
			e.audio = &a
		}
	case panelCancelled:
		e.editing = false
	}
	return result, cmd
}

// typing reports whether the open panel has a text field focused.
func (e *encodeRows) typing() bool { return e.editing && e.panel.typing() }

func (e *encodeRows) audioText(outPath string) string {
	a := e.chosenAudio()
	if a.Codec == audioCopy {
		return audioSummary(a, e.spec.sourceChannels)
	}
	a.Codec = ffx.ResolveAudioCodec(a.Codec, outPath)
	if e.spec.sourceChannels == 0 && a.BitrateKbps == 0 && !ffx.AudioCodecLossless(a.Codec) {
		return audioCodecLabel(a.Codec) + " · bitrate by channel count"
	}
	return audioSummary(a, e.spec.sourceChannels)
}

func (e *encodeRows) rowView(row int, label, value string) string {
	if e.focus == row {
		return styleBold.Render("> "+label+value) + "\n"
	}
	return "  " + label + value + "\n"
}

// view renders the rows; empty when the run re-encodes nothing.
func (e *encodeRows) view(outPath string) string {
	var sb strings.Builder
	if e.spec.video {
		value := "checking encoders…"
		if e.capsReady {
			value = videoSummary(e.chosenVideo(outPath))
		}
		sb.WriteString(e.rowView(videoRow, "Video:  ", value))
	}
	if e.spec.audio {
		sb.WriteString(e.rowView(audioRow, "Audio:  ", e.audioText(outPath)))
	}
	return sb.String()
}

// audioNote says so when the output container overrides the user's codec.
func (e *encodeRows) audioNote(outPath string) string {
	if !e.spec.audio || e.audio == nil || e.audio.Codec == audioCopy {
		return ""
	}
	got := ffx.ResolveAudioCodec(e.audio.Codec, outPath)
	if got == e.audio.Codec {
		return ""
	}
	return "\n" + styleWarn.Render(filepath.Ext(outPath)+" cannot hold "+audioCodecLabel(e.audio.Codec)+
		"; it will be encoded as "+audioCodecLabel(got)+".")
}

// notes are the warnings belonging to the video and audio choices.
func (e *encodeRows) notes(outPath string) string {
	return e.videoNotes(outPath) + e.audioNote(outPath)
}

func (e *encodeRows) videoNotes(outPath string) string {
	if !e.spec.video || !e.capsReady {
		if e.spec.hdrNote != "" {
			return "\n" + styleWarn.Render(e.spec.hdrNote)
		}
		return ""
	}
	v := e.chosenVideo(outPath)
	notes := ""
	effective := ffx.ResolveVideoForContainer(v, outPath)
	if effective.Encoder != v.Encoder {
		notes += "\n" + styleWarn.Render(filepath.Ext(outPath)+" cannot hold "+v.Info().Codec.Label()+
			"; it will be encoded as "+effective.Info().Codec.Label()+".")
	}
	if e.spec.hdrNote != "" {
		note := crushNoteFor(e.spec.color.Transfer, e.spec.color.PixFmt)
		if effective.TenBit(e.spec.color) {
			note = preserveNoteWithCodec(e.spec.hdrNote, effective)
		}
		notes += "\n" + styleWarn.Render(note)
	}
	if reason := e.caps.hardwareProblem(v.Info().Codec, runtime.GOOS); reason != "" {
		notes += "\n" + hardwareNote(reason)
	}
	return notes
}

// hint is the key help for the rows.
func (e *encodeRows) hint() string {
	switch {
	case len(e.rows()) == 0:
		return ""
	case e.spec.video && e.spec.audio:
		return "Tab to select video/audio, Enter to change • "
	case e.spec.audio:
		return "Tab to select audio, Enter to change • "
	}
	return "Tab to select video, Enter to change • "
}

// The two methods below are the whole plumbing of a wizard whose last step is
// a path input followed by these rows: the wizard's step is "output", and
// "encoder" while the panel is open.

// outputKey handles a key on the output step; false leaves it to the wizard.
func (e *encodeRows) outputKey(msg tea.KeyMsg, step *string, out *textinput.Model, outPath string) (bool, tea.Cmd) {
	if !e.key(msg, outPath) {
		return false, nil
	}
	if e.editing {
		*step = "encoder"
	}
	return true, e.syncFocus(*step, out)
}

// panelInput drives the panel while the step is "encoder".
func (e *encodeRows) panelInput(msg tea.Msg, step *string, out *textinput.Model, guard *overwriteGuard) (panelResult, tea.Cmd) {
	result, cmd := e.update(msg)
	if result == panelOpen {
		return result, cmd
	}
	*step = "output"
	if result == panelApplied && guard != nil {
		guard.armedFor = ""
	}
	return result, tea.Batch(cmd, e.syncFocus(*step, out))
}

// syncFocus gives the path input the cursor only while no row has it.
func (e *encodeRows) syncFocus(step string, out *textinput.Model) tea.Cmd {
	if out == nil {
		return nil
	}
	if step == "output" && e.focus == 0 {
		out.Focus()
		return textinput.Blink
	}
	out.Blur()
	return nil
}

// outputStep renders the output step of such a wizard.
func (e *encodeRows) outputStep(out textinput.Model, outPath, errLine, warnLine, extra string) string {
	rows := e.view(outPath)
	if rows != "" {
		rows = "\n\n" + strings.TrimSuffix(rows, "\n")
	}
	return "Output file:\n\n" + out.View() + rows + errLine + warnLine + e.notes(outPath) + extra +
		"\n\nEnter to run • Ctrl+B background • " + e.hint() + "Esc to go back • q to quit"
}
