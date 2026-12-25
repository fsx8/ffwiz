package ffmpeg

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

func CleanCodecChoice(selectedOption string) string {
	cleaned := strings.TrimSpace(selectedOption)
	if cleaned == "" {
		return cleaned
	}

	if strings.HasPrefix(cleaned, "(") && strings.HasSuffix(cleaned, ")") {
		inner := strings.TrimSpace(strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(cleaned, "("), ")")))
		switch {
		case strings.Contains(inner, "subrip"):
			return "srt"
		case inner == "ass":
			return "ass"
		case strings.Contains(inner, "mp4"):
			return "mov_text"
		default:
			return inner
		}
	}

	first, _, _ := strings.Cut(cleaned, " ")
	return strings.TrimSpace(first)
}

type outTrack struct {
	track   Track
	action  TrackAction
	codec   string // raw (possibly label) codec choice; "" for keep
	video   VideoSettings
	audio   AudioSettings
	dropped bool   // cannot be muxed into the target container
	final   string // resolved codec after cleaning + container normalization
	convert bool   // final != copy
}

// BuildInteractiveConvertCmd maps the kept tracks of the input and applies
// per-track actions. Tracks imported from external files (Track.SourceFile,
// e.g. a downloaded .srt merged in as an extra subtitle track) are opened
// as their own -i inputs and mapped from those. Codecs are normalized for
// the output container (see NormalizeCodecForContainer); the confirm
// screen should preview the command returned here so users see the final
// arguments.
// Returns nil when nothing remains to be written — an added track counts
// as remaining output the same as a stream of the main input.
func BuildInteractiveConvertCmd(inputPath, outputPath string, tracks []Track, actions map[int]TrackActionInfo) *Cmd {
	var kept []outTrack
	for i, t := range tracks {
		ot := outTrack{track: t, action: ActionKeep}
		if info, ok := actions[i]; ok {
			ot.action = info.Action
			ot.codec = info.Codec
			if info.Video != nil {
				ot.video = *info.Video
			}
			if info.Audio != nil {
				ot.audio = *info.Audio
			}
		}
		if ot.action == ActionRemove {
			continue
		}
		kept = append(kept, ot)
	}

	// Resolve codecs: keep => copy, convert => cleaned choice, then adjust
	// for the output container (may drop streams webm cannot carry).
	// Imported tracks go through the same normalization, so keeping an
	// .srt into an .mp4 quietly becomes mov_text.
	for i := range kept {
		codec := "copy"
		if kept[i].action == ActionConvert {
			codec = strings.ToLower(CleanCodecChoice(kept[i].codec))
			if codec == "" {
				codec = "copy"
			}
		}
		// -sub_charenc is applied during subtitle decoding, so stream copy
		// would bypass it and copy raw non-UTF-8 bytes verbatim. Force a
		// compatible text subtitle encoder so ffmpeg actually transcodes
		// the character set to UTF-8.
		if kept[i].track.Type == TrackSubtitle && kept[i].track.SubCharenc != "" && codec == "copy" {
			switch strings.ToLower(kept[i].track.Codec) {
			case "ass", "ssa":
				codec = "ass"
			default:
				codec = "srt"
			}
		}
		kept[i].final = NormalizeCodecForContainer(kept[i].track.Type, codec, kept[i].track.Codec, outputPath)
		if kept[i].final == "" {
			kept[i].dropped = true
		} else if kept[i].final != "copy" {
			kept[i].convert = true
			// The container may have replaced the chosen codec; what
			// means the same for every codec carries over.
			if v := kept[i].video; kept[i].track.Type == TrackVideo && v.Encoder != kept[i].final {
				if v.Encoder == "" {
					kept[i].video = DefaultVideoSettings(kept[i].final)
				} else {
					kept[i].video = VideoSettings{Encoder: kept[i].final, Level: v.Level, BitDepth: v.BitDepth, ExtraArgs: v.ExtraArgs}
				}
			}
			if kept[i].track.Type == TrackAudio {
				kept[i].audio.Codec = kept[i].final
			}
		}
	}

	kept = filterDropped(kept)
	if len(kept) == 0 {
		return nil
	}

	// Group by type so the output gets video streams first, then audio,
	// then subtitles (this is also the -map order).
	var videos, audios, subs []outTrack
	for _, ot := range kept {
		switch ot.track.Type {
		case TrackVideo:
			videos = append(videos, ot)
		case TrackAudio:
			audios = append(audios, ot)
		case TrackSubtitle:
			subs = append(subs, ot)
		}
	}

	// The main input is slot 0; every distinct external source file among
	// the kept tracks is opened as its own input, in first-appearance
	// order (the order the user added them in). Files whose every track
	// was removed or dropped never get a needless -i.
	inputs := []string{inputPath}
	slots := map[string]int{}
	inputCharenc := map[string]string{}
	for _, ot := range kept {
		if !ot.external(inputPath) {
			continue
		}
		if ot.track.SubCharenc != "" {
			if _, ok := inputCharenc[ot.track.SourceFile]; !ok {
				inputCharenc[ot.track.SourceFile] = ot.track.SubCharenc
			}
		}
		if _, seen := slots[ot.track.SourceFile]; seen {
			continue
		}
		slots[ot.track.SourceFile] = len(inputs)
		inputs = append(inputs, ot.track.SourceFile)
	}

	var encodes []VideoSettings
	for _, ot := range videos {
		if ot.convert {
			encodes = append(encodes, ot.video)
		}
	}
	args, hwDecode := encodeInputArgs(encodes)
	for idx, in := range inputs {
		if idx > 0 {
			if enc := inputCharenc[in]; enc != "" {
				args = append(args, "-sub_charenc", enc)
			}
		}
		args = append(args, "-i", in)
	}
	for _, group := range [][]outTrack{videos, audios, subs} {
		for _, ot := range group {
			args = append(args, "-map", ot.mapRef(inputPath, slots))
		}
	}

	// HEVC going into the MP4 family gets the hvc1 tag for Apple
	// compatibility; decided per video track below.
	mp4VideoExt := isMP4VideoExt(strings.ToLower(filepath.Ext(outputPath)))

	for i, ot := range videos {
		if ot.convert {
			args = append(args, videoArgs(ot.video, ot.track.Color, i, mp4VideoExt, hwDecode)...)
			continue
		}
		args = append(args, fmt.Sprintf("-c:v:%d", i), "copy")
		if mp4VideoExt && hevcNames[ot.track.Codec] {
			args = append(args, fmt.Sprintf("-tag:v:%d", i), "hvc1")
		}
	}
	// When any track of a type is explicitly marked default, clear inherited
	// default dispositions on that type first so the new track becomes the
	// sole default across ffmpeg 4.4–8.x (ffmpeg 4.4's matroskaenc only keeps
	// the first stream carrying AV_DISPOSITION_DEFAULT).
	if anyDefaultTrack(audios) {
		args = append(args, "-disposition:a", "0")
	}
	for i, ot := range audios {
		args = appendAudioArgs(args, i, ot)
	}
	if anyDefaultTrack(subs) {
		args = append(args, "-disposition:s", "0")
	}
	for i, ot := range subs {
		args = appendSubtitleArgs(args, i, ot)
	}

	// Extra arguments are output options, so tracks sharing a settings value
	// (a bulk conversion) contribute theirs once.
	var seen [][]string
	for _, group := range [][]outTrack{videos, audios} {
		for _, ot := range group {
			if !ot.convert {
				continue
			}
			extra := ot.audio.ExtraArgs
			if ot.track.Type == TrackVideo {
				extra = ot.video.ExtraArgs
			}
			if slices.ContainsFunc(seen, func(s []string) bool { return slices.Equal(s, extra) }) {
				continue
			}
			seen = append(seen, extra)
			args = append(args, extra...)
		}
	}

	args = append(args, "-y", outputPath)
	return &Cmd{Args: args}
}

