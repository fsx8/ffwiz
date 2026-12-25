package jobs

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const MaxJobLogBytes int64 = 5 << 20 // 5 MiB per job

// BoundedLog writes lines to a job's log file up to a fixed byte cap so a
// runaway ffmpeg stderr stream can never fill the disk.
type BoundedLog struct {
	mu        sync.Mutex
	f         *os.File
	written   int64
	limit     int64
	truncated bool
}

func OpenBoundedLog(path string, limit int64) (*BoundedLog, error) {
	if limit <= 0 {
		limit = MaxJobLogBytes
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	var size int64
	if fi, err := f.Stat(); err == nil {
		size = fi.Size()
	}
	return &BoundedLog{f: f, written: size, limit: limit}, nil
}

func (l *BoundedLog) WriteLine(line string) {
	if l == nil || l.f == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.truncated {
		return
	}
	entry := line + "\n"
	if l.written+int64(len(entry)) > l.limit {
		l.truncated = true
		_, _ = l.f.WriteString("\n[ffwiz: log truncated at size limit]\n")
		return
	}
	n, _ := l.f.WriteString(entry)
	l.written += int64(n)
}

func (l *BoundedLog) Printf(format string, args ...any) {
	l.WriteLine(fmt.Sprintf(format, args...))
}

func (l *BoundedLog) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.f
	l.f = nil
	return f.Close()
}
