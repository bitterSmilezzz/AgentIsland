package plan

import (
	"os"
	"testing"
)

func TestConfigStoreTrashBackup(t *testing.T) {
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
	current, err := fixture.store.Observe()
	if err != nil {
		t.Fatal(err)
	}
	trash := t.TempDir()
	fixture.store.trashDir = trash
	preview, err := fixture.store.PreviewTrash(current.Revision, applied.BackupID)
	if err != nil {
		t.Fatalf("trash preview: %v", err)
	}
	if _, err := fixture.store.Apply(preview.PlanID); err != nil {
		t.Fatalf("trash apply: %v", err)
	}
	after, err := fixture.store.Observe()
	if err != nil || len(after.Backups) != 0 {
		t.Fatalf("backups after trash: %+v %v", after, err)
	}
	entries, err := os.ReadDir(trash)
	if err != nil || len(entries) != 1 {
		t.Fatalf("trash entries: %v %v", entries, err)
	}
}
