package skillspackage

import (
	"errors"
	"path/filepath"
	"testing"
)

// platformGate is the contract for tests whose subject is the handle-relative
// file layer (openat/mkdirat, darwin and linux only).
//
// It runs before any fixture, symlink or product setup: the first product call
// is exactly what fails on a platform without the layer, so a gate placed after
// a fixture would report the failure inside the fixture instead of here.
//
// Where the layer exists it returns true without asserting anything — Linux has
// openat, so those tests must run for real there rather than pass vacuously.
// Where it does not, the probe must be refused with ErrUnsupportedPlatform; that
// refusal is asserted and false returned, so the test ends having proven
// "this platform says unsupported". Nothing is skipped: --- SKIP stays 0, because
// a skip would hide the gap the receipt exists to show.
//
// The probe owns its own temporary directory and creates nothing else, so it also
// runs where os.Symlink is refused (Windows without developer mode).
func platformGate(t *testing.T) bool {
	t.Helper()
	if fileLayerAvailable() {
		return true
	}
	_, err := NewStore(t.TempDir()).Inventory()
	if !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("this platform must report %v from its first call, got %v", ErrUnsupportedPlatform, err)
	}
	return false
}

// gateInstall is platformGate plus the second, narrower limit: install, edit and
// trash need darwin even where the file layer exists, because those operations
// were never verified on Linux.
//
// The two predicates are checked apart on purpose. Using one condition for both
// would make Linux fail here — the layer is present, the sentinel never arrives
// — and every install test would report a platform refusal it never got.
func gateInstall(t *testing.T) bool {
	t.Helper()
	if !platformGate(t) {
		return false
	}
	if installAvailable() {
		return true
	}
	_, err := NewStore(t.TempDir()).PreviewDirectory(filepath.Join(t.TempDir(), "source"), ToolCodex, 1)
	if !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("this platform must report %v from install, got %v", ErrUnsupportedPlatform, err)
	}
	return false
}

// TestPlatformRefusalIsDistinguishableFromAnUnreadableDirectory pins the contract
// the gates depend on, in both directions and on every platform.
//
// A caller must be able to tell "this platform cannot do it" apart from "this
// directory is unreadable". Both arrive as one error value, so only the sentinel
// makes them separable; if a missing home were also reported as unsupported, the
// gates above would pass vacuously and hide real unreadable-directory bugs.
func TestPlatformRefusalIsDistinguishableFromAnUnreadableDirectory(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "missing-home"))
	_, err := store.Inventory()
	if err == nil {
		t.Fatal("a missing home was reported as readable")
	}
	if !fileLayerAvailable() {
		if !errors.Is(err, ErrUnsupportedPlatform) {
			t.Fatalf("this platform must report %v, got %v", ErrUnsupportedPlatform, err)
		}
		return
	}
	if errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("an unreadable directory was reported as an unsupported platform: %v", err)
	}
}
