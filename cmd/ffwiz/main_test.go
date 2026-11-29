package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestRotateLogIfNeeded(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ffmpeg_log.txt")

	// A missing file is not an error and produces no rotation.
	if err := rotateLogIfNeeded(path, 100); err != nil {
		t.Fatalf("missing file: %v", err)
	}

	// A small file stays in place.
	if err := os.WriteFile(path, []byte("small"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := rotateLogIfNeeded(path, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("a log within the limit must stay: %v", err)
	}
	if _, err := os.Stat(path + ".old"); !os.IsNotExist(err) {
		t.Fatal("no rotation expected for a log within the limit")
	}

	// An oversized log is rotated aside, leaving the original path free
	// for a fresh start.
	big := make([]byte, 101)
	if err := os.WriteFile(path, big, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := rotateLogIfNeeded(path, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("an oversized log must be moved away from the original path")
	}
	rotated, err := os.ReadFile(path + ".old")
	if err != nil {
		t.Fatalf("rotated log must exist as .old: %v", err)
	}
	if len(rotated) != len(big) {
		t.Fatalf("rotated content = %d bytes, want %d", len(rotated), len(big))
	}

	// A second rotation replaces the previous one.
	newer := bytes.Repeat([]byte("b"), 150)
	if err := os.WriteFile(path, newer, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := rotateLogIfNeeded(path, 100); err != nil {
		t.Fatal(err)
	}
	rotated, err = os.ReadFile(path + ".old")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rotated, newer) {
		t.Fatalf("the newest rotation must replace the old one, got %d bytes: %q", len(rotated), rotated)
	}
}
