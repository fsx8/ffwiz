package ffmpeg

import (
	"path/filepath"
	"strings"
)

var (
	webmVideoCodecs = map[string]bool{"vp8": true, "vp9": true, "av1": true, "libvpx": true, "libvpx-vp9": true, "libaom-av1": true}
	webmAudioCodecs = map[string]bool{"vorbis": true, "libvorbis": true, "opus": true, "libopus": true}
	mp4FamilyVideo  = map[string]bool{"copy": true, "libx264": true, "libx265": true, "libvpx-vp9": true, "libaom-av1": true}

	// mp4FamilyNoAudioCopy lists audio codecs that cannot reach the MP4
	// family as-is, so both a kept source and an equivalent explicit
	// choice must quietly become an AAC re-encode instead of failing at
	// the muxing stage (or producing a file most players cannot decode):
	//   - opus has no standard MP4 mapping in ffmpeg <= 5,
	//   - vorbis is muxed under a non-standard "mp4a" tag that most
	//     players cannot decode (verified on ffmpeg 6.1/8.0),
	//   - flac is rejected outright by the ffmpeg <= 5.x muxer ("flac in
	//     MP4 support is experimental"); newer builds mux it, but player
	//     support is still poor,
	//   - DTS/TrueHD/PCM are not supported by the muxer at all.
	mp4FamilyNoAudioCopy = map[string]bool{
		"opus": true, "vorbis": true, "flac": true, "dts": true, "truehd": true,
		"pcm_s16le": true, "pcm_s24le": true, "pcm_s32le": true, "pcm_f32le": true,
	}

	// mp4FamilyNoVideoCopy lists video codecs the MP4 muxer rejects — VP8
	// has no MP4 codec tag at all (never muxable), FLV/Theora/VP6 are
	// legacy rejects — so "keep" becomes an H.264 re-encode. VP9 is left
	// copyable deliberately: it required -strict experimental on ffmpeg
	// <= 5.x, but modern versions mux it fine.
	mp4FamilyNoVideoCopy = map[string]bool{
		"vp8": true, "flv1": true, "theora": true, "vp6": true, "vp6a": true, "vp6f": true,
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
				if mp4FamilyNoVideoCopy[sourceCodec] {
					return "libx264"
				}
				return "copy"
			}
			if mp4FamilyVideo[codec] {
				return codec
			}
			return "libx264"
		case TrackAudio:
			// Kept and chosen audio are classified by the same table (see
			// mp4FamilyNoAudioCopy), so a muxing-incompatible codec becomes
			// an AAC re-encode no matter whether it was kept or explicitly
			// picked. This also covers .mov: the QuickTime muxer runs as
			// MODE_MOV while .mp4/.m4a/.m4v use MODE_MP4, and MODE_MOV
			// rejects FLAC/Opus/TrueHD outright ("flac only supported in
			// MP4") — those table members map to AAC for kept and chosen
			// codecs alike.
			if mp4FamilyNoAudioCopy[audioFamily(codec, sourceCodec)] {
				return "aac"
			}
			return codec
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
			// webm cannot carry subtitle streams at all.
			return ""
		}
	}
	return codec
}
