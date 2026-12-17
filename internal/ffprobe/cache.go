package ffprobe

import (
	"context"
	"os"
	"path/filepath"
	"sync"
)

// KeyframeOffsetProber is an optional extension of Prober that lets callers
// who already ran Probe pass the known container start_time, avoiding a
// redundant format=start_time ffprobe invocation.
type KeyframeOffsetProber interface {
	Prober
	KeyframesWithStartTime(ctx context.Context, path string, startSec, startTime float64) ([]float64, error)
}

type probeCacheKey struct {
	absPath string
	size    int64
	modNano int64
}

type cachedProber struct {
	base  Prober
	mu    sync.RWMutex
	cache map[probeCacheKey]*ProbeResult
}

// NewCached wraps base with an in-memory ProbeResult cache keyed by
// (absolute path, file size, modification time). Modifying or replacing a
// file on disk automatically invalidates its entry on the next Probe call.
func NewCached(base Prober) Prober {
	if base == nil {
		return nil
	}
	return &cachedProber{
		base:  base,
		cache: make(map[probeCacheKey]*ProbeResult),
	}
}

func statCacheKey(path string) (probeCacheKey, bool) {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return probeCacheKey{}, false
	}
	abs := path
	if a, err := filepath.Abs(path); err == nil {
		abs = a
	}
	return probeCacheKey{
		absPath: abs,
		size:    fi.Size(),
		modNano: fi.ModTime().UnixNano(),
	}, true
}

func (c *cachedProber) Probe(ctx context.Context, path string) (*ProbeResult, error) {
	key, canCache := statCacheKey(path)
	if canCache {
		c.mu.RLock()
		if res, ok := c.cache[key]; ok {
			c.mu.RUnlock()
			return res, nil
		}
		c.mu.RUnlock()
	}

	res, err := c.base.Probe(ctx, path)
	if err != nil || res == nil {
		return res, err
	}

	if canCache {
		c.mu.Lock()
		c.cache[key] = res
		c.mu.Unlock()
	}
	return res, nil
}

func (c *cachedProber) HasAudio(ctx context.Context, path string) (bool, error) {
	res, err := c.Probe(ctx, path)
	if err != nil {
		return false, err
	}
	return res.HasAudio(), nil
}

func (c *cachedProber) Keyframes(ctx context.Context, path string, startSec float64) ([]float64, error) {
	// If this file is already cached, reuse its start_time to skip the
	// extra formatStartTime ffprobe subprocess when startSec > 0.
	if startSec > 0 {
		if kp, ok := c.base.(KeyframeOffsetProber); ok {
			if key, ok := statCacheKey(path); ok {
				c.mu.RLock()
				res, hit := c.cache[key]
				c.mu.RUnlock()
				if hit && res != nil {
					if st, ok := parseStartTime(res.Format.StartTime); ok {
						return kp.KeyframesWithStartTime(ctx, path, startSec, st)
					}
				}
			}
		}
	}
	return c.base.Keyframes(ctx, path, startSec)
}

func (c *cachedProber) KeyframesWithStartTime(ctx context.Context, path string, startSec, startTime float64) ([]float64, error) {
	if kp, ok := c.base.(KeyframeOffsetProber); ok {
		return kp.KeyframesWithStartTime(ctx, path, startSec, startTime)
	}
	return c.base.Keyframes(ctx, path, startSec)
}
