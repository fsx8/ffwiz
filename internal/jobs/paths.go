package jobs

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/fsx8/ffwiz/internal/media"
)

const (
	EnvStateDir  = "FFWIZ_STATE_DIR"
	EnvConfigDir = "FFWIZ_CONFIG_DIR"
)

// InDocker reports whether ffwiz appears to be running inside a container.
func InDocker() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(marker); err == nil {
			return true
		}
	}
	return false
}

// StateDir resolves the persistent state directory for background jobs.
// Precedence:
//  1. $FFWIZ_STATE_DIR if set
//  2. In Docker (when HOME is /media or XDG_STATE_HOME is unset):
//     /tmp/ffwiz-state-<uid> so state stays outside the mounted /media
//     volume, works with arbitrary --user uid:gid, and is shared with
//     `docker exec` running as the same user.
//  3. Platform standard:
//     - Linux/Unix: $XDG_STATE_HOME/ffwiz or ~/.local/state/ffwiz
//     - macOS: ~/Library/Application Support/ffwiz/state
//     - Windows: %LOCALAPPDATA%\ffwiz\state (fallback os.UserConfigDir)
//  4. Fallback if unwritable: <TempDir>/ffwiz-state-<uid> (or ffwiz-state on Windows).
func StateDir() string {
	if env := strings.TrimSpace(os.Getenv(EnvStateDir)); env != "" {
		return absPath(env)
	}
	var primary string
	switch runtime.GOOS {
	case "windows":
		if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
			primary = filepath.Join(local, "ffwiz", "state")
		} else if cfg, err := os.UserConfigDir(); err == nil && cfg != "" {
			primary = filepath.Join(cfg, "ffwiz", "state")
		}
	case "darwin":
		if cfg, err := os.UserConfigDir(); err == nil && cfg != "" {
			primary = filepath.Join(cfg, "ffwiz", "state")
		}
	default:
		xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME"))
		if filepath.IsAbs(xdg) { // the XDG spec says to ignore relative paths
			primary = filepath.Join(xdg, "ffwiz")
		} else if InDocker() {
			return dockerFallbackDir("state")
		} else if home, err := os.UserHomeDir(); err == nil && home != "" {
			primary = filepath.Join(home, ".local", "state", "ffwiz")
		}
	}
	if primary != "" && ensureWritableDir(primary) == nil {
		return primary
	}
	return tempFallbackDir("state")
}

// ConfigDir resolves the directory for ffwiz user config (config.json).
func ConfigDir() string {
	if env := strings.TrimSpace(os.Getenv(EnvConfigDir)); env != "" {
		return absPath(env)
	}
	if runtime.GOOS == "linux" && InDocker() && strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")) == "" {
		return dockerFallbackDir("config")
	}
	if cfg, err := os.UserConfigDir(); err == nil && cfg != "" {
		dir := filepath.Join(cfg, "ffwiz")
		if ensureWritableDir(dir) == nil {
			return dir
		}
	}
	return tempFallbackDir("config")
}

// normalizeDir is NormalizePath for a directory, whose files count, not its name.
func normalizeDir(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Dir(NormalizePath(filepath.Join(dir, "x")))
}

func absPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

func dockerFallbackDir(kind string) string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("ffwiz-%s-%d", kind, os.Getuid()))
}

func tempFallbackDir(kind string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(os.TempDir(), "ffwiz-"+kind)
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("ffwiz-%s-%d", kind, os.Getuid()))
}

func ensureWritableDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".ffwiz-probe-*")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

// TempOutputPath returns a temporary output path in the same directory as
// finalPath with the exact same file extension so ffmpeg's muxer detection
// behaves identically and atomic rename works within the same filesystem.
// Starting with media.TempOutputPrefix (".ffwiz-tmp-") ensures directory
// listings and Batch ignore it. The name is hashed because a prefix on top of
// an already long file name could exceed the filesystem's limit.
func TempOutputPath(jobID, finalPath string) string {
	dir := filepath.Dir(finalPath)
	base := filepath.Base(finalPath)
	sum := sha256.Sum256([]byte(base))
	return filepath.Join(dir, media.TempOutputPrefix+jobID+"-"+hex.EncodeToString(sum[:4])+filepath.Ext(base))
}

// NormalizePath canonicalizes a path for conflict comparison. The path itself
// may not exist yet and, as an output, replaces a link instead of following it;
// links in its directory are resolved.
func NormalizePath(p string) string {
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if dir, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		p = filepath.Join(dir, filepath.Base(p))
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		p = strings.ToLower(p)
	}
	return p
}
