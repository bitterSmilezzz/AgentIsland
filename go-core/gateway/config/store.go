package config

import (
	"fmt"
	"path/filepath"
	"sync"
)

// Lock guards the config file across processes that share a state directory.
// On Windows the host package supplies LockFileEx; here we use flock via a
// small platform adapter so no caller can write concurrently.
type Lock interface {
	Lock() error
	Unlock() error
}

// Store is the sole writer of a config file. Readers may call Current without
// the lock; every mutation goes through Update, which validates first.
type Store struct {
	path string
	mu   sync.Mutex
	lock Lock
	cfg  Config
}

// NewStore loads the current config (or Default when the file is absent) and
// binds an optional cross-process lock.
func NewStore(path string, lock Lock) (*Store, error) {
	cfg, err := Load(path)
	if err != nil && !isNotExist(err) {
		return nil, err
	}
	if isNotExist(err) {
		cfg = Default()
	}
	return &Store{path: path, lock: lock, cfg: cfg}, nil
}

func (s *Store) Current() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Preview validates the candidate and returns the diff without publishing.
func (s *Store) Preview(next Config, keys KeyResolver) ([]Diff, error) {
	if err := Validate(next, keys); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return Preview(s.cfg, next), nil
}

// Update previews, (optionally backs up), and atomically publishes. A
// validation failure leaves the file and the in-memory state untouched.
func (s *Store) Update(next Config, keys KeyResolver, backup bool) ([]Diff, error) {
	diff, err := s.Preview(next, keys)
	if err != nil {
		return nil, err
	}
	if s.lock != nil {
		if err := s.lock.Lock(); err != nil {
			return nil, fmt.Errorf("config: acquire lock: %w", err)
		}
		defer s.lock.Unlock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if backup {
		// Backup is exclusive: it refuses to overwrite config.backup. That
		// refusal is right — the file is the only copy of the bytes from
		// before an earlier change — but on its own it made a second publish
		// impossible. Archiving the previous generation first keeps both
		// promises: never overwrite, never block.
		if _, err := ArchiveBackup(filepath.Dir(s.path)); err != nil {
			return nil, err
		}
		if _, err := Backup(s.path); err != nil {
			return nil, err
		}
	}
	if err := Publish(s.path, next); err != nil {
		return nil, err
	}
	s.cfg = next
	return diff, nil
}

// Migrate applies a one-way chain from an older schema to this build. Unknown
// versions are rejected and the original bytes are left untouched.
func Migrate(data []byte) ([]byte, error) {
	var head struct {
		SchemaVersion int `yaml:"schema_version"`
	}
	if err := decodeHead(data, &head); err != nil {
		return nil, err
	}
	if head.SchemaVersion == 0 {
		// Pre-version files are treated as version 1 by the chain below.
		head.SchemaVersion = 1
	}
	if head.SchemaVersion > SchemaVersion {
		return nil, fmt.Errorf("%w: %d", ErrUnsupportedSchema, head.SchemaVersion)
	}
	if head.SchemaVersion == SchemaVersion {
		return data, nil
	}
	// The chain is intentionally forward-only and explicit: each step must be
	// added here with tests. No silent field guessing.
	return nil, fmt.Errorf("%w: no migration from %d to %d", ErrUnsupportedSchema, head.SchemaVersion, SchemaVersion)
}
