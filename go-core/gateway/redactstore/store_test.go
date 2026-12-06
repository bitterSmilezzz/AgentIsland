package redactstore

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agentisland.local/core/redact"
)

const samplePhone = "synthetic-value-1"

// TestMappingSurvivesANewProcess is the whole reason this package exists: the
// redactor that rewrote the request is gone by the time the reply arrives, and
// a process restart must not strand a client holding placeholders.
func TestMappingSurvivesANewProcess(t *testing.T) {
	dir := t.TempDir()
	key := []byte("test-key")
	writer := Open(dir, key)
	mapping, err := writer.Add(map[string]string{"[[PHONE_1]]": samplePhone})
	if err != nil || mapping["[[PHONE_1]]"] != samplePhone {
		t.Fatalf("add: %+v, %v", mapping, err)
	}

	reader := Open(dir, key)
	loaded, err := reader.Snapshot()
	if err != nil || loaded["[[PHONE_1]]"] != samplePhone {
		t.Fatalf("a new store must read the mapping back: %+v, %v", loaded, err)
	}
	// The redactor built from the store restores the original value.
	r, err := reader.Redactor(redact.DefaultPolicies())
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Restore("电话 [[PHONE_1]]"); got != "电话 "+samplePhone {
		t.Fatalf("restore: %q", got)
	}
}

// TestSealedFileHoldsNoPlaintext is the security property: the state directory
// is not a plaintext copy of everything the gateway ever redacted.
func TestSealedFileHoldsNoPlaintext(t *testing.T) {
	dir := t.TempDir()
	store := Open(dir, []byte("test-key"))
	if _, err := store.Add(map[string]string{"[[PHONE_1]]": samplePhone}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		t.Fatal("nothing was written")
	}
	for _, plain := range []string{samplePhone, "PHONE_1"} {
		if bytesContain(data, plain) {
			t.Fatalf("the sealed file contains %q in clear", plain)
		}
	}
}

func bytesContain(haystack []byte, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if string(haystack[i:i+len(needle)]) == needle {
			return true
		}
	}
	return false
}

// TestNoKeyIsARefusal keeps the failure closed: an unkeyed store must not write
// originals, and a store that finds a sealed file without a key must not guess.
func TestNoKeyIsARefusal(t *testing.T) {
	dir := t.TempDir()
	unkeyed := Open(dir, nil)
	if unkeyed.Enabled() {
		t.Fatal("a store without a key must not report itself as persisting")
	}
	if _, err := unkeyed.Add(map[string]string{"[[PHONE_1]]": samplePhone}); err != nil {
		t.Fatalf("in-memory add must still work: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an unkeyed store wrote a file: %v", err)
	}

	// A sealed file that this process cannot open is an error, never an empty
	// table: an empty table would silently leave placeholders in the reply.
	keyed := Open(dir, []byte("test-key"))
	if _, err := keyed.Add(map[string]string{"[[PHONE_1]]": samplePhone}); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, nil).Snapshot(); !errors.Is(err, ErrNoKey) {
		t.Fatalf("reading a sealed file without a key: %v", err)
	}
}

// TestWrongKeyFailsClosed pins that a tampered or foreign file is reported,
// not partially restored.
func TestWrongKeyFailsClosed(t *testing.T) {
	dir := t.TempDir()
	if _, err := Open(dir, []byte("right-key")).Add(map[string]string{"[[PHONE_1]]": samplePhone}); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, []byte("wrong-key")).Snapshot(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("a wrong key must fail closed: %v", err)
	}
}

// TestAddIsIdempotentAndKeepsBothDirections pins that re-adding the same token
// does not rewrite the file, and a second token is appended rather than
// replacing the first.
func TestAddIsIdempotentAndKeepsBothDirections(t *testing.T) {
	dir := t.TempDir()
	store := Open(dir, []byte("test-key"))
	if _, err := store.Add(map[string]string{"[[PHONE_1]]": samplePhone}); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(dir, FileName)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Add(map[string]string{"[[PHONE_1]]": samplePhone}); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("a repeated add rewrote the file")
	}
	mapping, err := store.Add(map[string]string{"[[EMAIL_1]]": "user" + "@" + "example.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	if mapping["[[PHONE_1]]"] != samplePhone || mapping["[[EMAIL_1]]"] != "user"+"@"+"example.invalid" {
		t.Fatalf("the second token replaced the first: %+v", mapping)
	}
}

