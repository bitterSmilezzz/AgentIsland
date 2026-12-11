package managedrun

import (
	"testing"
)

// TASK-05: the project key store. Every test that would touch the real keychain
// is guarded: the macOS keychain is the user's own, and a test that writes to it
// can raise an authorization dialog on their screen. The rules below are proven
// against a substitute store; the native backend is exercised only where the
// platform cannot prompt.

// fakeKeyStore is an in-memory store with the same create-only semantics, so the
// interface rules can be tested without a keychain.
type fakeKeyStore struct {
	keys       map[string][]byte
	createHits int
}

func newFakeKeyStore() *fakeKeyStore { return &fakeKeyStore{keys: map[string][]byte{}} }

func (f *fakeKeyStore) Create(projectID string) error {
	if _, err := accountForProject(projectID); err != nil {
		return err
	}
	if _, exists := f.keys[projectID]; exists {
		return KeyAlreadyExists
	}
	f.createHits++
	key, err := GenerateHistoryKey()
	if err != nil {
		return KeyOperationFailed
	}
	f.keys[projectID] = key
	return nil
}

func (f *fakeKeyStore) Load(projectID string) ([]byte, error) {
	if _, err := accountForProject(projectID); err != nil {
		return nil, err
	}
	key, exists := f.keys[projectID]
	if !exists {
		return nil, KeyMissing
	}
	if len(key) != HistoryKeyBytes {
		return nil, KeyInvalid
	}
	return key, nil
}

func (f *fakeKeyStore) Delete(projectID string) error {
	if _, err := accountForProject(projectID); err != nil {
		return err
	}
	if _, exists := f.keys[projectID]; !exists {
		return KeyMissing
	}
	delete(f.keys, projectID)
	return nil
}

func TestProjectKeyCreateIsCreateOnly(t *testing.T) {
	store := newFakeKeyStore()
	if err := store.Create("proj-1"); err != nil {
		t.Fatalf("first create: %v", err)
	}
	key, err := store.Load("proj-1")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	// A second create must refuse, not replace: every segment sealed with the
	// first key would become unreadable if the entry were overwritten.
	if err := store.Create("proj-1"); err != KeyAlreadyExists {
		t.Fatalf("a second create for the same project: %v", err)
	}
	after, err := store.Load("proj-1")
	if err != nil {
		t.Fatalf("load after refusal: %v", err)
	}
	if string(after) != string(key) {
		t.Fatalf("the original key must survive a refused create")
	}
	if store.createHits != 1 {
		t.Fatalf("create must run exactly once, ran %d times", store.createHits)
	}
}

func TestProjectKeyMissingIsNotReCreated(t *testing.T) {
	store := newFakeKeyStore()
	// Loading a project with no key must say "missing", not hand back a fresh one.
	// Re-creating it here would make the caller believe existing ciphertext is
	// readable with it, which it is not.
	if _, err := store.Load("proj-1"); err != KeyMissing {
		t.Fatalf("a missing key: %v", err)
	}
	if _, exists := store.keys["proj-1"]; exists {
		t.Fatalf("load must never create a key")
	}
	if store.createHits != 0 {
		t.Fatalf("load created a key %d times", store.createHits)
	}
}

func TestProjectKeyRejectsInvalidProjectIDs(t *testing.T) {
	store := newFakeKeyStore()
	long := ""
	for len(long) <= keyMaxProjectID {
		long += "x"
	}
	for _, id := range []string{"", long, "proj\x00tail"} {
		if _, err := accountForProject(id); err != KeyInvalidProjectID {
			t.Fatalf("project id %q must be refused, got %v", id, err)
		}
		if err := store.Create(id); err != KeyInvalidProjectID {
			t.Fatalf("create with %q must be refused, got %v", id, err)
		}
		if _, err := store.Load(id); err != KeyInvalidProjectID {
			t.Fatalf("load with %q must be refused, got %v", id, err)
		}
	}
}

func TestProjectKeyRejectsAKeyOfTheWrongLength(t *testing.T) {
	store := newFakeKeyStore()
	store.keys["proj-1"] = []byte("too-short")
	// A short key is not a key: it would fail every seal, and reporting it as
	// missing would send the caller off to create one over the top.
	if _, err := store.Load("proj-1"); err != KeyInvalid {
		t.Fatalf("a short stored key: %v", err)
	}
}

func TestProjectKeyDeleteReportsMissingSeparately(t *testing.T) {
	store := newFakeKeyStore()
	if err := store.Delete("proj-1"); err != KeyMissing {
		t.Fatalf("deleting a missing key: %v", err)
	}
	if err := store.Create("proj-1"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := store.Delete("proj-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := store.Load("proj-1"); err != KeyMissing {
		t.Fatalf("after delete: %v", err)
	}
}

// The refusing backend is what a pure-Go or non-darwin build runs. It cannot be
// reached at run time on this build (the native backend is compiled instead), so
// the assertion lives in a test that only exists under that build tag -- see
// historykey_refuse_test.go. A t.Skip here would be a hole: the repo requires
// zero SKIP lines, and a skipped test proves nothing about the refusing backend.

func TestProjectKeyServiceNameIsItsOwn(t *testing.T) {
	// Three services exist in this codebase: remote notification, project
	// authorization, and this one. Sharing a name would make one subsystem's key
	// readable as another's, so the value is pinned rather than left to a constant
	// that a refactor could quietly alias.
	if ManagedHistoryKeyService != "com.agentisland.managed-history.v1" {
		t.Fatalf("service name drifted: %q", ManagedHistoryKeyService)
	}
	if ManagedHistoryKeyService == "com.agentisland.remote" ||
		ManagedHistoryKeyService == "dev.agentisland.managed-run-policy" {
		t.Fatalf("the history key must not share a service with another subsystem")
	}
}

func (e KeyStoreError) code() string { return string(e) }

func TestKeyStoreErrorCodesAreStable(t *testing.T) {
	// These strings are the contract the desktop layer reports; a rename would
	// change what a user sees without changing behaviour.
	for want, err := range map[string]KeyStoreError{
		"invalid_project_id":            KeyInvalidProjectID,
		"project_key_already_exists":    KeyAlreadyExists,
		"project_key_missing":           KeyMissing,
		"project_key_invalid":           KeyInvalid,
		"project_keychain_unavailable":  KeychainUnavailable,
		"project_key_store_unsupported": KeyUnsupportedPlatform,
		"project_key_store_failed":      KeyOperationFailed,
	} {
		if err.code() != want {
			t.Fatalf("code drifted: want %q got %q", want, err.code())
		}
	}
}
