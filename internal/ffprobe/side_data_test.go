package ffprobe

import (
	"encoding/json"
	"testing"
)

// Real ffprobe 8 prints a stream's side data under "side_data_list" —
// e.g. an mp4 Display Matrix written by `ffmpeg -display_rotation 90 -i in
// -c copy out`. The list must populate SideData so RotationDeg/DisplayDims
// see it.
func TestSideDataListKeyParses(t *testing.T) {
	const sample = `{"streams":[{
		"codec_type": "video",
		"width": 1920, "height": 1080,
		"side_data_list": [{
			"side_data_type": "Display Matrix",
			"displaymatrix": "\n00000000:            0      -65536           0\n",
			"rotation": 90
		}]
	}]}`
	var res ProbeResult
	if err := json.Unmarshal([]byte(sample), &res); err != nil {
		t.Fatalf("tolerant parse failed: %v", err)
	}
	s := res.Streams[0]
	if len(s.SideData) != 1 {
		t.Fatalf("side_data_list must populate SideData, got %+v", s.SideData)
	}
	if s.RotationDeg() != 90 {
		t.Fatalf("RotationDeg = %d, want 90", s.RotationDeg())
	}
	if w, h := s.DisplayDims(); w != 1080 || h != 1920 {
		t.Fatalf("DisplayDims = %dx%d, want 1080x1920", w, h)
	}
}

// When both spellings appear, "stream_side_data_list" keeps precedence.
func TestSideDataCompatPrefersStreamKey(t *testing.T) {
	const sample = `{"streams":[{
		"codec_type": "video",
		"stream_side_data_list": [{"side_data_type": "Mastering display metadata", "max_luminance": 10000000}],
		"side_data_list": [{"side_data_type": "Content light level", "max_content": 1000}]
	}]}`
	var res ProbeResult
	if err := json.Unmarshal([]byte(sample), &res); err != nil {
		t.Fatalf("tolerant parse failed: %v", err)
	}
	if _, ok := res.Streams[0].MasteringDisplay(); !ok {
		t.Fatal("stream_side_data_list entries must win when both keys are present")
	}
	if _, ok := res.Streams[0].ContentLight(); ok {
		t.Fatal("side_data_list entries must be dropped in favor of stream_side_data_list")
	}
}

// The original spelling alone must keep working, and a stream without any
// side data must stay empty without errors.
func TestSideDataUnchangedShapes(t *testing.T) {
	const onlyStreamKey = `{"streams":[{
		"codec_type": "video",
		"stream_side_data_list": [{"side_data_type": "Content light level", "max_content": 1000}]
	}]}`
	var res ProbeResult
	if err := json.Unmarshal([]byte(onlyStreamKey), &res); err != nil {
		t.Fatalf("tolerant parse failed: %v", err)
	}
	if _, ok := res.Streams[0].ContentLight(); !ok {
		t.Fatal("stream_side_data_list alone must still populate SideData")
	}

	var none ProbeResult
	if err := json.Unmarshal([]byte(`{"streams":[{"codec_type":"video"}]}`), &none); err != nil {
		t.Fatalf("tolerant parse failed: %v", err)
	}
	if len(none.Streams[0].SideData) != 0 {
		t.Fatalf("no side data keys must leave SideData empty, got %+v", none.Streams[0].SideData)
	}
}
