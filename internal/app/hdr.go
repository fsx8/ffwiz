package app

import (
	"context"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	ffx "github.com/fsx8/ffwiz/internal/ffmpeg"
	ffprobe "github.com/fsx8/ffwiz/internal/ffprobe"
)

type hdrProbeMsg struct {
	note             string
	props            ffx.ColorProps   // generator input for the HDR-preserving branch
	w, h             int              // displayed frame size (after autorotation)
	layout           ffx.StreamLayout // probed stream layout for the explicit mapping
	dur              float64          // container duration in seconds; 0 = unknown
	hasVideo         bool
	hasAudio         bool
	audioStreams     int
	audioBitrateKbps int // summed probed audio bitrates in kb/s; 0 = unknown
	// owner+seq bind the result to the probe that started it: a result
	// from a superseded begin (same wizard) or from a popped wizard
	// landing on another wizard's screen (Bubble Tea delivers to the
	// top of stack) must not be applied to the wrong file. Zero values
	// (synthetic test messages) carry no identity and pass accept.
	owner *hdrWarner
	seq   int
}

// hdrWarner carries the async color-format probe shared by the wizards
// that re-encode video (compress, resize, transform). The probe both
// informs the user (a note describing what happens to HDR) and feeds the
// generators' HDR-preserving 10-bit branch plus their explicit stream
// mapping; an unreadable file simply produces neither.
type hdrWarner struct {
	note             string
	props            ffx.ColorProps
	layout           ffx.StreamLayout
	dispW            int // displayed frame width (after autorotation); 0 = unknown
	dispH            int
	dur              float64
	hasVideo         bool
	hasAudio         bool
	audioStreams     int
	audioBitrateKbps int
	cancel           context.CancelFunc // aborts the in-flight probe (set by begin)
	baseCtx          context.Context    // parent context for shutdown cancellation
	seq              int                // increments per begin; results carry it (see hdrProbeMsg)
}

// begin starts the off-UI-thread probe; it never fails the wizard — an
// unreadable file simply produces no note. noteFor decides which note the
// wizard shows (preserve vs crush, depending on what its command does to
// HDR). The context is created before the command is returned and kept in
// cancel, so quitting the wizard aborts the probe instead of letting it
// run to completion.
func (h *hdrWarner) begin(prober ffprobe.Prober, path string, noteFor func(ffprobe.Stream) string) tea.Cmd {
	h.cancelProbe() // never leave a superseded probe running behind this one
	h.note = ""
	h.props = ffx.ColorProps{}
	h.layout = ffx.StreamLayout{}
	h.dispW, h.dispH = 0, 0
	h.dur = 0
	h.hasVideo, h.hasAudio = false, false
	h.audioStreams, h.audioBitrateKbps = 0, 0
	h.seq++
	seq := h.seq
	parent := h.baseCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, probeTimeout)
	h.cancel = cancel
	return func() tea.Msg {
		defer cancel()
		if prober == nil {
			return hdrProbeMsg{owner: h, seq: seq}
		}
		res, err := prober.Probe(ctx, path)
		if err != nil || res == nil {
			return hdrProbeMsg{owner: h, seq: seq}
		}
		dur, _ := res.Duration()
		audios := res.StreamsOfType("audio")
		bitrates := make([]string, len(audios))
		for i, a := range audios {
			bitrates[i] = a.BitRate
		}
		audioKbps := ffx.EstimateAudioBitrateKbps(bitrates)
		msg := hdrProbeMsg{
			layout:           streamLayout(res),
			dur:              dur,
			hasVideo:         res.HasVideo(),
			hasAudio:         len(audios) > 0,
			audioStreams:     len(audios),
			audioBitrateKbps: audioKbps,
			owner:            h,
			seq:              seq,
		}
		if s := res.FirstVideo(); s != nil {
			msg.w, msg.h = s.DisplayDims()
			msg.note = noteFor(*s)
			msg.props = colorProps(*s)
		}
		return msg
	}
}

