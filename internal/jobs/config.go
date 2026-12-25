package jobs

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// ConfigPath returns the path to config.json.
func ConfigPath() string {
	return filepath.Join(ConfigDir(), "config.json")
}

// LoadConfig reads the user config file, returning defaults when missing or unreadable.
func LoadConfig() Config {
	return LoadConfigFrom(ConfigPath())
}

// LoadConfigFrom reads config from an explicit path.
func LoadConfigFrom(path string) Config {
	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return DefaultConfig()
	}
	cfg.Concurrency = clampConcurrency(cfg.Concurrency)
	return cfg
}

// SaveConfig writes cfg atomically to ConfigPath().
func SaveConfig(cfg Config) error {
	return SaveConfigTo(ConfigPath(), cfg)
}

// SaveConfigTo writes cfg atomically to path.
func SaveConfigTo(path string, cfg Config) error {
	cfg.Concurrency = clampConcurrency(cfg.Concurrency)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return AtomicWriteFile(path, data, 0o600)
}

func clampConcurrency(n int) int { return min(max(n, 1), MaxConcurrency) }

// IsNotExist reports whether err is os.ErrNotExist.
func IsNotExist(err error) bool {
	return errors.Is(err, os.ErrNotExist)
}
