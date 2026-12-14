package ffmpeg

import "strings"

func CodecOptions(trackType TrackType) []string {
	switch trackType {
	case TrackVideo:
		return []string{
			"libx264 (H.264)",
			"libx265 (H.265/HEVC)",
			"libvpx-vp9 (VP9)",
			"libaom-av1 (AV1)",
			"libvpx (VP8)",
		}
	case TrackAudio:
		return []string{
			"aac",
			"eac3",
			"libmp3lame (MP3)",
			"libopus (Opus)",
			"flac (FLAC)",
			"libvorbis (Vorbis)",
		}
	case TrackSubtitle:
		return []string{
			"srt (SubRip)",
			"ass (ASS)",
			"mov_text (MP4)",
		}
	default:
		return nil
	}
}

// AudioCodecFor maps a user-facing audio format to an ffmpeg encoder name.
// mp3 and wav are containers/formats, not encoders: mp3 encodes via
// libmp3lame and wav via signed 16-bit PCM. flac and others use the native
// encoder of the same name (the external libflac encoder was removed from
// ffmpeg long ago).
func AudioCodecFor(format string) string {
	switch format {
	case "mp3":
		return "libmp3lame"
	case "wav":
		return "pcm_s16le"
	default:
		return format
	}
}

// WavCodecForDepth picks the WAV PCM encoder matching the source audio
// so a >16-bit source is not silently truncated to 16-bit on
// extraction. The decision keys on bits_per_raw_sample alone: lossy
// decoders (aac/mp3/…) all report a float sample_fmt (fltp) with zero
// raw bits, so keying on sample_fmt would turn nearly every extraction
// into 32-bit float. Only a genuine >=32-bit float source (raw bits
// set AND float format) keeps its format; everything else without a
// reported depth falls back to the historical pcm_s16le.
func WavCodecForDepth(bitsPerRawSample int, sampleFmt string) string {
	switch {
	case sampleFmt == "flt":
		// Packed float: only float PCM sources report it (lossy
		// decoders report the planar "fltp" even with no raw depth,
		// and some ffmpeg versions omit bits_per_raw_sample for
		// float decoding, so the format name is the reliable signal).
		return "pcm_f32le"
	case sampleFmt == "dbl":
		return "pcm_f64le"
	case bitsPerRawSample >= 32 && strings.Contains(sampleFmt, "flt"):
		return "pcm_f32le"
	case bitsPerRawSample >= 32:
		return "pcm_s32le"
	case bitsPerRawSample > 16:
		return "pcm_s24le"
	}
	return "pcm_s16le"
}