// accept reports whether msg belongs to this warner's latest begin —
// the identity guard that keeps a stale result (superseded probe, or a
// popped wizard's late message landing on a different wizard now on top
// of the stack) from being applied to the wrong file. Real results
// always carry their owner (set in begin); identity-less zero messages
// (only tests construct those) are accepted.
func (h *hdrWarner) accept(msg hdrProbeMsg) bool {
	if msg.owner == nil {
		return true
	}
	if msg.owner != h {
		return false
	}
	return msg.seq == h.seq
}

// cancelProbe aborts an in-flight probe, if one is running.
func (h *hdrWarner) cancelProbe() {
	if h.cancel != nil {
		h.cancel()
		h.cancel = nil
	}
}

// apply folds a probe result in and reports whether a note was found.
func (h *hdrWarner) apply(msg hdrProbeMsg) bool {
	h.note = msg.note
	h.props = msg.props
	h.layout = msg.layout
	h.dispW = msg.w
	h.dispH = msg.h
	h.dur = msg.dur
	h.hasVideo = msg.hasVideo
	h.hasAudio = msg.hasAudio
	h.audioStreams = msg.audioStreams
	h.audioBitrateKbps = msg.audioBitrateKbps
	return h.note != ""
}

// streamLayout converts a probe result into the generators' explicit
// stream mapping: the first playable video stream plus every audio and
// subtitle codec in stream order. A file without playable video reports
// VideoIndex -1 (map nothing).
func streamLayout(res *ffprobe.ProbeResult) ffx.StreamLayout {
	l := ffx.StreamLayout{VideoIndex: -1, Known: true}
	if v := res.FirstVideo(); v != nil {
		l.VideoIndex = v.Index
	}
	for _, s := range res.StreamsOfType("audio") {
		l.AudioCodecs = append(l.AudioCodecs, s.CodecName)
		l.AudioLayouts = append(l.AudioLayouts, s.ChannelLayout)
		l.AudioChannels = append(l.AudioChannels, s.Channels)
	}
	for _, s := range res.StreamsOfType("subtitle") {
		l.SubtitleCodecs = append(l.SubtitleCodecs, s.CodecName)
	}
	return l
}

// widestAudio is the most channels any audio track has; 0 = unknown.
func widestAudio(l ffx.StreamLayout) int {
	n := 0
	for _, c := range l.AudioChannels {
		n = max(n, c)
	}
	return n
}

// colorProps converts a probed video stream into the generator input for
// the HDR-preserving branch. Mastering-display values are forwarded in the
// scaled integer spelling x265 expects (coordinates 0.00002, luminance
// 0.0001 cd/m²); files without side data simply carry no metadata.
func colorProps(s ffprobe.Stream) ffx.ColorProps {
	c := ffx.ColorProps{
		Primaries: s.ColorPrimaries,
		Transfer:  s.ColorTransfer,
		Space:     s.ColorSpace,
		PixFmt:    s.PixFmt,
	}
	if md, ok := s.MasteringDisplay(); ok {
		c.Master = &ffx.MasterDisplayMeta{
			RedX:   md.RedX.Scaled(50000),
			RedY:   md.RedY.Scaled(50000),
			GreenX: md.GreenX.Scaled(50000),
			GreenY: md.GreenY.Scaled(50000),
			BlueX:  md.BlueX.Scaled(50000),
			BlueY:  md.BlueY.Scaled(50000),
			WhiteX: md.WhiteX.Scaled(50000),
			WhiteY: md.WhiteY.Scaled(50000),
			MinLum: md.MinLuminance.Scaled(10000),
			MaxLum: md.MaxLuminance.Scaled(10000),
		}
	}
	if cl, ok := s.ContentLight(); ok {
		c.Light = &ffx.ContentLightMeta{
			MaxCLL:  cl.MaxContent.Scaled(1),
			MaxFALL: cl.MaxAverage.Scaled(1),
		}
	}
	return c
}

