package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// codexFixture writes a Codex-shaped config under a temporary home so the loop
// runs against real bytes without touching the user's own files.
func codexFixture(t *testing.T) (home, target string) {
	t.Helper()
	home = t.TempDir()
	target = filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	original := "# keep this comment\nmodel = \"old\"\nmodel_provider = \"old-provider\"\n\n[model_providers.old-provider]\nname = \"old\"\nbase_url = \"https://old.example.com/v1\"\n"
	if err := os.WriteFile(target, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	return home, target
}

func adapterProfile() CodexProfile {
	return CodexProfile{
		ID: "p1", Name: "tier", Model: "new-model", ProviderID: "new-provider",
		ProviderName: "new", BaseURL: "https://new.example.com/v1",
		EnvKey: "NEW_KEY", WireAPI: "responses",
	}
}

// TestAdapterApplyAndRestoreCloseTheLoop is the acceptance shape the plan asks
// for: connect, change a field, disconnect, and the original value comes back.
func TestAdapterApplyAndRestoreCloseTheLoop(t *testing.T) {
	home, target := codexFixture(t)
	store := filepath.Join(home, "store")
	original, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	revision := ConfigRevision(string(original))

	result, err := ApplyThroughAdapter("codex", target, store, adapterProfile(), revision, 1)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	changed, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changed), "new-model") {
		t.Fatalf("the model must be written: %s", changed)
	}
	if !strings.Contains(string(changed), "# keep this comment") {
		t.Fatalf("comments must survive the rewrite: %s", changed)
	}
	// Disconnect: restore the previewed backup and compare the bytes.
	backup, err := ReadBackup(filepath.Join(store, "backups"), result.BackupName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreThroughAdapter("codex", target, store, result.BackupName,
		ConfigRevision(string(changed)), ConfigRevision(backup), 2); err != nil {
		t.Fatalf("restore: %v", err)
	}
	restored, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(restored) != string(original) {
		t.Fatalf("the original must come back byte for byte:\n got %q\nwant %q", restored, original)
	}
}

// TestAdapterRefusesAnotherClientsPath pins the boundary: an adapter only
// rewrites its own file, so passing the wrong path is a refusal rather than a
// rewrite of something this build does not understand.
func TestAdapterRefusesAnotherClientsPath(t *testing.T) {
	home, _ := codexFixture(t)
	other := filepath.Join(home, ".cursor", "settings.json")
	if err := os.MkdirAll(filepath.Dir(other), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := ApplyThroughAdapter("codex", other, filepath.Join(home, "store"), adapterProfile(), "", 1)
	refusal, ok := err.(*AdapterRefusal)
	if !ok || refusal.Code != AdapterPathMismatch {
		t.Fatalf("want a path mismatch, got %v", err)
	}
	if body, _ := os.ReadFile(other); string(body) != "{}" {
		t.Fatalf("the other client's file must be untouched: %s", body)
	}
}

// TestAdapterUnknownClientIsRefused pins that an unimplemented client is not
// silently treated as one that works.
func TestAdapterUnknownClientIsRefused(t *testing.T) {
	home, target := codexFixture(t)
	// The refusal must name the unknown client, not come from a later check:
	// falling back to another adapter would make this request mean something
	// else entirely while still returning an error.
	_, err := ApplyThroughAdapter("cursor", target, filepath.Join(home, "store"), adapterProfile(), "", 1)
	refusal, ok := err.(*AdapterRefusal)
	if !ok || refusal.Code != AdapterUnknown || refusal.Adapter != "cursor" {
		t.Fatalf("want an unknown-adapter refusal for cursor, got %v", err)
	}
}

// TestAdapterRegistryIsConsistent pins the registry's own invariants: ids are
// unique, non-empty, and the Codex loop is the only one this build wires.
func TestAdapterRegistryIsConsistent(t *testing.T) {
	if err := ValidateAdapters(); err != nil {
		t.Fatalf("registry: %v", err)
	}
	ids := AdapterIDs()
	if len(ids) == 0 {
		t.Fatal("the registry must list at least the wired client")
	}
	if _, err := AdapterByID(""); err == nil {
		t.Fatal("an empty id must not resolve")
	}
	codex, err := AdapterByID("codex")
	if err != nil {
		t.Fatal(err)
	}
	if codex.ConfigPath() == "" || codex.DisplayName() == "" {
		t.Fatalf("adapter metadata must be complete: %+v", codex)
	}
}

// TestAdapterRefusesNativeProfile keeps the refusal that already existed for
// Codex: a client using a native profile selects its own provider, so rewriting
// the file would change what the user chose.
func TestAdapterRefusesNativeProfile(t *testing.T) {
	adapter, err := AdapterByID("codex")
	if err != nil {
		t.Fatal(err)
	}
	if reason := adapter.Refuse("profile = \"native\"\n"); reason == "" {
		t.Fatal("a native profile must be refused")
	}
	if reason := adapter.Refuse("model = \"x\"\n"); reason != "" {
		t.Fatalf("a plain config must be writable: %q", reason)
	}
	if reason := adapter.Refuse("not toml ["); reason == "" {
		t.Fatal("an unparsable config must be refused")
	}
}
