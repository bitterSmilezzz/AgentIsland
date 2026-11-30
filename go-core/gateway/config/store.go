package config

import (
	"errors"
	"fmt"
	"os"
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

// Update validates and publishes the candidate, optionally backing up the
// previous file. Updates derive their diff from disk while holding the lock.
func (s *Store) Update(next Config, keys KeyResolver, backup bool) ([]Diff, error) {
	changes, _, err := s.update(next, keys, backup, nil)
	return changes, err
}

// UpdateWithAudit publishes under the same lock as its backup and audit append.
// An audit error is returned separately once the configuration is on disk.
func (s *Store) UpdateWithAudit(next Config, keys KeyResolver, record AuditRecord) (changes []Diff, auditErr, err error) {
	return s.update(next, keys, true, &record)
}

func (s *Store) update(next Config, keys KeyResolver, backup bool, audit *AuditRecord) ([]Diff, error, error) {
	if err := Validate(next, keys); err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock != nil {
		if err := s.lock.Lock(); err != nil {
			return nil, nil, fmt.Errorf("config: acquire lock: %w", err)
		}
		defer s.lock.Unlock()
	}

	data, err := os.ReadFile(s.path)
	current := Default()
	switch {
	case err == nil:
		current, err = Decode(data)
		if err != nil {
			return nil, nil, err
		}
	case backup || !errors.Is(err, os.ErrNotExist):
		return nil, nil, err
	}
	changes := Preview(current, next)
	var backupName string
	var expired []string
	if backup {
		backupName, expired, err = createBackup(s.path, data)
		if err != nil {
			return nil, nil, err
		}
	}
	if err := Publish(s.path, next); err != nil {
		return nil, nil, err
	}
	s.cfg = next

	var auditErr error
	if audit != nil && len(changes) != 0 {
		audit.Diff = changes
		audit.Backup = backupName
		auditErr = AppendAudit(AuditPathFor(s.path), *audit)
	}
	if auditErr == nil {
		for _, name := range expired {
			_ = os.Remove(filepath.Join(filepath.Dir(s.path), name))
		}
	}
	return changes, auditErr, nil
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