// describeColor renders the "HDR10 10-bit yuv420p10le" style description
// shared by the note variants; empty for plain 8-bit SDR input.
func describeColor(transfer, pixFmt string) string {
	hdr := ""
	switch transfer {
	case "smpte2084":
		hdr = "HDR10"
	case "arib-std-b67":
		hdr = "HLG"
	}
	depth := ffx.PixDepth(pixFmt)

	var what []string
	if hdr != "" {
		what = append(what, hdr)
	}
	if depth > 8 {
		what = append(what, strconv.Itoa(depth)+"-bit "+pixFmt)
	}
	if len(what) == 0 {
		return ""
	}
	return strings.Join(what, " ")
}

// crushNoteFor renders the core of the washed-out warning for HDR / >8-bit
// sources that still get crushed to 8-bit SDR; empty for plain 8-bit SDR.
func crushNoteFor(transfer, pixFmt string) string {
	what := describeColor(transfer, pixFmt)
	if what == "" {
		return ""
	}
	return "Note: source is " + what +
		". The output will be re-encoded to 8-bit SDR (yuv420p) without tone mapping and may look washed out."
}

// hdrNoteFor renders the user-facing crushing warning; empty for plain
// 8-bit SDR input. Used where the command really does crush (Modify
// Tracks conversions to an 8-bit codec).
func hdrNoteFor(s ffprobe.Stream) string {
	note := crushNoteFor(s.ColorTransfer, s.PixFmt)
	if note == "" {
		return ""
	}
	switch s.ColorTransfer {
	case "smpte2084", "arib-std-b67":
		note += " Use Modify Tracks with a stream copy to keep HDR intact."
	}
	return note
}

// preserveNoteFor renders the informational note for the features that
// preserve HDR (compress/resize/transform/speed/reverse, and a libx265
// conversion in Modify Tracks): they re-encode in 10-bit HEVC with the
// source's signaling kept, so the old crushing warning would describe the
// wrong behavior.
func preserveNoteFor(transfer, pixFmt string) string {
	what := describeColor(transfer, pixFmt)
	if what == "" {
		return ""
	}
	note := "Note: source is " + what
	switch transfer {
	case "smpte2084", "arib-std-b67":
		return note + ". It will be re-encoded in 10-bit HEVC with HDR metadata preserved (no tone mapping applied)."
	default:
		return note + ". It will be re-encoded in 10-bit HEVC, preserving the extra bit depth."
	}
}

// hdrPreserveNoteFor is preserveNoteFor in stream form; it doubles as the
// note builder the hdrWarner probes use. For an HDR-transfer source
// whose mastering-display side data the probe did not surface, the
// note says so instead of claiming metadata is preserved when there
// was none to forward (the color signaling itself is still kept).
func hdrPreserveNoteFor(s ffprobe.Stream) string {
	note := preserveNoteFor(s.ColorTransfer, s.PixFmt)
	if note == "" {
		return ""
	}
	if s.ColorTransfer == "smpte2084" || s.ColorTransfer == "arib-std-b67" {
		if _, ok := s.MasteringDisplay(); !ok {
			return "Note: source is " + describeColor(s.ColorTransfer, s.PixFmt) +
				". It will be re-encoded in 10-bit HEVC with HDR signaling preserved, but no mastering-display metadata was found to forward."
		}
	}
	return note
}

// preserveNoteWithCodec names the codec a 10-bit preserving note is about.
// x265 is handed the mastering-display values explicitly and hevc_vaapi
// carries them over from the decoded frames; other encoders are not verified
// to, so they promise no more than the color signaling.
func preserveNoteWithCodec(note string, v ffx.VideoSettings) string {
	if c := v.Info().Codec; c != ffx.CodecHEVC {
		note = strings.ReplaceAll(note, "10-bit HEVC", "10-bit "+c.Label())
	}
	if v.Encoder != "libx265" && v.Encoder != "hevc_vaapi" {
		note = strings.ReplaceAll(note, "HDR metadata preserved", "HDR color signaling preserved")
	}
	return note
}
