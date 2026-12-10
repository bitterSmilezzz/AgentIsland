// Package alertstate keeps which alert windows have already been reported.
//
// One CLI run is one process, so the notifier's own throttle map is empty at
// every start. Without a file, a cron entry that evaluates every minute would
// re-send the same condition every minute. This package is that file: a small
// record of the windows already handled, written atomically and bounded.
package alertstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const (
	// Version travels with the file. Readers reject unknown versions instead of
	// guessing the shape.
	Version = 1
	// FileName is the state file inside the gateway state directory.
	FileName = "alert-state.json"
	// MaxHandled bounds the record. Beyond it the oldest window is dropped:
	// windows expire anyway, so an unbounded file would only be a leak.
	MaxHandled = 64
	// LockName is the exclusive lock one run holds while deciding and sending.
	LockName = "alert-state.lock"
	// StaleLock is how long a lock may sit before it is treated as abandoned.
	StaleLock = 5 * time.Minute
)

var ErrUnknownVersion = errors.New("alertstate: unknown version")

// Handle is one window that was already reported.
type Handle struct {
	Rule          string `json:"rule"`
	WindowStartMS int64  `json:"window_start_ms"`
	AtMS          int64  `json:"at_ms"`
}

func key(rule string, windowStartMS int64) string {
	return fmt.Sprintf("%s|%d", rule, windowStartMS)
}

// State is the set of handled windows.
type State struct {
	Version int
	Handled []Handle
}

// Has reports whether that rule's window was already reported.
func (s State) Has(rule string, windowStartMS int64) bool {
	for _, handle := range s.Handled {
		if handle.Rule == rule && handle.WindowStartMS == windowStartMS {
			return true
		}
	}
	return false
}

// Add records a window. A repeat is a no-op, so a caller never has to check
// first and then race itself.
func (s *State) Add(rule string, windowStartMS, atMS int64) {
	if s.Has(rule, windowStartMS) {
		return
	}
	s.Handled = append(s.Handled, Handle{Rule: rule, WindowStartMS: windowStartMS, AtMS: atMS})
	if len(s.Handled) > MaxHandled {
		s.Handled = append(s.Handled[:0:0], s.Handled[len(s.Handled)-MaxHandled:]...)
	}
}

// Remove forgets a window, so a later run may report it again. It exists for
// one case: a send that failed. A failed send must not consume the window.
func (s *State) Remove(rule string, windowStartMS int64) {
	kept := s.Handled[:0]
	for _, handle := range s.Handled {
		if handle.Rule == rule && handle.WindowStartMS == windowStartMS {
			continue
		}
		kept = append(kept, handle)
	}
	s.Handled = kept
}

// Load reads the state directory. A missing file is an empty state, not an
// error: the first run has nothing behind it. A corrupt or future file is an
// error, and its bytes are left untouched.
func Load(dir string) (State, error) {
	path := filepath.Join(dir, FileName)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return State{Version: Version}, nil
	}

	if err != nil {
		return State{}, err
	}
	var parsed struct {
		Version int      `json:"version"`
		Handled []Handle `json:"handled"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return State{}, fmt.Errorf("alertstate: %s is not readable: %w", FileName, err)
	}
	if parsed.Version != Version {
		return State{}, fmt.Errorf("%w: %d in %s", ErrUnknownVersion, parsed.Version, FileName)
	}
	return State{Version: Version, Handled: parsed.Handled}, nil
}

// Save publishes the file atomically. A half-written state file would read as
// "nothing was reported", which is the opposite of what it is for.
func (s State) Save(dir string, now time.Time) error {
	sort.SliceStable(s.Handled, func(i, j int) bool { return s.Handled[i].AtMS < s.Handled[j].AtMS })
	if len(s.Handled) > MaxHandled {
		s.Handled = s.Handled[len(s.Handled)-MaxHandled:]
	}
	body, err := json.MarshalIndent(struct {
		Version int      `json:"version"`
		Handled []Handle `json:"handled"`
	}{Version: Version, Handled: s.Handled}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	staged, err := os.CreateTemp(dir, "."+FileName+".*.tmp")
	if err != nil {
		return err
	}
	name := staged.Name()
	defer os.Remove(name)
	if _, err := staged.Write(append(body, '\n')); err != nil {
		staged.Close()
		return err
	}
	if err := staged.Sync(); err != nil {
		staged.Close()
		return err
	}
	if err := staged.Close(); err != nil {
		return err
	}
	_ = now
	return os.Rename(name, filepath.Join(dir, FileName))
}

// Lock is the exclusive right to decide and send for this state directory.
type Lock struct {
	path string
}

// Acquire takes the lock. held is true when another run already owns it and
// has not gone stale; the caller then reports quietly instead of sending a
// second copy of the same alert.
func Acquire(dir string, now time.Time) (*Lock, bool, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, err
	}
	path := filepath.Join(dir, LockName)
	for attempt := 0; attempt < 2; attempt++ {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			if _, writeErr := fmt.Fprintf(file, "%d %d\n", os.Getpid(), now.UnixMilli()); writeErr != nil {
				file.Close()
				os.Remove(path)
				return nil, false, writeErr
			}
			if closeErr := file.Close(); closeErr != nil {
				os.Remove(path)
				return nil, false, closeErr
			}
			return &Lock{path: path}, false, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, false, err
		}
		// A killed run leaves the lock behind, and its process id means nothing
		// afterwards. Age is the only honest test, so a stale lock is cleared
		// once and the attempt repeated.
		info, statErr := os.Stat(path)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				continue
			}
			return nil, false, statErr
		}
		// Age is measured against the file's own modification time and the real
		// clock, not the caller's injected reference: callers legitimately pass a
		// synthetic "now" to test windows, and that must not look like a lock
		// younger than the file. A wall clock that moved backwards makes the age
		// negative and would otherwise never clear a killed run's lock.
		if age := time.Since(info.ModTime()); age < 0 || age > StaleLock {
			os.Remove(path)
			continue
		}
		return nil, true, nil
	}
	return nil, true, nil
}

// Release removes the lock. A stale lock left by a killed run is cleared by
// the next Acquire instead.
func (l *Lock) Release() {
	if l != nil {
		os.Remove(l.path)
	}
}
