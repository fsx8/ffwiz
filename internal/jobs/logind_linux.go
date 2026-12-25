//go:build linux

package jobs

import (
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
)

// KillUserProcessesWarning returns a warning string when systemd-logind is
// configured with KillUserProcesses=yes and lingering is not enabled for the
// current user. Returns "" otherwise.
func KillUserProcessesWarning() string {
	if InDocker() {
		return ""
	}
	if !logindKillsUserProcesses() {
		return ""
	}
	if u, err := user.Current(); err == nil && u.Username != "" {
		if _, err := os.Stat(filepath.Join("/var/lib/systemd/linger", u.Username)); err == nil {
			return ""
		}
	}
	return "Warning: systemd-logind has KillUserProcesses=yes; background jobs may be killed on logout unless lingering is enabled (loginctl enable-linger)."
}

func logindKillsUserProcesses() bool {
	// Read in systemd precedence order (lowest to highest); last setting wins.
	var files []string
	for _, dir := range []string{
		"/usr/lib/systemd/logind.conf.d",
		"/run/systemd/logind.conf.d",
		"/etc/systemd/logind.conf.d",
	} {
		if dir == "/etc/systemd/logind.conf.d" {
			files = append(files, "/etc/systemd/logind.conf")
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		var names []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".conf") {
				names = append(names, e.Name())
			}
		}
		slices.Sort(names)
		for _, name := range names {
			files = append(files, filepath.Join(dir, name))
		}
	}
	return parseLogindKillUserProcesses(files)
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
