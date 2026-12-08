package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sameSettings compares two Settings by their canonical document, which is the
// only equality the wire contract defines: Settings holds maps, so == does not
// even compile.
func sameSettings(t *testing.T, left, right Settings) bool {
	t.Helper()
	a, err := left.Document()
	if err != nil {
		t.Fatal(err)
	}
	b, err := right.Document()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(a)) == strings.TrimSpace(string(b))
}

// ReadOnly is the read path the top view, the redact preview and the task panel
// all use. Its contract is narrower than Load's: it never archives a damaged
// file, so opening a read-only surface cannot move the user's data. Nothing
// asserted that, and the two functions differ by exactly one side effect.
func TestReadOnlyNeverArchivesADamagedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	broken := "{ this is not json"
	if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}

	store := NewStore(dir)
	if _, err := store.ReadOnly(); err == nil {
		t.Fatal("a damaged file must be reported, not silently replaced by defaults")
	}
	if body, err := os.ReadFile(path); err != nil || string(body) != broken {
		t.Fatalf("ReadOnly must leave the damaged file in place: %q %v", body, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".broken-") {
			t.Fatalf("ReadOnly archived the file: %s", entry.Name())
		}
	}

	// The counterpart, asserted in the same fixture so the difference is not
	// hypothetical: Load does archive, and the next read is clean defaults.
	if got := store.Load(); !sameSettings(t, got, Default()) {
		t.Fatalf("Load falls back to defaults: %+v", got)
	}
	entries, err = os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	archived := ""
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".broken-") {
			archived = entry.Name()
		}
	}
	if archived == "" {
		t.Fatal("Load must archive the damaged file rather than drop it")
	}
	if body, err := os.ReadFile(filepath.Join(dir, archived)); err != nil || string(body) != broken {
		t.Fatalf("the archive must hold the original bytes: %q %v", body, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("after Load the broken path must be gone, got %v", err)
	}
}

// An empty directory string means "no settings file in this build", which is
// different from "the file is missing": one returns defaults without touching
// the disk, the other reads a path that happens not to exist yet.
func TestReadOnlySeparatesNoDirectoryFromNoFile(t *testing.T) {
	if got, err := NewStore("").ReadOnly(); err != nil || !sameSettings(t, got, Default()) {
		t.Fatalf("no directory must yield defaults without an error: %+v %v", got, err)
	}
	dir := t.TempDir()
	if got, err := NewStore(dir).ReadOnly(); err != nil || !sameSettings(t, got, Default()) {
		t.Fatalf("a missing file must yield defaults without an error: %+v %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("a read must not create the file: %v", err)
	}
}

// The empty-directory case means "this build has no settings file", not "read
// ./settings.json". The distinction only shows up when a file exists at the
// relative path, so the test creates one and requires ReadOnly to ignore it.
func TestReadOnlyEmptyDirectoryIgnoresARelativeFile(t *testing.T) {
	dir, err := os.MkdirTemp("", "settings-relative-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chdir(previous); err != nil {
			t.Fatalf("restore working directory: %v", err)
		}
	}()
	if err := os.WriteFile("settings.json", []byte(`{"appearance":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := NewStore("").ReadOnly()
	if err != nil || !sameSettings(t, got, Default()) {
		t.Fatalf("an empty directory must not read ./settings.json: appearance=%q err=%v", got.Appearance, err)
	}
}
