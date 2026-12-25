package ffmpeg

type Cmd struct {
	Args []string
}

func (c Cmd) FullArgs() []string {
	out := make([]string, 0, 1+len(c.Args))
	out = append(out, "ffmpeg")
	out = append(out, c.Args...)
	return out
}

type TrackType string

const (
	TrackVideo    TrackType = "video"
	TrackAudio    TrackType = "audio"
	TrackSubtitle TrackType = "subtitle"
)

type Track struct {
	Index int
	Type  TrackType
	Codec string
	// Color carries the probed color props of the source stream (zero for
	// SDR or unknown); a libx265 conversion of an HDR/10-bit track gets the
	// 10-bit preserving branch instead of defaulting to 8-bit.
	Color ColorProps
	// SourceFile is the external file this track is imported from ("" for
	// a stream of the main input); SourceIndex is the stream index within
	// that file. Each distinct SourceFile becomes its own -i input and the
	// track is mapped from that input slot instead of 0.
	SourceFile  string
	SourceIndex int
	// ChannelLayout is the probed audio channel layout ("5.1(side)",
	// "stereo", …; "" = unknown). Only interpreted for audio tracks
	// converting to libopus, which rejects 5.1(side).
	ChannelLayout string
	// Channels is the probed channel count of an audio track (0 = unknown).
	Channels int
	// Language, Title, and Default emit stream-level metadata and default
	// disposition in BuildInteractiveConvertCmd when set (primarily for
	// imported external tracks; empty/false emit nothing).
	Language string
	Title    string
	Default  bool
	// SubCharenc, when non-empty on an imported subtitle track, emits
	// -sub_charenc <enc> immediately before that track's -i input.
	SubCharenc string
}

type TrackAction string

const (
	ActionRemove  TrackAction = "remove"
	ActionKeep    TrackAction = "keep"
	ActionConvert TrackAction = "convert"
)

type TrackActionInfo struct {
	Action TrackAction
	Codec  string // for convert: the encoder name or a CodecOptions label
	// Video and Audio tune a conversion; nil means the codec's defaults.
	Video *VideoSettings
	Audio *AudioSettings
}
