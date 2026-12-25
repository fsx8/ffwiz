package ffmpeg

import (
	"fmt"
	"strconv"
	"strings"
)

// AudioSettings is one complete, user-tunable audio encode choice.
type AudioSettings struct {
	Codec       string   // ffmpeg encoder name
	BitrateKbps int      // 0 = a default fitting the channel count
	Channels    int      // 0 = keep the source layout
	ExtraArgs   []string // appended to the output options as typed
}

// AudioCodecLossless reports whether a codec takes no target bitrate.
func AudioCodecLossless(codec string) bool {
	return codec == "flac" || strings.HasPrefix(codec, "pcm_")
}

// MaxChannels is the most channels an audio encoder accepts.
func MaxChannels(codec string) int {
	if strings.HasPrefix(codec, "pcm_") {
		return 64 // no codec limit; ffmpeg's own ceiling
	}
	switch codec {
	case "libmp3lame":
		return 2
	case "ac3", "eac3":
		return 6
	}
	return 8
}

// maxKbpsPerChannel is the highest bitrate per channel an audio encoder
// starts with; 0 where it lowers an excessive one by itself.
func maxKbpsPerChannel(codec string) int {
	switch codec {
	case "libopus":
		return 256
	case "libvorbis":
		return 240
	}
	return 0
}

// OutputChannels resolves the channel count an encode will produce; 0 when
// the source count is unknown and no downmix was asked for.
func (s AudioSettings) OutputChannels(source int) int {
	n := source
	if s.Channels > 0 && (source == 0 || s.Channels < source) {
		n = s.Channels
	}
	if limit := MaxChannels(s.Codec); n > limit {
		n = limit
	}
	return n
}

// EffectiveBitrateKbps is the bitrate an encode of a source with that many
// channels targets; 0 for lossless codecs. A chosen bitrate is held to what
// the encoder accepts for the channels written; while those are unknown (Batch
// before its per-file probes) it stands as chosen.
func (s AudioSettings) EffectiveBitrateKbps(sourceChannels int) int {
	if AudioCodecLossless(s.Codec) {
		return 0
	}
	n := s.OutputChannels(sourceChannels)
	if s.BitrateKbps > 0 {
		if limit := maxKbpsPerChannel(s.Codec) * n; limit > 0 {
			return min(s.BitrateKbps, limit)
		}
		return s.BitrateKbps
	}
	// mono, stereo, up to 5.1, more
	var table [4]int
	switch s.Codec {
	case "libopus":
		table = [4]int{64, 160, 320, 448}
	case "ac3", "eac3":
		table = [4]int{96, 192, 640, 640}
	case "libmp3lame":
		table = [4]int{128, 192, 192, 192}
	default:
		table = [4]int{96, 192, 384, 512}
	}
	switch {
	case n == 1:
		return table[0]
	case n == 0 || n == 2:
		return table[1]
	case n <= 6:
		return table[2]
	}
	return table[3]
}

// commandBitrateKbps is the bitrate a command asks for. A track whose channel
// count is unknown (its probe failed) may be mono, so it gets that limit.
func (s AudioSettings) commandBitrateKbps(sourceChannels int) int {
	br := s.EffectiveBitrateKbps(sourceChannels)
	if limit := maxKbpsPerChannel(s.Codec); limit > 0 && s.OutputChannels(sourceChannels) == 0 {
		return min(br, limit)
	}
	return br
}

// audioArgs renders the output options of one audio encode. index is the
// output audio stream index; codec is the container-resolved encoder.
func audioArgs(s AudioSettings, codec string, index, sourceChannels int, sourceLayout string) []string {
	s.Codec = codec
	spec := fmt.Sprintf(":a:%d", index)
	args := []string{"-c" + spec, codec}
	if br := s.commandBitrateKbps(sourceChannels); br > 0 {
		args = append(args, "-b"+spec, strconv.Itoa(br)+"k")
	}
	out := s.OutputChannels(sourceChannels)
	switch {
	case out > 0 && out != sourceChannels:
		args = append(args, "-ac"+spec, strconv.Itoa(out))
	case sourceLayout == "5.1(side)" && (codec == "libopus" || codec == "aac"):
		// libopus rejects 5.1(side), and AAC can only signal it through a
		// PCE that many players mishandle; relabel to plain 5.1.
		args = append(args, "-filter"+spec, "aformat=channel_layouts=5.1")
	}
	return args
}
