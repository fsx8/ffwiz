package app

import (
	"strings"
	"testing"

	"github.com/fsx8/ffwiz/internal/ffprobe"
)

func TestFormatProbe_RicherDetailsAndSanitization(t *testing.T) {
	res := &ffprobe.ProbeResult{
		Format: ffprobe.Format{
			Filename:       "/movies/demo.mkv",
			FormatLongName: "Matroska / WebM",
			Duration:       "120.5",
			Size:           "10485760",
			BitRate:        "800000",
			Tags: map[string]string{
				"title":  "My \x1b[31mMovie",
				"artist": "Director",
			},
		},
		Streams: []ffprobe.Stream{
			{
				Index:              0,
				CodecType:          "video",
				CodecName:          "hevc",
				Width:              1920,
				Height:             1080,
				SampleAspectRatio:  "1:1",
				DisplayAspectRatio: "16:9",
				RFrameRate:         "24/1",
				PixFmt:             "yuv420p10le",
				ColorTransfer:      "smpte2084",
				SideData: []ffprobe.StreamSideData{
					{SideDataType: "DisplayMatrix", Rotation: -90},
					{
						SideDataType: "Mastering display metadata",
						MinLuminance: ffprobe.SideRational{Num: 1, Den: 10000},
						MaxLuminance: ffprobe.SideRational{Num: 10000000, Den: 10000},
					},
					{
						SideDataType: "Content light level",
						MaxContent:   ffprobe.SideRational{Num: 1000},
						MaxAverage:   ffprobe.SideRational{Num: 400},
					},
				},
				Tags: map[string]string{"title": "Main Video"},
			},
			{
				Index:         1,
				CodecType:     "audio",
				CodecName:     "eac3",
				SampleRate:    "48000",
				Channels:      6,
				ChannelLayout: "5.1(side)",
				Tags:          map[string]string{"language": "eng", "title": "Surround"},
			},
			{
				Index:     2,
				CodecType: "attachment",
				CodecName: "ttf",
				Tags:      map[string]string{"filename": "font.ttf", "mimetype": "application/x-truetype-font"},
			},
			{
				Index:     3,
				CodecType: "data",
				CodecName: "bin_data",
				Tags:      map[string]string{"handler_name": "TimeCode"},
			},
		},
		Chapters: []ffprobe.Chapter{
			{ID: 0, StartTime: "0.000", EndTime: "60.000", Tags: map[string]string{"title": "Act I"}},
			{ID: 1, StartTime: "60.000", EndTime: "120.500", Tags: map[string]string{"title": "Act II"}},
		},
	}

	got := formatProbe(res)
	wants := []string{
		"Format Tags",
		"artist:", "Director",
		"title:", "My Movie",
		"display 1080x1920 (rot 270°)",
		"SAR 1:1",
		"DAR 16:9",
		"HDR10",
		"Mastering Display: 0.0001–1000 cd/m²",
		"MaxCLL 1000 cd/m², MaxFALL 400 cd/m²",
		"6ch (5.1(side))",
		`"Surround"`,
		"ATTACHMENT Streams",
		"font.ttf",
		"DATA Streams",
		"TimeCode",
		"Chapters (2)",
		"00:00 – 01:00  Act I",
		"01:00 – 02:01  Act II",
	}
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("formatProbe missing %q in:\n%s", w, got)
		}
	}
	if strings.Contains(got, "\x1b[31m") {
		t.Fatal("formatProbe leaked raw ANSI escape sequence from untrusted tag")
	}
}
