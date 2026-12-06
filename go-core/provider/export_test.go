package provider

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// exportSeedProfiles is the smallest bundle that ListChecked accepts.
const exportSeedProfiles = `[{"id":"existing","name":"ExistingName","model":"m0","provider_id":"p0","provider_name":"P0","base_url":"http://127.0.0.1:1/v1","env_key":"K","wire_api":"responses"}]`

func mustWriteExportSeed(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(exportSeedProfiles), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, t.TempDir()
}

// The file name is create-new only. A colliding timestamp must fail instead of
// overwriting a file we did not write, and the previous bytes must survive.
func TestExportToFileRefusesToOverwrite(t *testing.T) {
	dir, out := mustWriteExportSeed(t)
	path, err := ExportToFile(dir, out, 1700000000000)
	if err != nil {
		t.Fatalf("first export: %v", err)
	}
	if filepath.Base(path) != "agentisland-profiles-1700000000000.json" {
		t.Fatalf("unexpected file name %q", filepath.Base(path))
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(first), "ExistingName") {
		t.Fatalf("exported bundle does not carry the profile: %s", first)
	}

	if _, err := ExportToFile(dir, out, 1700000000000); err == nil {
		t.Fatal("a colliding timestamp must fail rather than overwrite")
	}
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(second) != string(first) {
		t.Fatalf("the refused export changed the existing file\n--- before ---\n%s\n--- after ---\n%s", first, second)
	}
}

// A missing tier is "no profiles yet", per ListChecked, so the export succeeds
// with an empty bundle. A damaged tier is the failing case: it must be
// reported, and no file may be left behind.
func TestExportDistinguishesAMissingTierFromADamagedOne(t *testing.T) {
	missing := t.TempDir()
	out := t.TempDir()
	path, err := ExportToFile(missing, out, 1700000000000)
	if err != nil {
		t.Fatalf("a missing tier is not an error: %v", err)
	}
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(text), `"profiles": []`) {
		t.Fatalf("an empty tier must export an empty bundle, got %s", text)
	}

	damaged := t.TempDir()
	if err := os.WriteFile(filepath.Join(damaged, "profiles.json"), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	brokenOut := t.TempDir()
	if _, err := ExportToFile(damaged, brokenOut, 1700000000000); err == nil {
		t.Fatal("a damaged tier must fail the export rather than export nothing")
	}
	entries, err := os.ReadDir(brokenOut)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("a failed export must not leave a file, found %d", len(entries))
	}
}

// The container is ciphertext only: it must not carry the profile names, and
// it must open again with the same passphrase.
func TestEncryptedExportCarriesNoPlaintext(t *testing.T) {
	dir, out := mustWriteExportSeed(t)
	path, err := ExportEncryptedToFile(dir, out, 1700000000000, "correct horse battery")
	if err != nil {
		t.Fatalf("encrypted export: %v", err)
	}
	if filepath.Base(path) != "agentisland-profiles-1700000000000.aibk" {
		t.Fatalf("unexpected file name %q", filepath.Base(path))
	}
	container, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(container) <= backupHeaderLen {
		t.Fatalf("container is only %d bytes", len(container))
	}
	if !strings.HasPrefix(string(container), backupMagic) {
		t.Fatalf("container does not start with %q", backupMagic)
	}
	if strings.Contains(string(container), "ExistingName") {
		t.Fatal("the sealed container leaks a plaintext profile name")
	}
	if strings.Contains(string(container), "correct horse battery") {
		t.Fatal("the sealed container leaks the passphrase")
	}

	preview, text, err := PreviewEncryptedImport(dir, container, "correct horse battery")
	if err != nil {
		t.Fatalf("preview with the right passphrase: %v", err)
	}
	want, err := ExportBundle(dir)
	if err != nil {
		t.Fatalf("export bundle: %v", err)
	}
	if text != want {
		t.Fatalf("decrypted bundle is not the exported one\n--- got ---\n%s\n--- want ---\n%s", text, want)
	}
	if preview.Revision == "" {
		t.Fatal("preview must carry the CAS revision of the tier")
	}
}

// A wrong passphrase must fail loudly. Returning partial plaintext would
// convince the user a broken backup is good.
func TestEncryptedImportRefusesAWrongPassphrase(t *testing.T) {
	dir, out := mustWriteExportSeed(t)
	path, err := ExportEncryptedToFile(dir, out, 1700000000000, "right passphrase")
	if err != nil {
		t.Fatalf("encrypted export: %v", err)
	}
	container, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	preview, text, err := PreviewEncryptedImport(dir, container, "wrong passphrase")
	if err == nil {
		t.Fatal("a wrong passphrase must be reported")
	}
	// The rejection must name the passphrase, not a bundle-whitelist failure:
	// a user who mistyped the passphrase must not be told the file is wrong.
	var backup BackupError
	if !errors.As(err, &backup) || backup.Code != "decrypt_failed" {
		t.Fatalf("a wrong passphrase must report decrypt_failed, got %v", err)
	}
	if text != "" {
		t.Fatalf("a wrong passphrase must not yield plaintext, got %q", text)
	}
	if len(preview.Added) != 0 || preview.Revision != "" {
		t.Fatalf("a wrong passphrase must not yield a preview: %+v", preview)
	}
}
