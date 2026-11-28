package workspaces

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentisland.local/core/provider"
)

func journalFixture(t *testing.T) JournalStore {
	t.Helper()
	return NewJournalStore(filepath.Join(t.TempDir(), "workspace-operations.v1.json"))
}

func journalContext(id string) JournalContext {
	return JournalContext{ID: id, ExpectedRevision: 1, ProfileID: "fixture-profile"}
}

const journalWorkspace = "6ba7b810-9dad-11d1-80b4-00c04fd430c8"

func TestJournalWriteMatchesRustBytes(t *testing.T) {
	golden, err := os.ReadFile("testdata/journal.json")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "journal.json")
	store := NewJournalStore(path)
	first := "config-1700000000000.toml"
	second := "config-1700000000001.toml"
	recovery := "11111111-1111-4111-8111-111111111111"
	items := []JournalRecord{
		{OperationID: recovery, WorkspaceID: journalWorkspace, WorkspaceRevision: 7, ProfileID: "fixture-profile",
			CreatedMS: 1_700_000_000_000, Phase: "applied", BackupName: &first},
		{OperationID: "22222222-2222-4222-8222-222222222222", WorkspaceID: journalWorkspace, WorkspaceRevision: 8,
			ProfileID: "fixture-profile", RecoveryOf: &recovery, CreatedMS: 1_700_000_000_001,
			Phase: "restored", BackupName: &second, Warning: true},
		{OperationID: "33333333-3333-4333-8333-333333333333", WorkspaceID: "9f2c4a1e-1111-4a2b-9c3d-5e6f7a8b9c0d",
			WorkspaceRevision: 1, ProfileID: "fixture-profile", CreatedMS: 1, Phase: "failed"},
	}
	if err := store.write(items); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(written) != string(golden) {
		t.Fatalf("journal bytes differ\ngot:  %s\nwant: %s", written, golden)
	}
}

