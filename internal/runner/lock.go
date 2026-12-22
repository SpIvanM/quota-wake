package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// DefaultLockStaleAfter is the age after which an abandoned lockfile can be reclaimed.
const DefaultLockStaleAfter = 30 * time.Minute

// ErrLocked is returned when another quota-wake run holds the lockfile.
var ErrLocked = errors.New("runner: another instance is already running")

type lockPayload struct {
	PID       int       `json:"pid"`
	CreatedAt time.Time `json:"created_at"`
}

// FileLock is a portable O_EXCL lockfile supporting stale-lock recovery.
type FileLock struct {
	path       string
	staleAfter time.Duration
	now        func() time.Time
}

// NewFileLock creates a FileLock at path.
func NewFileLock(path string, staleAfter time.Duration) *FileLock {
	if staleAfter <= 0 {
		staleAfter = DefaultLockStaleAfter
	}
	return &FileLock{
		path:       path,
		staleAfter: staleAfter,
		now:        func() time.Time { return time.Now().UTC() },
	}
}

// Acquire attempts to acquire the lockfile, reclaiming it only if older than staleAfter.
func (l *FileLock) Acquire() (func(), error) {
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return nil, fmt.Errorf("runner: create lock dir: %w", err)
	}

	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(l.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			payload, mErr := json.Marshal(lockPayload{
				PID:       os.Getpid(),
				CreatedAt: l.now().UTC(),
			})
			if mErr == nil {
				_, _ = f.Write(payload)
			}
			_ = f.Close()
			return func() { _ = os.Remove(l.path) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("runner: acquire lock %s: %w", l.path, err)
		}
		if attempt == 0 && l.isStale() {
			_ = os.Remove(l.path)
			continue
		}
		return nil, ErrLocked
	}
	return nil, ErrLocked
}

func (l *FileLock) isStale() bool {
	data, err := os.ReadFile(l.path)
	if err != nil {
		return false
	}
	var p lockPayload
	if err := json.Unmarshal(data, &p); err != nil || p.CreatedAt.IsZero() {
		info, statErr := os.Stat(l.path)
		if statErr != nil {
			return false
		}
		return l.now().Sub(info.ModTime()) >= l.staleAfter
	}
	return l.now().Sub(p.CreatedAt) >= l.staleAfter
}
