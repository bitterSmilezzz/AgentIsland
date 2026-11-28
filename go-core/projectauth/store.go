package projectauth

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const policyFilename = "managed-run-authorization.v1.json"

// The credential anchor is shared across Store instances in this process.
var policyAccess sync.Mutex

// Store keeps the local policy paired with its system credential anchor.
type Store struct {
	path   string
	anchor CredentialAnchor
}

// NewStore opens no files. The store uses the existing Rust policy location
// within settingsDir and the user's native Keychain on macOS.
func NewStore(settingsDir string) *Store {
	store, err := NewStoreWithAnchor(settingsDir, nativeAnchor{})
	if err != nil {
		return &Store{anchor: nativeAnchor{}}
	}
	return store
}

// NewStoreWithAnchor injects the credential store. Production callers use the
// native Keychain; tests must supply an isolated anchor.
func NewStoreWithAnchor(settingsDir string, anchor CredentialAnchor) (*Store, error) {
	if !filepath.IsAbs(settingsDir) {
		return nil, ErrPolicyIO
	}
	return &Store{path: filepath.Join(settingsDir, policyFilename), anchor: anchor}, nil
}

type policyState struct {
	document          Document
	unanchored        bool
	unanchoredEnabled map[string]bool
}

func (s *Store) relatedPath(extension string) string {
	return strings.TrimSuffix(s.path, filepath.Ext(s.path)) + extension
}

func (s *Store) load() (policyState, error) {
	return s.withLock(s.loadLocked)
}

func (s *Store) withLock(operation func() (policyState, error)) (policyState, error) {
	if s.path == "" {
		return policyState{}, ErrPolicyIO
	}
	policyAccess.Lock()
	defer policyAccess.Unlock()
	lock, err := lockPolicy(s.relatedPath(".lock"))
	if err != nil {
		return policyState{}, err
	}
	defer lock.Close()
	return operation()
}

func (s *Store) loadLocked() (policyState, error) {
	body, err := readPolicy(s.path)
	if err != nil {
		return policyState{}, err
	}
	raw, err := s.anchor.Read()
	if err != nil {
		return policyState{}, err
	}
	if raw == nil {
		if body == nil {
			return policyState{document: DefaultDocument()}, nil
		}
		document, err := decodeUnanchored(body)
		if err != nil {
			return policyState{}, err
		}
		// Keep the revision and warning status for reconfirmation.
		state := policyState{document: DefaultDocument(), unanchored: true, unanchoredEnabled: make(map[string]bool)}
		state.document.Revision = document.Revision
		for id, grant := range document.Projects {
			if grant.Enabled {
				state.unanchoredEnabled[id] = true
			}
		}
		return state, nil
	}
	record, err := decodeAnchor(raw)
	if err != nil {
		return policyState{}, err
	}
	if record.Phase == anchorPending {
		return s.recoverLocked(record, body)
	}
	document, err := record.verifyPolicy(body)
	return policyState{document: document}, err
}

func (s *Store) recoverLocked(record anchorRecord, current []byte) (policyState, error) {
	body := current
	matches := sha256.Sum256(current) == record.PolicyDigest
	journal := s.relatedPath(".pending")
	if !matches {
		var err error
		body, err = readPolicy(journal)
		if err != nil {
			return policyState{}, ErrAnchorRecovery
		}
	}
	document, err := record.verifyPolicy(body)
	if err != nil {
		return policyState{}, ErrAnchorRecovery
	}
	if !matches {
		if err := publishPolicy(s.path, body); err != nil {
			return policyState{}, err
		}
	}
	record.Phase = anchorCommitted
	if err := s.writeAnchor(record); err != nil {
		return policyState{}, err
	}
	_ = os.Remove(journal)
	return policyState{document: document}, nil
}

// update advances the revision under the same file lock used by Rust. Only
// fresh, explicit consent may set reconfirm to adopt an unanchored policy.
func (s *Store) update(expected uint64, reconfirm bool, change func(*Document) (bool, error)) (Document, error) {
	state, err := s.withLock(func() (policyState, error) {
		state, err := s.loadLocked()
		if err != nil {
			return policyState{}, err
		}
		if state.unanchored {
			if !reconfirm {
				return policyState{}, ErrAnchorMissing
			}
			// Rust adopts only the newly confirmed project, never old grants.
			revision := state.document.Revision
			state.document = DefaultDocument()
			state.document.Revision = revision
		}
		if state.document.Revision != expected {
			return policyState{}, ErrChanged
		}
		document := state.document
		changed, err := change(&document)
		if err != nil || !changed {
			return state, err
		}
		if document.Revision == ^uint64(0) {
			return policyState{}, ErrPolicyVersion
		}
		if document.Epoch == "" {
			document.Epoch, err = newEpoch()
			if err != nil {
				return policyState{}, err
			}
		}
		document.Revision++
		if err := s.commitLocked(document); err != nil {
			return policyState{}, err
		}
		return policyState{document: document}, nil
	})
	return state.document, err
}

func (s *Store) commitLocked(document Document) error {
	body, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return ErrCorrupt
	}
	if len(body) > maxPolicyBytes {
		return ErrPolicyCapacity
	}
	if _, err := Decode(body, false); err != nil {
		return err
	}
	record := anchorRecord{
		FormatVersion: anchorFormatVersion,
		Epoch:         document.Epoch,
		Revision:      document.Revision,
		PolicyDigest:  sha256.Sum256(body),
		Phase:         anchorPending,
	}
	journal := s.relatedPath(".pending")
	if err := publishPolicy(journal, body); err != nil {
		return err
	}
	if err := s.writeAnchor(record); err != nil {
		return err
	}
	if err := publishPolicy(s.path, body); err != nil {
		return err
	}
	record.Phase = anchorCommitted
	if err := s.writeAnchor(record); err != nil {
		return err
	}
	_ = os.Remove(journal)
	return nil
}

func (s *Store) writeAnchor(record anchorRecord) error {
	body, err := json.Marshal(record)
	if err != nil {
		return ErrAnchorMismatch
	}
	if err := s.anchor.Write(body); err != nil {
		return err
	}
	actual, err := s.anchor.Read()
	if err != nil {
		return err
	}
	if !bytes.Equal(actual, body) {
		return ErrAnchorMismatch
	}
	return nil
}

func newEpoch() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", ErrPolicyIO
	}
	value[6] = value[6]&0x0f | 0x40
	value[8] = value[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", value[:4], value[4:6], value[6:8], value[8:10], value[10:]), nil
}
