package workspaces

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJournalPathAndFiltering(t *testing.T) {
	workspacePath := filepath.Join(t.TempDir(), "workspaces.v1.json")
	path := JournalPath(workspacePath)
	if filepath.Base(path) != "workspace-operations.v1.json" || filepath.Dir(path) != filepath.Dir(workspacePath) {
		t.Fatalf("journal path: %s", path)
	}
	records, err := ReadJournal(path)
	if err != nil || len(records) != 0 {
		t.Fatalf("missing journal: %+v %v", records, err)
	}
	first := "6ba7b810-9dad-11d1-80b4-00c04fd430c8"
	second := "9f2c4a1e-1111-4a2b-9c3d-5e6f7a8b9c0d"
	backupName := "config-1.toml"
	data, err := json.Marshal(map[string]any{
		"schema_version": 1,
		"items": []JournalRecord{
			{OperationID: first, WorkspaceID: first, ProfileID: "fixture-profile", CreatedMS: 1, Phase: "applied", BackupName: &backupName},
			{OperationID: second, WorkspaceID: second, ProfileID: "fixture-profile", CreatedMS: 2, Phase: "pending"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	records, err = ReadJournal(path)
	if err != nil || len(records) != 2 {
		t.Fatalf("read: %+v %v", records, err)
	}
	filtered := []JournalRecord{}
	for _, record := range records {
		if record.WorkspaceID == first {
			filtered = append(filtered, record)
		}
	}
	if len(filtered) != 1 || filtered[0].OperationID != first {
		t.Fatalf("filter: %+v", filtered)
	}
}

func TestJournalRefusesBadPhaseAndCorruptBytes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "journal.json")
	bad := []byte(`{"schema_version":1,"items":[{"operation_id":"6ba7b810-9dad-11d1-80b4-00c04fd430c8","workspace_id":"6ba7b810-9dad-11d1-80b4-00c04fd430c8","profile_id":"fixture-profile","workspace_revision":0,"created_ms":0,"warning":false,"phase":"bogus"}]}`)
	if err := os.WriteFile(path, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadJournal(path); err == nil || !strings.Contains(err.Error(), "阶段无效") {
		t.Fatalf("bad phase accepted: %v", err)
	}
	if err := os.WriteFile(path, []byte("{ nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadJournal(path); err == nil || !strings.Contains(err.Error(), "损坏") {
		t.Fatalf("corrupt accepted: %v", err)
	}
}
