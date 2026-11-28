package skillspackage

import (
	"os"
	"path/filepath"
	"testing"
)

// An empty destination is exactly what a plain rename would replace; only
// RENAME_EXCL refuses it, and a refusal must leave both trees untouched.
func TestAtomicPublishRefusesAnEmptyExistingDestination(t *testing.T) {
	home := t.TempDir()
	from, err := openDirectory(home)
	if err != nil {
		t.Fatal(err)
	}
	defer from.Close()
	putFile(t, filepath.Join(home, "source", "keep.txt"), "source", 0o600)
	to, err := openDirectory(home)
	if err != nil {
		t.Fatal(err)
	}
	defer to.Close()
	if err := os.Mkdir(filepath.Join(home, "destination"), 0o700); err != nil {
		t.Fatal(err)
	}
	err = publishDirectory(from, "source", to, "destination", false)
	if err == nil {
		t.Fatal("publishing over an existing destination must be refused")
	}
	entries, readErr := os.ReadDir(filepath.Join(home, "destination"))
	if readErr != nil || len(entries) != 0 {
		t.Fatalf("destination changed on refusal: %v (%v)", entries, readErr)
	}
	if body, readErr := os.ReadFile(filepath.Join(home, "source", "keep.txt")); readErr != nil || string(body) != "source" {
		t.Fatalf("source moved on refusal: %q (%v)", body, readErr)
	}
}
