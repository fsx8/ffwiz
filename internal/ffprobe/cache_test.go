package ffprobe

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCachedProber_HitsCacheAndInvalidatesOnChange(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.mp4")
	if err := os.WriteFile(path, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}

	runner := &recordingRunner{stdout: `{"format": {"duration": "10.0", "start_time": "0"}}`}
	p := NewCached(New(runner))

	// First probe hits runner.
	if _, err := p.Probe(context.Background(), path); err != nil {
		t.Fatalf("first probe failed: %v", err)
	}
	if runner.runs != 1 {
		t.Fatalf("runs = %d, want 1", runner.runs)
	}

	// Second probe on unchanged file hits cache.
	if _, err := p.Probe(context.Background(), path); err != nil {
		t.Fatalf("second probe failed: %v", err)
	}
	if runner.runs != 1 {
		t.Fatalf("cached probe should not re-run ffprobe, runs = %d", runner.runs)
	}

	// Modifying file size/mtime invalidates cache.
	if err := os.WriteFile(path, []byte("v2-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(path, future, future)

	if _, err := p.Probe(context.Background(), path); err != nil {
		t.Fatalf("third probe failed: %v", err)
	}
	if runner.runs != 2 {
		t.Fatalf("modified file must invalidate cache, runs = %d, want 2", runner.runs)
	}
}

func TestCachedProber_KeyframesReusesCachedStartTime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "capture.ts")
	if err := os.WriteFile(path, []byte("ts"), 0o644); err != nil {
		t.Fatal(err)
	}

	runner := &recordingRunner{stdout: `{"format": {"duration": "200.0", "start_time": "3600"}}`}
	p := NewCached(New(runner))

	if _, err := p.Probe(context.Background(), path); err != nil {
		t.Fatalf("probe failed: %v", err)
	}

	// Next call is Keyframes with startSec > 0; cached start_time should skip
	// the extra formatStartTime subprocess (only 1 additional runner call).
	runner.stdout = "packet,3674,K_\npacket,3676,K_\nformat,3600\n"
	kf, err := p.Keyframes(context.Background(), path, 75)
	if err != nil {
		t.Fatalf("keyframes failed: %v", err)
	}
	if len(kf) != 2 {
		t.Fatalf("keyframes = %v, want 2 entries", kf)
	}
	if runner.runs != 2 {
		t.Fatalf("runner.runs = %d, want 2 (1 Probe + 1 packet scan, no formatStartTime)", runner.runs)
	}
}
