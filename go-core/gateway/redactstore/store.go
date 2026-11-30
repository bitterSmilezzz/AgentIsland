// Package redactstore keeps a sealed archive of placeholder-to-value mappings.
//
// The archive is a record, not an authorization to restore. The gateway has no
// authenticated conversation identity, so expanding an archived placeholder in
// a request that did not produce it could cross callers. HTTP replies are
// restored from the current request mapping only; the archive keeps the
// encrypted record for an operator or a future session-scoped feature.
//
// The mapping is the sensitive part: it is the original values in plain text.
// It is sealed with AES-GCM under a caller-supplied key before it touches the
// disk, so a reader of the state directory learns nothing without that key.
// The gateway never keeps the key itself; the desktop keeps it in the keychain
// and passes it in.
package redactstore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"agentisland.local/core/redact"
)

// FileName is the sealed mapping inside the gateway state directory.
const FileName = "redaction-map.bin"

// MaxBytes bounds the sealed file. The mapping grows with distinct values seen;
// a bound keeps a long-running gateway from turning the state directory into
// an unbounded copy of everything it ever rewrote.
const MaxBytes = 4 << 20

var (
	// ErrNoKey means the caller asked for persistence without a key. Storing
	// the mapping unsealed would put original identifiers on disk in clear.
	ErrNoKey = errors.New("redactstore: a key is required to keep a mapping")
	// ErrCorrupt means the sealed file could not be authenticated. It is not
	// repaired: the caller decides whether to start a new mapping or stop.
	ErrCorrupt = errors.New("redactstore: sealed mapping cannot be read")
)

// Store owns the mapping for one gateway state directory.
//
// Reads and writes share one mutex on purpose: the file is the only cross
// process truth, and a read that raced a write could restore an older table
// than the one being appended to.
type Store struct {
	mu   sync.Mutex
	path string
	key  []byte
	// mapping is loaded lazily and kept for the life of the process.
	mapping map[string]string
	loaded  bool
}

// Open returns a store for the state directory. An empty key means the store
// reports ErrNoKey instead of writing anything in the clear: this is a refusal,
// not a degraded mode.
func Open(dir string, key []byte) *Store {
	store := &Store{path: filepath.Join(dir, FileName)}
	if len(key) != 0 {
		store.key = append([]byte{}, key...)
	}
	return store
}

// Enabled reports whether the store has a path and a key, i.e. whether it can
// persist. A disabled store still serves restores from memory only.
func (s *Store) Enabled() bool { return s != nil && len(s.key) != 0 }

// Add records the placeholders one request produced and returns the merged
// mapping. It is called before the reply can contain a placeholder, so a
// restore that follows the same request already works from memory.
func (s *Store) Add(entries map[string]string) (map[string]string, error) {
	if s == nil || len(entries) == 0 {
		return nil, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return nil, err
	}
	changed := false
	for token, value := range entries {
		if token == "" || value == "" {
			continue
		}
		if s.mapping[token] == value {
			continue
		}
		s.mapping[token] = value
		changed = true
	}
	if changed && s.Enabled() {
		if err := s.saveLocked(); err != nil {
			return s.copiedLocked(), err
		}
	}
	return s.copiedLocked(), nil
}

// Snapshot returns the current mapping. An unreadable file is reported so the
// caller can decide: restoring from a partial table would silently leave
// placeholders in the answer.
func (s *Store) Snapshot() (map[string]string, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return nil, err
	}
	return s.copiedLocked(), nil
}

// Redactor loads the archived mapping into a redactor for inspection. It is
// not the restore path for HTTP replies: those use the current request mapping.
func (s *Store) Redactor(policies map[redact.Kind]redact.Policy) (*redact.Redactor, error) {
	r := redact.New(redact.Config{Policies: policies})
	mapping, err := s.Snapshot()
	if err != nil {
		return nil, err
	}
	r.LoadMapping(mapping)
	return r, nil
}

func (s *Store) copiedLocked() map[string]string {
	out := make(map[string]string, len(s.mapping))
	for k, v := range s.mapping {
		out[k] = v
	}
	return out
}

func (s *Store) loadLocked() error {
	if s.loaded {
		return nil
	}
	s.mapping = map[string]string{}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		s.loaded = true
		return nil
	}
	if err != nil {
		return err
	}
	if len(data) > MaxBytes {
		return fmt.Errorf("%w: larger than %d bytes", ErrCorrupt, MaxBytes)
	}
	if !s.Enabled() {
		// A file exists but this process has no key: refusing to guess is the
		// only safe answer, because a wrong table would leave placeholders in.
		return ErrNoKey
	}
	mapping, err := redact.OpenMapping(s.key, data)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	s.mapping = mapping
	s.loaded = true
	return nil
}

func (s *Store) saveLocked() error {
	sealed, err := redact.SealMapping(s.key, s.mapping)
	if err != nil {
		return err
	}
	if len(sealed) > MaxBytes {
		return fmt.Errorf("redactstore: sealed mapping exceeds %d bytes", MaxBytes)
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	staged, err := os.CreateTemp(dir, "."+FileName+".*.tmp")
	if err != nil {
		return err
	}
	name := staged.Name()
	defer os.Remove(name)
	if _, err := staged.Write(sealed); err != nil {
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
	return os.Rename(name, s.path)
}

// Fingerprint is a stable, non-reversible identifier for the mapping table.
// The ledger and the audit trail may name it; the values themselves never
// appear there.
func (s *Store) Fingerprint() (string, error) {
	mapping, err := s.Snapshot()
	if err != nil {
		return "", err
	}
	tokens := make([]string, 0, len(mapping))
	for token := range mapping {
		tokens = append(tokens, token)
	}
	sort.Strings(tokens)
	digest := sha256.Sum256([]byte(jsonTokens(tokens)))
	return hex.EncodeToString(digest[:8]), nil
}

func jsonTokens(tokens []string) string {
	data, _ := json.Marshal(tokens)
	return string(data)
}
