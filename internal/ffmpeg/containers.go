package ffmpeg

import (
	"path/filepath"
	"strings"
)

var (
	webmVideoCodecs = map[string]bool{"vp8": true, "vp9": true, "av1": true, "libvpx": true, "libvpx-vp9": true, "libaom-av1": true, "libsvtav1": true, "av1_nvenc": true}
	webmAudioCodecs = map[string]bool{"vorbis": true, "libvorbis": true, "opus": true, "libopus": true}
	mp4FamilyVideo  = map[string]bool{
		"copy": true, "libx264": true, "libx265": true, "libvpx-vp9": true, "libaom-av1": true, "libsvtav1": true,
		"h264_vaapi": true, "hevc_vaapi": true, "h264_qsv": true, "hevc_qsv": true,
		"h264_nvenc": true, "hevc_nvenc": true, "av1_nvenc": true, "h264_videotoolbox": true, "hevc_videotoolbox": true,
	}

	// mp4AudioCopyCodecs is the ALLOWLIST of audio codecs the MP4-family
	// muxers carry as a stream copy. Anything outside it — kept or
	// explicitly chosen — becomes an AAC re-encode instead of failing at
	// the muxing stage (or producing a file most players cannot decode):
	//   - opus has no standard MP4 mapping in ffmpeg <= 5,
	//   - vorbis is muxed under a non-standard "mp4a" tag that most
	//     players cannot decode (verified on ffmpeg 6.1/8.0),
	//   - flac is rejected outright by the ffmpeg <= 5.x muxer ("flac in
	//     MP4 support is experimental"); newer builds mux it, but player
	//     support is still poor,
	//   - DTS/TrueHD/most PCM flavors are not supported by the muxer.
	// An allowlist (rather than a denylist) also covers the long tail of
	// legacy codecs (adpcm_*, pcm_u8, amr variants, …) that a denylist
	// would silently pass through to a muxer rejection.
	mp4AudioCopyCodecs = map[string]bool{
		"aac": true, "mp3": true, "mp2": true, "ac3": true, "eac3": true, "alac": true,
	}

	// movExtraAudioCopyCodecs lists codecs the QuickTime (.mov) muxer
	// carries beyond the MP4 allowlist: PCM in its common flavors muxes
	// into MOV fine (the MP4 muxer rejects it), so a .mov target keeps
	// PCM sources instead of pointlessly re-encoding them to AAC. FLAC
	// stays excluded: MODE_MOV rejects it outright (see the normalize
	// comment below).
	movExtraAudioCopyCodecs = map[string]bool{
		"pcm_s16le": true, "pcm_s24le": true, "pcm_s32le": true, "pcm_f32le": true,
		"pcm_s16be": true, "pcm_s24be": true, "pcm_s32be": true, "pcm_f64le": true,
	}

	// mp4VideoCopyCodecs is the ALLOWLIST of video codecs the MP4 muxer
	// carries as a stream copy; anything else (VP8 has no MP4 tag at all,
	// FLV/Theora/VP6/WMV are legacy rejects, ProRes/QTRLE have no MP4
	// mapping) becomes an H.264 re-encode. VP9 is included deliberately:
	// it required -strict experimental on ffmpeg <= 5.x, but modern
	// versions mux it fine. The list was verified against the mov/mp4
	// muxers (mpeg1/2video, dnxhd and png video all mux into MP4).
	mp4VideoCopyCodecs = map[string]bool{
		"h264": true, "hevc": true, "mpeg4": true, "mpeg2video": true,
		"mpeg1video": true, "mjpeg": true, "vp9": true, "av1": true,
		"dnxhd": true, "png": true,
	}

	// movVideoCopyCodecs extends the MP4 allowlist with the QuickTime-
	// native codecs (.mov only): ProRes and QTRLE mux into MOV but have
	// no MP4 mapping, so a .mov target keeps them as copies instead of
	// re-encoding professional intermediates to 8-bit H.264.
	movVideoCopyCodecs = map[string]bool{
		"h264": true, "hevc": true, "mpeg4": true, "mpeg2video": true,
		"mpeg1video": true, "mjpeg": true, "vp9": true, "av1": true,
		"dnxhd": true, "png": true, "prores": true, "qtrle": true,
		"rawvideo": true,
	}

	hevcNames = map[string]bool{"hevc": true, "hvc1": true, "hev1": true}
)

// isMP4VideoExt reports whether the output extension can carry video and
// belongs to the MP4 family (relevant for the hvc1 compatibility tag).
func isMP4VideoExt(ext string) bool {
	switch ext {
	case ".mp4", ".mov", ".m4v":
		return true
	}
	return false
}

// IsBitmapSubtitleCodec reports whether a source subtitle codec is bitmap
// based (PGS/DVB/DVD subtitles). Bitmap subtitles cannot be re-encoded as
// text — ffmpeg only converts text to text or bitmap to bitmap — so a
// stream copy into a text-only target such as the MP4 family must drop
// them explicitly instead of building a command that dies at the mov_text
// encoder.
func IsBitmapSubtitleCodec(codec string) bool {
	switch codec {
	case "hdmv_pgs_subtitle", "dvb_sub", "dvd_subtitle", "xsub":
		return true
	}
	return strings.Contains(codec, "pgs") ||
		strings.Contains(codec, "dvd_subtitle") ||
		strings.Contains(codec, "dvb_sub")
}

