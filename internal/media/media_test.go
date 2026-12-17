package media

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestIsMediaFile(t *testing.T) {
	for _, name := range []string{"x.MKV", "a.m4a", "b.m4v", "c.aac", "d.opus", "e.ts", "f.mpg", "g.mpeg", "h.mka", "i.m2ts", "j.ogv"} {
		if !IsMediaFile(name) {
			t.Errorf("expected %s to be recognized as media", name)
		}
	}
	if IsMediaFile("x.txt") {
		t.Fatal("expected txt false")
	}
}

func TestListMediaFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.mp4", "b.txt", "c.mkv"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, err := ListMediaFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0] != "a.mp4" || files[1] != "c.mkv" {
		t.Fatalf("unexpected files: %#v", files)
	}
}

func TestListDirOmitsHiddenEntries(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"show.mp4", ".hidden.mp4"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"show", ".git"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files, dirs, err := ListDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0] != "show.mp4" {
		t.Fatalf("files: %#v", files)
	}
	if len(dirs) != 1 || dirs[0] != "show" {
		t.Fatalf("dirs: %#v", dirs)
	}
}

func TestListMediaFilesNaturalOrder(t *testing.T) {
	dir := t.TempDir()
	names := []string{"part10.mp4", "part1.mp4", "part2.mp4", "part9.mp4"}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, err := ListMediaFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"part1.mp4", "part2.mp4", "part9.mp4", "part10.mp4"}
	if len(files) != len(want) {
		t.Fatalf("unexpected files: %#v", files)
	}
	for i := range want {
		if files[i] != want[i] {
			t.Fatalf("natural order broken: got %#v, want %#v", files, want)
		}
	}
}

func TestNaturalLess(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"part2", "part10", true},
		{"part10", "part2", false},
		{"a1b2", "a1b10", true},
		{"abc", "abd", true},
		{"ab", "abc", true},
		{"a01", "a1", true}, // numerically equal: the full-string tie-break decides (deterministic)
		{"", "a", true},
		{"2", "10", true},
		{"B.mp4", "a.mp4", false}, // case-insensitive: b > a
		{"a.mp4", "B.mp4", true},
		{"ABC", "abd", true},
		{"Episode_2", "episode_10", true},
	}
	for _, c := range cases {
		if got := naturalLess(c.a, c.b); got != c.want {
			t.Errorf("naturalLess(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// Names differing only in case fold to the same bytes, so the folded
// comparison ties and the full-string tie-break must decide — otherwise
// naturalCompare reports "equal" and the sort order follows the input.
func TestNaturalCompareBreaksCaseTie(t *testing.T) {
	ab := naturalCompare("A.mp4", "a.mp4")
	ba := naturalCompare("a.mp4", "A.mp4")
	if ab == 0 {
		t.Fatal("case-only names must not compare equal")
	}
	if ab != -ba {
		t.Fatalf("naturalCompare must be antisymmetric, got %d / %d", ab, ba)
	}
	if ab != -1 {
		t.Fatalf(`naturalCompare("A.mp4", "a.mp4") = %d, want -1 (raw byte order)`, ab)
	}
}

// A fold-equal name set must sort to the same order regardless of the
// input order: the tie-break makes the comparison a total order.
func TestNaturalSortIsOrderIndependent(t *testing.T) {
	names := []string{"part10.mp4", "a1.mp4", "B.mp4", "part2.mp4", "a.mp4", "A.mp4", "b.mp4", "a01.mp4"}

	forward := slices.Clone(names)
	slices.SortFunc(forward, naturalCompare)

	reversed := slices.Clone(names)
	slices.Reverse(reversed)
	slices.SortFunc(reversed, naturalCompare)

	if !slices.Equal(forward, reversed) {
		t.Fatalf("sort depends on input order:\nforward: %v\nreversed: %v", forward, reversed)
	}
}

// Symlinked directories must be navigable: DirEntry reports them as
// non-directories (lstat), so ListDir resolves them explicitly.
func TestListDirFollowsSymlinkedDirectories(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "e.mp4"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	_, dirs, err := ListDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range dirs {
		if d == "link" {
			found = true
		}
	}
	if !found {
		t.Fatalf("symlinked directory must be listed, dirs = %v", dirs)
	}
}

func TestListSubdirsAndListMediaFilesAndNames(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"sub10", "sub2", ".hidden"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"a.mp4", "b.txt", "c_batch.mp4"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	dirs, err := ListSubdirs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(dirs, []string{"sub2", "sub10"}) {
		t.Fatalf("ListSubdirs = %v, want [sub2 sub10]", dirs)
	}

	files, names, err := ListMediaFilesAndNames(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(files, []string{"a.mp4", "c_batch.mp4"}) {
		t.Fatalf("files = %v, want [a.mp4 c_batch.mp4]", files)
	}
	if _, ok := names["b.txt"]; !ok {
		t.Fatal("names must include non-media entries for collision detection")
	}
	if _, ok := names["c_batch.mp4"]; !ok {
		t.Fatal("names must include existing batch outputs")
	}
}
