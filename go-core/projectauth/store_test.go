//go:build darwin

package projectauth

import (
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type memoryAnchor struct {
	raw []byte
}

func (m *memoryAnchor) Read() ([]byte, error) { return m.raw, nil }
func (m *memoryAnchor) Write(body []byte) error {
	m.raw = append([]byte{}, body...)
	return nil
}

func testStore(t *testing.T) (*Store, *memoryAnchor) {
	t.Helper()
	dir := t.TempDir()
	anchor := &memoryAnchor{}
	store := &Store{path: filepath.Join(dir, policyFilename), anchor: anchor}
	return store, anchor
}

func anchorRecordFrom(t *testing.T, anchor *memoryAnchor) anchorRecord {
	t.Helper()
	record, err := decodeAnchor(anchor.raw)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestStoreCommitsAtomicallyWithPendingRecovery(t *testing.T) {
	store, anchor := testStore(t)
	identity, err := CaptureRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const projectID = "30000000-0000-4000-8000-000000000082"
	document := Document{FormatVersion: FormatVersion, Epoch: policyEpoch, Revision: 17, Projects: map[string]Grant{projectID: {Root: &identity, Enabled: true, GrantVersion: 1, HistoryPolicyVersion: 1, Roles: []Role{RolePlanner}}}}
	body, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := publishPolicy(store.path, body); err != nil {
		t.Fatal(err)
	}
	record := anchorRecord{FormatVersion: 1, Epoch: policyEpoch, Revision: 17, PolicyDigest: sha256.Sum256(body), Phase: anchorPending}
	if err := store.writeAnchor(record); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.load()
	if err != nil || loaded.document.Revision != 17 || anchorRecordFrom(t, anchor).Phase != anchorCommitted {
		t.Fatalf("recover pending: %+v %v", loaded, err)
	}
	if _, err := os.Lstat(store.relatedPath(".pending")); !os.IsNotExist(err) {
		t.Fatalf("pending journal left behind: %v", err)
	}
}

func TestStoreRejectsRollbackAndSideOnlyStates(t *testing.T) {
	base := t.TempDir()
	store := &Store{path: filepath.Join(base, policyFilename), anchor: &memoryAnchor{}}
	body, err := json.MarshalIndent(Document{FormatVersion: FormatVersion, Epoch: policyEpoch, Revision: 2, Projects: map[string]Grant{}}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := publishPolicy(store.path, body); err != nil {
		t.Fatal(err)
	}
	record := anchorRecord{FormatVersion: 1, Epoch: policyEpoch, Revision: 2, PolicyDigest: sha256.Sum256(body), Phase: anchorCommitted}
	if err := store.writeAnchor(record); err != nil {
		t.Fatal(err)
	}
	if state, err := store.load(); err != nil || state.document.Revision != 2 {
		t.Fatalf("anchored load: %+v %v", state, err)
	}
	older, err := json.Marshal(Document{FormatVersion: FormatVersion, Epoch: policyEpoch, Revision: 1, Projects: map[string]Grant{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.path, older, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.load(); err != ErrAnchorMismatch {
		t.Fatalf("valid older policy was not rejected: %v", err)
	}
	if err := os.Remove(store.path); err != nil {
		t.Fatal(err)
	}
	if _, err := store.load(); err != ErrAnchorMismatch {
		t.Fatalf("missing policy accepted: %v", err)
	}
}

func TestStoreRejectsWorldReadablePolicyAndSymlink(t *testing.T) {
	base := t.TempDir()
	store := &Store{path: filepath.Join(base, policyFilename), anchor: &memoryAnchor{}}
	document := Document{FormatVersion: FormatVersion, Epoch: policyEpoch, Revision: 3, Projects: map[string]Grant{}}
	body, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.load(); err != ErrPolicyPermissions {
		t.Fatalf("wide permissions accepted: %v", err)
	}
	os.Remove(store.path)
	target := filepath.Join(base, "other.json")
	if err := os.WriteFile(target, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, store.path); err != nil {
		t.Fatal(err)
	}
	if _, err := store.load(); err != ErrPolicySymlink {
		t.Fatalf("policy symlink accepted: %v", err)
	}
}

func TestStoreRoundTripsCanonicalRustPolicy(t *testing.T) {
	store, anchor := testStore(t)
	if err := publishPolicy(store.path, []byte(rustPolicy)); err != nil {
		t.Fatal(err)
	}
	record := anchorRecord{FormatVersion: 1, Epoch: policyEpoch, Revision: 17, PolicyDigest: sha256.Sum256([]byte(rustPolicy)), Phase: anchorCommitted}
	if err := store.writeAnchor(record); err != nil {
		t.Fatal(err)
	}
	if state, err := store.load(); err != nil || state.document.Revision != 17 || len(state.document.Projects) != 1 || anchorRecordFrom(t, anchor).Epoch != policyEpoch {
		t.Fatalf("Rust policy round trip: %+v, %v", state, err)
	}
}

func TestStoreReconfirmationDiscardsUntrustedGrants(t *testing.T) {
	store, anchor := testStore(t)
	legacy := []byte(`{"format_version":1,"revision":17,"projects":{"30000000-0000-4000-8000-000000000082":{"root":null,"enabled":false,"grant_version":1,"history_capture_enabled":false,"history_policy_version":1,"roles":[]}}}`)
	if err := os.WriteFile(store.path, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.update(17, false, func(*Document) (bool, error) { return true, nil }); err != ErrAnchorMissing {
		t.Fatalf("unanchored update accepted: %v", err)
	}
	identity, err := CaptureRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const selectedProject = "30000000-0000-4000-8000-000000000083"
	document, err := store.update(17, true, func(d *Document) (bool, error) {
		if len(d.Projects) != 0 {
			t.Fatalf("old grants were carried into reconfirmation: %+v", d.Projects)
		}
		d.Projects[selectedProject] = Grant{Root: &identity, Enabled: true, GrantVersion: 1, HistoryPolicyVersion: 1, Roles: []Role{RolePlanner}}
		return true, nil
	})
	if err != nil || document.Revision != 18 || len(document.Projects) != 1 || document.Epoch == "" {
		t.Fatalf("reconfirmation: %+v %v", document, err)
	}
	if _, err := decodeAnchor(anchor.raw); err != nil {
		t.Fatalf("new anchor: %v", err)
	}
}