// audioFamily folds a resolved audio codec onto the family name the
// muxability tables key on: "copy" means the source codec is kept, and
// the lib* encoder names encode their plain family codecs (libvorbis
// encodes Vorbis, libopus encodes Opus).
func audioFamily(codec, sourceCodec string) string {
	switch codec {
	case "copy":
		return sourceCodec
	case "libvorbis":
		return "vorbis"
	case "libopus":
		return "opus"
	case "libmp3lame":
		return "mp3"
	}
	return codec
}

// NormalizeCodecForContainer adjusts a resolved codec choice ("copy" when
// keeping) so that the combination with the output container is accepted by
// ffmpeg's muxers. The interactive convert wizard picks codecs before the
// output name is known, so this runs at command build time; the on-screen
// command preview always shows the final, normalized command.
//
// An empty return value means the stream cannot be muxed into the container
// at all (e.g. subtitles into webm) and must be dropped.
//
// Unknown extensions (including .avi, which has very limited stream support)
// are left untouched.
func NormalizeCodecForContainer(trackType TrackType, codec, sourceCodec, outputPath string) string {
	ext := strings.ToLower(filepath.Ext(outputPath))

	switch ext {
	case ".mp4", ".mov", ".m4a", ".m4v":
		switch trackType {
		case TrackVideo:
			if codec == "copy" {
				allowed := mp4VideoCopyCodecs
				if ext == ".mov" {
					allowed = movVideoCopyCodecs
				}
				if !allowed[sourceCodec] {
					return "libx264"
				}
				return "copy"
			}
			if mp4FamilyVideo[codec] {
				return codec
			}
			return "libx264"
		case TrackAudio:
			// Kept and chosen audio are classified by the same allowlist
			// (see mp4AudioCopyCodecs), so a muxing-incompatible codec
			// becomes an AAC re-encode no matter whether it was kept or
			// explicitly picked. This also covers .mov: the QuickTime
			// muxer runs as MODE_MOV while .mp4/.m4a/.m4v use MODE_MP4,
			// and MODE_MOV rejects FLAC/Opus/TrueHD outright ("flac only
			// supported in MP4") — those map to AAC for kept and chosen
			// codecs alike, while PCM (which MOV muxes natively) is kept.
			fam := audioFamily(codec, sourceCodec)
			if mp4AudioCopyCodecs[fam] || (ext == ".mov" && movExtraAudioCopyCodecs[fam]) {
				return codec
			}
			return "aac"
		case TrackSubtitle:
			// MP4-family containers only carry text subtitles, and a bitmap
			// source cannot be converted to text — drop it (as with webm)
			// instead of building a command that dies in the mov_text
			// encoder.
			if IsBitmapSubtitleCodec(sourceCodec) {
				return ""
			}
			if codec == "copy" && sourceCodec == "mov_text" {
				return "copy"
			}
			return "mov_text"
		}
	case ".mkv":
		if trackType == TrackSubtitle {
			// Matroska carries bitmap subtitles fine, so a copy is kept;
			// a text target, however, cannot be reached from a bitmap
			// source and must be dropped.
			if IsBitmapSubtitleCodec(sourceCodec) && codec != "copy" {
				return ""
			}
			// Matroska does not accept mov_text; convert it to srt.
			if codec == "mov_text" || (codec == "copy" && sourceCodec == "mov_text") {
				return "srt"
			}
		}
		return codec
	case ".webm":
		switch trackType {
		case TrackVideo:
			if codec == "copy" {
				if webmVideoCodecs[sourceCodec] {
					return "copy"
				}
				return "libvpx-vp9"
			}
			if webmVideoCodecs[codec] {
				return codec
			}
			return "libvpx-vp9"
		case TrackAudio:
			if codec == "copy" {
				if webmAudioCodecs[sourceCodec] {
					return "copy"
				}
				return "libopus"
			}
			if webmAudioCodecs[codec] {
				return codec
			}
			return "libopus"
		case TrackSubtitle:
			// WebM carries WebVTT subtitle streams, so text sources
			// convert instead of being dropped; bitmap sources cannot
			// become text and are dropped explicitly.
			if IsBitmapSubtitleCodec(sourceCodec) {
				return ""
			}
			return "webvtt"
		}
	}
	return codec
}

// reencodeAudioCodecFor maps a blanket re-encode audio choice onto the
// output container: AAC is not muxable into WebM/Ogg, so those targets
// get their native audio encoder instead. Other containers keep the
// caller's choice.
func reencodeAudioCodecFor(outputPath, def string) string {
	switch strings.ToLower(filepath.Ext(outputPath)) {
	case ".webm", ".opus":
		return "libopus"
	case ".ogv", ".ogg":
		return "libvorbis"
	case ".mp3":
		return "libmp3lame"
	case ".flac":
		return "flac"
	case ".wav":
		return "pcm_s16le"
	case ".mpg", ".mpeg":
		return "mp2"
	}
	return def
}

// unmappedAudioArgs is the audio tail for generators that fall back to
// ffmpeg's implicit stream selection (no probed layout): a blanket
// stream copy where the container allows it, native re-encodes for
// WebM/Ogg (where a copied AAC track would kill the mux). A 5.1(side)
// source cannot be relabeled here — the fallback path has no probed
// channel layout to condition on (the mapped paths in layout.go and
// batch.go handle it per stream).
func unmappedAudioArgs(outputPath string) []string {
	switch strings.ToLower(filepath.Ext(outputPath)) {
	case ".webm":
		return []string{"-c:a", "libopus", "-b:a", "192k"}
	case ".ogv":
		return []string{"-c:a", "libvorbis", "-b:a", "192k"}
	}
	return []string{"-c:a", "copy"}
}