func TestJournalRecordFailurePreventsOrReportsTheWrite(t *testing.T) {
	store := journalFixture(t)
	if err := os.WriteFile(store.path, []byte("unsupported"), 0o600); err != nil {
		t.Fatal(err)
	}
	written := false
	if _, err := store.Execute(journalContext(journalWorkspace), nil, 1, func() (provider.ApplyResult, error) {
		written = true
		return provider.ApplyResult{}, nil
	}); err == nil {
		t.Fatal("mutation allowed despite an unreadable journal")
	}
	if written {
		t.Fatal("mutation ran despite an unreadable journal")
	}
	if body, _ := os.ReadFile(store.path); string(body) != "unsupported" {
		t.Fatal("unreadable journal bytes were replaced")
	}
	if err := os.Remove(store.path); err != nil {
		t.Fatal(err)
	}
	result, err := store.Execute(journalContext(journalWorkspace), nil, 2, func() (provider.ApplyResult, error) {
		items, err := store.List()
		if err != nil || len(items) != 1 || items[0].Phase != "pending" {
			t.Fatalf("pending record must be durable before configuration write: %+v %v", items, err)
		}
		backup := "config-100.toml"
		if err := os.WriteFile(store.path, []byte("changed by external writer"), 0o600); err != nil {
			t.Fatal(err)
		}
		return provider.ApplyResult{BackupName: backup}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.OperationID != nil {
		t.Fatal("unrecorded operation reported an identity")
	}
	if result.RecordWarning == nil || !strings.Contains(*result.RecordWarning, "勿重复应用") {
		t.Fatalf("record warning: %+v", result)
	}
	if body, _ := os.ReadFile(store.path); string(body) != "changed by external writer" {
		t.Fatal("external journal bytes were overwritten")
	}
}

func TestJournalFailureAndRestoreIdentity(t *testing.T) {
	store := journalFixture(t)
	if _, err := store.Execute(journalContext(journalWorkspace), nil, 1, func() (provider.ApplyResult, error) {
		return provider.ApplyResult{}, providerError{}
	}); err == nil || err.Error() != "source changed" {
		t.Fatalf("failed mutation error: %v", err)
	}
	items, err := store.List()
	if err != nil || len(items) != 1 || items[0].Phase != "failed" || items[0].BackupName != nil {
		t.Fatalf("failure record: %+v %v", items, err)
	}
	operationID := "44444444-4444-4444-8444-444444444444"
	if err := store.write([]JournalRecord{{
		OperationID: operationID, WorkspaceID: journalWorkspace, WorkspaceRevision: 1,
		ProfileID: "fixture-profile", CreatedMS: 1, Phase: "applied", BackupName: stringPtr("config-100.toml"),
	}}); err != nil {
		t.Fatal(err)
	}
	ctx := journalContext(journalWorkspace)
	ctx.RecoveryOperationID = &operationID
	if _, err := store.Execute(ctx, stringPtr("config-101.toml"), 2, func() (provider.ApplyResult, error) {
		return provider.ApplyResult{}, nil
	}); err == nil || !strings.Contains(err.Error(), "恢复记录或备份不属于此组合") {
		t.Fatalf("mismatched backup accepted: %v", err)
	}
	result, err := store.Execute(ctx, stringPtr("config-100.toml"), 3, func() (provider.ApplyResult, error) {
		backup := "config-102.toml"
		return provider.ApplyResult{BackupName: backup}, nil
	})
	if err != nil || result.OperationID == nil {
		t.Fatalf("restore: %+v %v", result, err)
	}
	items, err = store.List()
	if err != nil || len(items) != 2 || items[1].Phase != "restored" || items[1].RecoveryOf == nil {
		t.Fatalf("restore record: %+v %v", items, err)
	}
	ctx.ID = "9f2c4a1e-1111-4a2b-9c3d-5e6f7a8b9c0d"
	if _, err := store.Execute(ctx, stringPtr("config-100.toml"), 4, func() (provider.ApplyResult, error) {
		return provider.ApplyResult{}, nil
	}); err == nil {
		t.Fatal("cross-workspace restore accepted")
	}
}

func TestJournalPreservesMalformedFutureAndFullFiles(t *testing.T) {
	store := journalFixture(t)
	for _, body := range []string{"broken", "{\"schema_version\":1,\"items\":[]} {}", "{\"schema_version\":99,\"items\":[]}"} {
		if err := os.WriteFile(store.path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Execute(journalContext(journalWorkspace), nil, 1, func() (provider.ApplyResult, error) {
			return provider.ApplyResult{}, nil
		}); err == nil {
			t.Fatalf("bad journal accepted: %s", body)
		}
		if written, _ := os.ReadFile(store.path); string(written) != body {
			t.Fatalf("bad journal bytes replaced: %s", written)
		}
	}
	if err := os.Remove(store.path); err != nil {
		t.Fatal(err)
	}
	items := make([]JournalRecord, 0, 200)
	for i := 0; i < 200; i++ {
		items = append(items, JournalRecord{
			OperationID: uuidForTest(i), WorkspaceID: journalWorkspace, WorkspaceRevision: 1,
			ProfileID: "fixture-profile", CreatedMS: int64(i), Phase: "pending",
		})
	}
	if err := store.write(items); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(store.path)
	if _, err := store.Execute(journalContext(journalWorkspace), nil, 500, func() (provider.ApplyResult, error) {
		return provider.ApplyResult{}, nil
	}); err == nil || !strings.Contains(err.Error(), "容量上限") {
		t.Fatalf("full journal: %v", err)
	}
	if after, _ := os.ReadFile(store.path); string(after) != string(before) {
		t.Fatal("full journal bytes changed")
	}
}

func stringPtr(value string) *string { return &value }

func uuidForTest(index int) string {
	hexDigits := "0123456789abcdef"
	digits := make([]byte, 12)
	for i := range digits {
		digits[i] = hexDigits[(index>>(uint(i%12)*4))&0xf]
	}
	return "50000000-0000-4000-8000-" + string(digits)
}

type providerError struct{}

func (providerError) Error() string { return "source changed" }
