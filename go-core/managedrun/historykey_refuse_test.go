//go:build !darwin || !cgo

package managedrun

// TASK-05: the refusing backend, proven where it is actually compiled.
//
// go-core/managedrun/historykey_other.go is the whole implementation of the
// project key store on a platform without a settled keychain. It is not a
// placeholder: a "key store" that silently loses a key would make every sealed
// segment unreadable while looking healthy, so the only correct answer is a
// refusal, and a refusal is what this test pins.

import "testing"

func TestProjectKeyStoreRefusesWithoutANativeKeychain(t *testing.T) {
	if _, err := (PlatformProjectKeyStore{}).Load("proj-1"); err != KeyUnsupportedPlatform {
		t.Fatalf("load must refuse, got %v", err)
	}
	if err := (PlatformProjectKeyStore{}).Create("proj-1"); err != KeyUnsupportedPlatform {
		t.Fatalf("create must refuse, got %v", err)
	}
	if err := (PlatformProjectKeyStore{}).Delete("proj-1"); err != KeyUnsupportedPlatform {
		t.Fatalf("delete must refuse, got %v", err)
	}
}
