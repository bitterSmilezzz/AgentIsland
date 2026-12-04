package plan

import (
	"os"
	"path/filepath"
	"testing"
)

type configFixture struct {
	store  *ConfigStore
	config string
	path   string
}

func newConfigFixture(t *testing.T) *configFixture {
	t.Helper()
	base := t.TempDir()
	configDir := filepath.Join(base, ".claude")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	recordsDir := filepath.Join(base, "records")
	// The name and bytes are platform-specific: Windows has no execute bit and
	// recognises programs by suffix (see fixture_*_test.go).
	binary := filepath.Join(base, fixtureBinaryName)
	if err := os.WriteFile(binary, []byte(fixtureBinaryBytes), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(configDir, "settings.json")
	if err := os.WriteFile(path, []byte("{\"model\":\"claude-sonnet-4\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &configFixture{store: NewConfigStore(configDir, recordsDir, binary), config: configDir, path: path}
}

func TestConfigStoreEnableDisableWithBackup(t *testing.T) {
	fixture := newConfigFixture(t)
	observed, err := fixture.store.Observe()
	if err != nil || observed.Installed || observed.Revision == "" {
		t.Fatalf("observe: %+v %v", observed, err)
	}
	preview, err := fixture.store.Preview(ActionEnable, observed.Revision)
	if err != nil || preview.PlanID == "" || preview.InstalledAfter != true {
		t.Fatalf("preview enable: %+v %v", preview, err)
	}
	applied, err := fixture.store.Apply(preview.PlanID)
	if err != nil || !applied.Verified || !applied.Installed || applied.BackupID == "" {
		t.Fatalf("apply enable: %+v %v", applied, err)
	}
	after, err := fixture.store.Observe()
	if err != nil || !after.Installed || len(after.Backups) != 1 {
		t.Fatalf("observe enabled: %+v %v", after, err)
	}
	body, err := os.ReadFile(fixture.path)
	if err != nil {
		t.Fatal(err)
	}
	value, err := DecodeSettings(body)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := HookInstalled(value, nil, "'"+filepath.Join(filepath.Dir(fixture.path), "..", "agentisland")+"' --claude-plan-hook")
	if err == nil || installed {
		t.Fatalf("unexpected hook ownership without owner marker")
	}
	disabled, err := fixture.store.Preview(ActionDisable, after.Revision)
	if err != nil || disabled.InstalledAfter {
		t.Fatalf("preview disable: %+v %v", disabled, err)
	}
	result, err := fixture.store.Apply(disabled.PlanID)
	if err != nil || !result.Verified || result.Installed {
		t.Fatalf("apply disable: %+v %v", result, err)
	}
	final, err := fixture.store.Observe()
	if err != nil || final.Installed || len(final.Backups) != 2 {
		t.Fatalf("observe disabled: %+v %v", final, err)
	}
}

func TestConfigStoreRejectsStaleRevisionAndUnknownAction(t *testing.T) {
	fixture := newConfigFixture(t)
	observed, err := fixture.store.Observe()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fixture.path, []byte("{\"model\":\"other\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.store.Preview(ActionEnable, observed.Revision); err == nil {
		t.Fatalf("stale revision accepted")
	}
	current, err := fixture.store.Observe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.store.Preview(Action("unknown"), current.Revision); err == nil {
		t.Fatalf("unknown action accepted")
	}
}

func TestConfigStoreRefusesSymlinkedSettings(t *testing.T) {
	fixture := newConfigFixture(t)
	if err := os.Remove(fixture.path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(fixture.config, "real.json")
	if err := os.WriteFile(target, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, fixture.path); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.store.Observe(); err == nil {
		t.Fatalf("symlinked settings accepted")
	}
}
