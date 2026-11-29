package app

import (
	"slices"
	"testing"

	"github.com/fsx8/ffwiz/internal/ffprobe"
)

// The copy preset's per-stream -c:v:<i> flags must stay aligned with
// -map 0:V?, which excludes attached cover art — so batchStreamInfo must
// exclude it too.
func TestBatchStreamInfo(t *testing.T) {
	res := &ffprobe.ProbeResult{Streams: []ffprobe.Stream{
		{Index: 0, CodecType: "video", CodecName: "mjpeg", Disposition: map[string]any{"attached_pic": float64(1)}},
		{Index: 1, CodecType: "video", CodecName: "h264"},
		{Index: 2, CodecType: "video", CodecName: "hevc"},
		{Index: 3, CodecType: "audio", CodecName: "vorbis"},
		{Index: 4, CodecType: "audio", CodecName: "dts"},
		{Index: 5, CodecType: "subtitle", CodecName: "hdmv_pgs_subtitle"},
		{Index: 6, CodecType: "subtitle", CodecName: "subrip"},
	}}
	info := batchStreamInfo(res)

	if !slices.Equal(info.VideoCodecs, []string{"h264", "hevc"}) {
		t.Fatalf("VideoCodecs = %v, want [h264 hevc] (cover art excluded)", info.VideoCodecs)
	}
	if !slices.Equal(info.AudioCodecs, []string{"vorbis", "dts"}) {
		t.Fatalf("AudioCodecs = %v, want [vorbis dts]", info.AudioCodecs)
	}
	if !slices.Equal(info.SubtitleCodecs, []string{"hdmv_pgs_subtitle", "subrip"}) {
		t.Fatalf("SubtitleCodecs = %v, want [hdmv_pgs_subtitle subrip]", info.SubtitleCodecs)
	}
}