// TestFingerprintNamesTheTableWithoutValues keeps the audit trail able to name
// the mapping without carrying any of its values.
func TestFingerprintNamesTheTableWithoutValues(t *testing.T) {
	store := Open("", nil)
	if _, err := store.Add(map[string]string{"[[PHONE_1]]": samplePhone}); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := store.Fingerprint()
	if err != nil || fingerprint == "" {
		t.Fatalf("fingerprint: %q, %v", fingerprint, err)
	}
	for _, plain := range []string{samplePhone, "PHONE_1"} {
		if bytesContain([]byte(fingerprint), plain) {
			t.Fatalf("the fingerprint contains %q", plain)
		}
	}
}

// TestEarlierMappingSurvivesAFailedWrite pins the atomic publication: a write
// that fails halfway must leave the previous sealed file intact. A truncated
// file would authenticate as corrupt and lock every reply out of its restore.
func TestEarlierMappingSurvivesAFailedWrite(t *testing.T) {
	dir := t.TempDir()
	key := []byte("test-key")
	store := Open(dir, key)
	if _, err := store.Add(map[string]string{"[[PHONE_1]]": samplePhone}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, FileName)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Make the directory read-only so the staged file cannot be published. The
	// old entry must still be readable afterwards.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	_, addErr := store.Add(map[string]string{"[[EMAIL_1]]": "user" + "@" + "example.invalid"})
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if addErr == nil {
		t.Skip("the write succeeded; this platform did not enforce the mode")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the previous mapping was lost: %v", err)
	}
	if string(after) != string(before) {
		t.Fatal("a failed write changed the sealed file")
	}
	loaded, err := Open(dir, key).Snapshot()
	if err != nil || loaded["[[PHONE_1]]"] != samplePhone {
		t.Fatalf("the previous mapping no longer restores: %+v, %v", loaded, err)
	}
}

// TestMappingDirectoryIsPrivateToTheUser pins the boundary the sealed bytes
// cannot provide on their own. The mapping is encrypted, but the directory
// that holds it is what decides who may read, copy or replace the file:
// widening it to 0o755 left every existing test green, so nothing was guarding
// the one permission that makes the encryption worth anything locally.
func TestMappingDirectoryIsPrivateToTheUser(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "redact")
	store := Open(dir, []byte("test-key"))
	if _, err := store.Add(map[string]string{"[[EMAIL_1]]": "synthetic-value-1"}); err != nil {
		t.Fatalf("add: %v", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("the store must create its directory: %v", err)
	}
	// The store runs on POSIX and Windows; only POSIX carries group/other bits,
	// so the assertion is limited to the platforms where the mode means something.
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("the mapping directory must not be readable by group or other: %v", info.Mode().Perm())
	}
	mapping, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatalf("the sealed file must exist: %v", err)
	}
	if runtime.GOOS != "windows" && mapping.Mode().Perm()&0o077 != 0 {
		t.Fatalf("the sealed mapping must not be readable by group or other: %v", mapping.Mode().Perm())
	}
}

// TestOversizedSealedMappingIsRefused pins the other bound in saveLocked. The
// sealed bytes are already unreadable to an attacker, so a size limit is not a
// privacy control — it is what keeps a runaway mapping from writing a file the
// rest of the system cannot load. Removing the check left every test here green,
// which is why it needs its own case.
func TestOversizedSealedMappingIsRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "redact")
	store := Open(dir, []byte("test-key"))
	// One entry whose sealed form cannot fit: the limit is on the sealed bytes,
	// so the fixture only has to be large enough to cross it, not exactly sized.
	value := strings.Repeat("x", MaxBytes)
	entries := map[string]string{"[[HUGE_1]]": value}
	if _, err := store.Add(entries); err == nil {
		t.Fatal("a sealed mapping over MaxBytes must be refused, not written")
	}
	// And nothing was published: a refused save must not leave a half-written file
	// the next process would read as the whole mapping.
	if _, err := os.Stat(filepath.Join(dir, FileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused save must not publish a file")
	}
}
