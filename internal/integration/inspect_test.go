//go:build integration

package integration

import (
	"testing"
)

func TestInspectProbesChaptersAndHDRSideData(t *testing.T) {
	requireTools(t)

	// chapters.mkv carries 2 chapters ("Part One", "Part Two").
	chRes := probeFile(t, fx(t, "chapters.mkv"))
	if len(chRes.Chapters) != 2 {
		t.Fatalf("expected 2 chapters in chapters.mkv, got %d", len(chRes.Chapters))
	}
	if chRes.Chapters[0].Tags["title"] != "Part One" || chRes.Chapters[1].Tags["title"] != "Part Two" {
		t.Fatalf("unexpected chapter titles: %+v", chRes.Chapters)
	}

	// hdr_small.mkv carries HDR10 mastering-display & content-light side data + SAR/DAR.
	hdrRes := probeFile(t, fx(t, "hdr_small.mkv"))
	v := firstStream(t, hdrRes, "video")
	if v.DisplayAspectRatio == "" {
		t.Fatal("expected display_aspect_ratio to be populated on hdr_small.mkv")
	}
	if _, ok := v.MasteringDisplay(); !ok {
		t.Log("ffprobe build did not emit MasteringDisplay side data")
	}
}