func filterDropped(kept []outTrack) []outTrack {
	out := kept[:0]
	for _, ot := range kept {
		if !ot.dropped {
			out = append(out, ot)
		}
	}
	return out
}

func anyDefaultTrack(tracks []outTrack) bool {
	for _, ot := range tracks {
		if ot.track.Default {
			return true
		}
	}
	return false
}

// external reports whether the track is imported from a side file rather
// than being a stream of the main input. A source file equal to the main
// input needs no extra -i: its stream indexes are already input 0's.
func (ot outTrack) external(inputPath string) bool {
	sf := ot.track.SourceFile
	return sf != "" && sf != inputPath
}

// mapRef builds the -map reference: main-input streams map 0:<Index>,
// imported streams map <slot>:<SourceIndex> from the input their source
// file was opened as (slots is populated from the same kept tracks, so a
// lookup always succeeds).
func (ot outTrack) mapRef(inputPath string, slots map[string]int) string {
	if !ot.external(inputPath) {
		return fmt.Sprintf("0:%d", ot.track.Index)
	}
	return fmt.Sprintf("%d:%d", slots[ot.track.SourceFile], ot.track.SourceIndex)
}

func appendAudioArgs(args []string, outIndex int, ot outTrack) []string {
	if !ot.convert {
		args = append(args, fmt.Sprintf("-c:a:%d", outIndex), "copy")
	} else {
		args = append(args, audioArgs(ot.audio, ot.final, outIndex, ot.track.Channels, ot.track.ChannelLayout)...)
	}
	return appendStreamMetadataArgs(args, "a", outIndex, ot.track)
}

func appendSubtitleArgs(args []string, outIndex int, ot outTrack) []string {
	if !ot.convert {
		args = append(args, fmt.Sprintf("-c:s:%d", outIndex), "copy")
	} else {
		// ot.final is already a clean codec name: CleanCodecChoice resolves the
		// user-facing labels and NormalizeCodecForContainer adapts the result.
		args = append(args, fmt.Sprintf("-c:s:%d", outIndex), ot.final)
	}
	return appendStreamMetadataArgs(args, "s", outIndex, ot.track)
}

// appendStreamMetadataArgs emits deterministic per-stream metadata and
// disposition flags for tracks carrying explicit language/title/default
// settings (populated when importing external tracks).
func appendStreamMetadataArgs(args []string, typeSpec string, outIndex int, t Track) []string {
	if lang := strings.TrimSpace(t.Language); lang != "" {
		args = append(args, fmt.Sprintf("-metadata:s:%s:%d", typeSpec, outIndex), "language="+lang)
	}
	if title := strings.TrimSpace(t.Title); title != "" {
		args = append(args, fmt.Sprintf("-metadata:s:%s:%d", typeSpec, outIndex), "title="+title)
	}
	if t.Default {
		args = append(args, fmt.Sprintf("-disposition:%s:%d", typeSpec, outIndex), "default")
	}
	return args
}
