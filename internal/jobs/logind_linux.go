//go:build linux

package jobs

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// KillUserProcessesWarning returns a warning when systemd-logind is configured
// to end everything a user started at logout, else "". Lingering does not help:
// it keeps the user's service manager running, not processes of a session.
func KillUserProcessesWarning() string {
	if InDocker() || !parseLogindKillUserProcesses(logindConfigFiles("/")) {
		return ""
	}
	return "Warning: this system ends background jobs when you log out (KillUserProcesses=yes in systemd's logind.conf). An administrator can change that."
}

// logindConfigFiles lists the configuration in the order systemd applies it: the
// main file, then all drop-ins sorted by name. A file in /etc replaces one with
// the same name in /run, and that one in /usr/lib.
func logindConfigFiles(root string) []string {
	var files []string
	dropins := map[string]string{}
	for _, dir := range []string{"etc", "run", "usr/lib"} {
		base := filepath.Join(root, dir, "systemd", "logind.conf")
		if _, err := os.Stat(base); err == nil && len(files) == 0 {
			files = append(files, base)
		}
		entries, _ := os.ReadDir(base + ".d")
		for _, e := range entries {
			if _, seen := dropins[e.Name()]; !seen && strings.HasSuffix(e.Name(), ".conf") {
				dropins[e.Name()] = filepath.Join(base+".d", e.Name())
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(dropins)) {
		files = append(files, dropins[name])
	}
	return files
}

func parseLogindKillUserProcesses(files []string) bool {
	val := false
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		inLogin := false
		for _, raw := range strings.Split(string(data), "\n") {
			line := strings.TrimSpace(raw)
			if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
				continue
			}
			if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
				inLogin = strings.EqualFold(strings.TrimSpace(line[1:len(line)-1]), "Login")
				continue
			}
			if !inLogin {
				continue
			}
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(k), "KillUserProcesses") {
				switch strings.ToLower(strings.TrimSpace(v)) {
				case "yes", "true", "1", "on":
					val = true
				case "no", "false", "0", "off":
					val = false
				}
			}
		}
	}
	return val
}
