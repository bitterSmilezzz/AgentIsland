package plan

import "testing"

func TestConfigStoreRestoreBackup(t *testing.T) {
	fixture := newConfigFixture(t)
	observed, err := fixture.store.Observe()
	if err != nil {
		t.Fatal(err)
	}
	enable, err := fixture.store.Preview(ActionEnable, observed.Revision)
	if err != nil {
		t.Fatal(err)
	}
	applied, err := fixture.store.Apply(enable.PlanID)
	if err != nil || !applied.Verified {
		t.Fatalf("enable: %+v %v", applied, err)
	}
	enabled, err := fixture.store.Observe()
	if err != nil {
		t.Fatal(err)
	}
	restore, err := fixture.store.PreviewRestore(enabled.Revision, applied.BackupID)
	if err != nil || restore.InstalledAfter {
		t.Fatalf("restore preview: %+v %v", restore, err)
	}
	restored, err := fixture.store.Apply(restore.PlanID)
	if err != nil || !restored.Verified || restored.Installed {
		t.Fatalf("restore apply: %+v %v", restored, err)
	}
	after, err := fixture.store.Observe()
	if err != nil || after.Installed || len(after.Backups) != 2 {
		t.Fatalf("observe restored: %+v %v", after, err)
	}
}

func TestConfigStoreRestoreRejectsStaleAndUnknownBackup(t *testing.T) {
	fixture := newConfigFixture(t)
	observed, err := fixture.store.Observe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.store.PreviewRestore(observed.Revision, "backup-00000000-0000-4000-8000-000000000000"); err == nil {
		t.Fatalf("missing backup accepted")
	}
	if _, err := fixture.store.PreviewRestore("stale", "backup-00000000-0000-4000-8000-000000000000"); err == nil {
		t.Fatalf("stale revision accepted")
	}
}
