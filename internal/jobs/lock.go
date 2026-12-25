package jobs

import "time"

// lockWait bounds how long tryLockWait outlasts a passing IsLocked probe.
const lockWait = 2 * time.Second

// tryLockWait acquires a lock nobody holds for long: IsLocked probes from
// `ffwiz status` or a TUI take it for an instant, which must not be mistaken
// for a real owner.
func tryLockWait(path string) (*FileLock, bool, error) {
	deadline := time.Now().Add(lockWait)
	for {
		lock, ok, err := TryLock(path)
		if err != nil || ok || time.Now().After(deadline) {
			return lock, ok, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}
