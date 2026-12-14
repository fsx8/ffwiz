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
	SubtitleCodecs []string // subtitle codec names in stream order
}

// empty reports whether the layout carries no probe information; only the
// zero value qualifies. A probed video-only file yields {0, nil, nil} too,
// which is indistinguishable from the zero value — and behaves identically,
// because the default selection maps that same single video stream.
func (l StreamLayout) empty() bool {
	return l.VideoIndex == 0 && len(l.AudioCodecs) == 0 && len(l.SubtitleCodecs) == 0
}

// appendPreservedStreams maps the probed video stream and every audio and
// container-compatible subtitle stream, with per-stream codecs resolved
// through NormalizeCodecForContainer. An empty layout appends nothing.
//
// When this builder fires it owns the whole audio section; the caller must
// not add its historical blanket "-c:a copy" on top (the no-codec-info
// fallback below already carries the equivalent policy).
func appendPreservedStreams(args []string, outputPath string, l StreamLayout) []string {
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
			c := NormalizeCodecForContainer(TrackAudio, "copy", codec, outputPath)
			if c == "" {
				c = "copy"
			}
			args = append(args, fmt.Sprintf("-c:a:%d", i), c)
		}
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
