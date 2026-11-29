package ffprobe

import (
	"encoding/json"
	"testing"
)

func streamFromJSON(t *testing.T, raw string) Stream {
	t.Helper()
	var res ProbeResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return res.Streams[0]
}

func TestRotationDeg(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want int
	}{
		{
			"newer ffprobe spells DisplayMatrix",
			`{"streams":[{"width":1920,"height":1080,"stream_side_data_list":[{"side_data_type":"DisplayMatrix","rotation":-90}]}]}`,
			270,
		},
		{
			"older ffprobe spells Display Matrix",
			`{"streams":[{"width":1920,"height":1080,"stream_side_data_list":[{"side_data_type":"Display Matrix","rotation":90}]}]}`,
			90,
		},
		{
			"half turns normalize to 180",
			`{"streams":[{"stream_side_data_list":[{"side_data_type":"DisplayMatrix","rotation":-180.0}]}]}`,
			180,
		},
		{
			"no side data",
			`{"streams":[{"width":640,"height":360}]}`,
			0,
		},
		{
			"unparsable rotation degrades to 0",
			`{"streams":[{"stream_side_data_list":[{"side_data_type":"DisplayMatrix"}]}]}`,
			0,
		},
		{
			"other side data types are ignored",
			`{"streams":[{"stream_side_data_list":[{"side_data_type":"Mastering display metadata","rotation":90}]}]}`,
			0,
		},
	}
	for _, c := range cases {
		s := streamFromJSON(t, c.raw)
		if got := s.RotationDeg(); got != c.want {
			t.Errorf("%s: RotationDeg = %d, want %d", c.name, got, c.want)
		}
	}
}

func TestDisplayDimsSwapsForVerticalRotation(t *testing.T) {
	portrait := streamFromJSON(t, `{"streams":[{"width":1920,"height":1080,"stream_side_data_list":[{"side_data_type":"DisplayMatrix","rotation":-90}]}]}`)
	w, h := portrait.DisplayDims()
	if w != 1080 || h != 1920 {
		t.Fatalf("portrait DisplayDims = %dx%d, want 1080x1920", w, h)
	}

	landscape := streamFromJSON(t, `{"streams":[{"width":640,"height":360}]}`)
	if w, h = landscape.DisplayDims(); w != 640 || h != 360 {
		t.Fatalf("landscape DisplayDims = %dx%d, want 640x360", w, h)
	}

	upsideDown := streamFromJSON(t, `{"streams":[{"width":640,"height":360,"stream_side_data_list":[{"side_data_type":"DisplayMatrix","rotation":180}]}]}`)
	if w, h = upsideDown.DisplayDims(); w != 640 || h != 360 {
		t.Fatalf("180° DisplayDims = %dx%d, want 640x360 (no swap)", w, h)
	}
}
