package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRestoreConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	codex := filepath.Join(dir, ".codex")
	store := filepath.Join(dir, "providers")
	backups := filepath.Join(store, "backups")
	for _, path := range []string{codex, backups} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(codex, "config.toml")
	current := "model = " + `"current"` + "\nmodel_provider = " + `"p"` + "\n"
	candidate := "model = " + `"restored"` + "\nmodel_provider = " + `"p"` + "\n"
	if err := os.WriteFile(target, []byte(current), 0o600); err != nil {
		t.Fatal(err)
	}
	backupName := "config-123.toml"
	if err := os.WriteFile(filepath.Join(backups, backupName), []byte(candidate), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, "applied.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := RestoreConfig(target, store, backupName, ConfigRevision(current), ConfigRevision(candidate), 999)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if result.BackupName != "config-999.toml" || result.ConfigPath != target || result.RecordWarning != nil {
		t.Fatalf("result: %+v", result)
	}
	finalBytes, err := os.ReadFile(target)
	if err != nil || string(finalBytes) != candidate {
		t.Fatalf("target: %q %v", finalBytes, err)
	}
	preBytes, err := os.ReadFile(filepath.Join(backups, "config-999.toml"))
	if err != nil || string(preBytes) != current {
		t.Fatalf("pre-restore backup: %q %v", preBytes, err)
	}
	if _, err := os.Stat(filepath.Join(store, "applied.json")); !os.IsNotExist(err) {
		t.Fatalf("receipt survived: %v", err)
	}
}

func TestRestoreRefusesStaleRevisionSymlinkAndForeignTarget(t *testing.T) {
	dir := t.TempDir()
	codex := filepath.Join(dir, ".codex")
	store := filepath.Join(dir, "providers")
	backups := filepath.Join(store, "backups")
	for _, path := range []string{codex, backups} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(codex, "config.toml")
	current := "model = " + `"current"` + "\n"
	if err := os.WriteFile(target, []byte(current), 0o600); err != nil {
		t.Fatal(err)
	}
	name := "config-123.toml"
	if err := os.WriteFile(filepath.Join(backups, name), []byte("model = "+`"backup"`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreConfig(target, store, name, "stale", "also-stale", 1); err == nil || !strings.Contains(err.Error(), "已变化") {
		t.Fatalf("stale revisions accepted: %v", err)
	}
	if unchanged, _ := os.ReadFile(target); string(unchanged) != current {
		t.Fatalf("stale restore changed target: %q", unchanged)
	}
	if _, err := RestoreConfig(filepath.Join(dir, "elsewhere.toml"), store, name, ConfigRevision(current), ConfigRevision("model = "+`"backup"`+"\n"), 1); err == nil || !strings.Contains(err.Error(), "非 Codex") {
		t.Fatalf("foreign target accepted: %v", err)
	}
	link := filepath.Join(backups, "config-124.toml")
	if err := os.Symlink(filepath.Join(backups, name), link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := ReadBackup(backups, "config-124.toml"); err == nil || !strings.Contains(err.Error(), "软链") {
		t.Fatalf("symlink backup accepted: %v", err)
	}
}
