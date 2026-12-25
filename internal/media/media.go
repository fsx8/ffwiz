package media

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var mediaExtensions = map[string]struct{}{
	".mkv": {}, ".mp4": {}, ".avi": {}, ".mov": {}, ".webm": {}, ".flv": {}, ".wmv": {}, ".m4v": {},
	".ts": {}, ".m2ts": {}, ".mpg": {}, ".mpeg": {}, ".ogv": {},
	".mka": {}, ".mp3": {}, ".flac": {}, ".wav": {}, ".ogg": {}, ".m4a": {}, ".aac": {}, ".opus": {},
	".gif": {},
}

// TempOutputPrefix marks temporary outputs written by background jobs
// before atomic rename to the final destination. Starting with "." also
// hides them from dot-filtered directory listings on Unix.
const TempOutputPrefix = ".ffwiz-tmp-"

// IsTempOutputName reports whether name is a temporary background-job output.
func IsTempOutputName(name string) bool {
	return strings.HasPrefix(filepath.Base(name), TempOutputPrefix)
}

func IsMediaFile(path string) bool {
	if IsTempOutputName(path) {
		return false
	}
	_, ok := mediaExtensions[strings.ToLower(filepath.Ext(path))]
	return ok
}

// readDirUnsorted reads all directory entries without os.ReadDir's initial
// alphabetical sort, since callers immediately apply naturalCompare.
func readDirUnsorted(dir string) ([]os.DirEntry, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

// ListSubdirs returns only the non-hidden subdirectory names in natural order,
// avoiding media-file filtering and sorting when only folders are needed.
func ListSubdirs(dir string) ([]string, error) {
	entries, err := readDirUnsorted(dir)
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		isDir := e.IsDir()
		if !isDir && e.Type()&fs.ModeSymlink != 0 {
			if fi, err := os.Stat(filepath.Join(dir, name)); err == nil {
				isDir = fi.IsDir()
			}
		}
		if isDir {
			dirs = append(dirs, name)
		}
	}
	slices.SortFunc(dirs, naturalCompare)
	return dirs, nil
}

// ListMediaFilesAndNames returns natural-sorted media filenames along with the
// set of all entry names currently present in dir, letting callers check for
// output collisions without a second ReadDir or per-file os.Stat calls.
func ListMediaFilesAndNames(dir string) ([]string, map[string]struct{}, error) {
	entries, err := readDirUnsorted(dir)
	if err != nil {
		return nil, nil, err
	}
	names := make(map[string]struct{}, len(entries))
	var files []string
	for _, e := range entries {
		name := e.Name()
		names[name] = struct{}{}
		if strings.HasPrefix(name, ".") {
			continue
		}
		isDir := e.IsDir()
		if !isDir && e.Type()&fs.ModeSymlink != 0 {
			if fi, err := os.Stat(filepath.Join(dir, name)); err == nil {
				isDir = fi.IsDir()
			}
		}
		if !isDir && IsMediaFile(name) {
			files = append(files, name)
		}
	}
	slices.SortFunc(files, naturalCompare)
	return files, names, nil
}

// ListMediaFiles returns media file names in natural order, so that
// "part2.mp4" sorts before "part10.mp4".
func ListMediaFiles(dir string) ([]string, error) {
	files, _, err := ListDir(dir)
	return files, err
}

// ListDir splits a directory's entries into media file names and
// subdirectory names, both in natural order. Hidden (dot) entries and
// regular non-media files are omitted.
func ListDir(dir string) (files, dirs []string, err error) {
	return ListDirMatching(dir, IsMediaFile)
}

// ListDirMatching splits a directory's entries like ListDir, but keeps
// only regular files the matcher accepts. Callers that browse for a
// specific file kind (e.g. the add-track browser's subtitle/audio set)
// pass their own matcher instead of the global media list, so browsing
// here never widens what the rest of the app lists.
func ListDirMatching(dir string, match func(name string) bool) (files, dirs []string, err error) {
	entries, err := readDirUnsorted(dir)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		isDir := e.IsDir()
		// Symlinked directories look like files to ReadDir (DirEntry uses
		// lstat); resolve them so they stay navigable.
		if !isDir && e.Type()&fs.ModeSymlink != 0 {
			if fi, err := os.Stat(filepath.Join(dir, name)); err == nil {
				isDir = fi.IsDir()
			}
		}
		if isDir {
			dirs = append(dirs, name)
		} else if match(name) {
			files = append(files, name)
		}
	}
	slices.SortFunc(files, naturalCompare)
	slices.SortFunc(dirs, naturalCompare)
	return files, dirs, nil
}

// naturalCompare is a single-pass 3-way natural comparator (-1, 0, +1):
// byte-by-byte case-insensitive, with digit runs compared numerically so
// "file9" < "file10", and a raw byte tie-break so the sort is a total order.
func naturalCompare(a, b string) int {
	ia, ib := 0, 0
	for ia < len(a) && ib < len(b) {
		if isDigit(a[ia]) && isDigit(b[ib]) {
			ja, jb := ia, ib
			for ja < len(a) && isDigit(a[ja]) {
				ja++
			}
			for jb < len(b) && isDigit(b[jb]) {
				jb++
			}
			na := strings.TrimLeft(a[ia:ja], "0")
			nb := strings.TrimLeft(b[ib:jb], "0")
			if len(na) != len(nb) {
				if len(na) < len(nb) {
					return -1
				}
				return 1
			}
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
			ia, ib = ja, jb
			continue
		}
		if fa, fb := foldByte(a[ia]), foldByte(b[ib]); fa != fb {
			if fa < fb {
				return -1
			}
			return 1
		}
		ia++
		ib++
	}
	remA, remB := len(a)-ia, len(b)-ib
	if remA != remB {
		if remA < remB {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// foldByte lowercases ASCII letters so comparisons are case-insensitive;
// filenames rarely mix scripts where full Unicode folding would matter.
func foldByte(b byte) byte {
	if 'A' <= b && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// naturalLess compares byte-by-byte (case-insensitively), but runs of digits
// are compared by numeric value so "file9" < "file10".
func naturalLess(a, b string) bool {
	return naturalCompare(a, b) < 0
}
