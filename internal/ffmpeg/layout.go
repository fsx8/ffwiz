package ffmpeg

import (
	"fmt"
	"path/filepath"
	"strings"
)

// StreamLayout describes the probed stream layout of the main input so
// the simple re-encode generators can map streams explicitly instead of
// relying on ffmpeg's "best of each type" selection. The zero value
// means "no probe info" and keeps the historical implicit selection.
type StreamLayout struct {
	VideoIndex     int      // first playable video stream index; <0 = unknown
	AudioCodecs    []string // audio codec names in stream order
	AudioLayouts   []string // channel layouts parallel to AudioCodecs ("" = unknown)
	AudioChannels  []int    // channel counts parallel to AudioCodecs (0 = unknown)
	SubtitleCodecs []string // subtitle codec names in stream order
	// Known marks a layout that came from an actual probe — including
	// a video-only file ({0, nil, nil}), which the zero value would
	// otherwise be indistinguishable from. Probed layouts map
	// explicitly (attachments included); unprobed ones keep ffmpeg's
	// implicit selection. Hand-built layouts with any stream info set
	// also count as known via the field checks in empty().
	Known bool
}

// empty reports whether the layout carries no probe information. The
// zero value qualifies; a probed layout (Known) never does, so a
// video-only probed file still gets its explicit maps (attachments
// included) instead of silently falling back to auto-selection.
func (l StreamLayout) empty() bool {
	return !l.Known && l.VideoIndex == 0 && len(l.AudioCodecs) == 0 && len(l.SubtitleCodecs) == 0
}

// appendPreservedStreams maps the probed video stream and every audio and
// container-compatible subtitle stream, with per-stream codecs resolved
// through NormalizeCodecForContainer. An empty layout appends nothing.
//
// When this builder fires it owns the whole audio section; the caller must
// not add its historical blanket "-c:a copy" on top (the no-codec-info
// fallback below already carries the equivalent policy).
func appendPreservedStreams(args []string, outputPath string, l StreamLayout) []string {
	return appendStreams(args, outputPath, l, nil)
}

// appendStreams is appendPreservedStreams with an optional audio conversion
// applied to every audio stream; nil keeps the preserving policy.
func appendStreams(args []string, outputPath string, l StreamLayout, audio *AudioSettings) []string {
	if l.empty() {
		return args
	}
	if l.VideoIndex >= 0 {
		args = append(args, "-map", fmt.Sprintf("0:%d", l.VideoIndex))
	}
	// Every audio stream is mapped so a multi-language file keeps all its
	// tracks (the default selection would keep only the "best" one). With
	// codec info each stream resolves through NormalizeCodecForContainer;
	// without it the batch preset's policy applies: copied audio where the
	// container allows it, AAC at 192k for the MP4 family otherwise.
	args = append(args, "-map", "0:a?")
	if len(l.AudioCodecs) > 0 {
		for i, codec := range l.AudioCodecs {
			if audio != nil {
				c := NormalizeCodecForContainer(TrackAudio, audio.Codec, codec, outputPath)
				channels, layout := 0, ""
				if i < len(l.AudioChannels) {
					channels = l.AudioChannels[i]
				}
				if i < len(l.AudioLayouts) {
					layout = l.AudioLayouts[i]
				}
				args = append(args, audioArgs(*audio, c, i, channels, layout)...)
				continue
			}
			c := NormalizeCodecForContainer(TrackAudio, "copy", codec, outputPath)
			if c == "" {
				c = "copy"
			}
			args = append(args, fmt.Sprintf("-c:a:%d", i), c)
			// libopus rejects the 5.1(side) channel layout ("Invalid
			// channel layout 5.1(side)"); relabel just that stream to
			// plain 5.1 (side positions map to rear) without touching
			// any other stream's layout.
			if c == "libopus" && i < len(l.AudioLayouts) && l.AudioLayouts[i] == "5.1(side)" {
				args = append(args, fmt.Sprintf("-filter:a:%d", i), "aformat=channel_layouts=5.1")
			}
		}
	} else if audio != nil {
		a := *audio
		a.ExtraArgs = nil // the caller appends them
		args = append(args, blanketAudioArgs(a, outputPath, 0)...)
	} else if isMP4VideoExt(strings.ToLower(filepath.Ext(outputPath))) {
		args = append(args, "-c:a", "aac", "-b:a", "192k")
	} else {
		args = append(args, "-c:a", "copy")
	}
	// Subtitles only when probed: each stream is mapped and coded when the
	// container can carry it (mov_text for MP4, copy for Matroska) and
	// dropped silently otherwise. Without probe info nothing is appended —
	// the historical behavior lets ffmpeg auto-select one when muxable.
	for i, codec := range l.SubtitleCodecs {
		c := NormalizeCodecForContainer(TrackSubtitle, "copy", codec, outputPath)
		if c == "" {
			continue
		}
		args = append(args, "-map", fmt.Sprintf("0:s:%d", i), fmt.Sprintf("-c:s:%d", i), c)
	}
	// Matroska attachments (embedded fonts for styled subtitles, cover
	// art) ride along as stream copies; other containers cannot carry
	// attachments and keep dropping them. Data streams are never mapped
	// by this layout, so they are excluded everywhere by construction.
	if strings.EqualFold(filepath.Ext(outputPath), ".mkv") {
		args = append(args, "-map", "0:t?", "-c:t", "copy")
	}
	return args
}
