package config

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestStoreAuditsTheConfigReadUnderLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gateway.yaml")
	if err := Publish(path, sample()); err != nil {
		t.Fatal(err)
	}
	openStore := func() *Store {
		t.Helper()
		lock, err := LockFor(path + ".lock")
		if err != nil {
			t.Fatal(err)
		}
		store, err := NewStore(path, lock)
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	first, stale := openStore(), openStore()
	apply := func(store *Store, port int) {
		t.Helper()
		next := sample()
		next.Listen.Port = port
		if _, auditErr, err := store.UpdateWithAudit(next, nil, AuditRecord{Actor: "tester"}); err != nil || auditErr != nil {
			t.Fatalf("apply: %v, audit: %v", err, auditErr)
		}
	}
	apply(first, 4100)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	apply(stale, 4200)
	records, err := ReadAudit(AuditPathFor(path))
	if err != nil || len(records) != 2 {
		t.Fatalf("expected two audit records: count=%d, err=%v", len(records), err)
	}
	second := records[1]
	if len(second.Diff) != 1 || second.Diff[0] != (Diff{Path: "listen.port", Before: "4100", After: "4200"}) {
		t.Fatalf("stale store recorded the wrong previous configuration: %+v", second.Diff)
	}
	backup, err := os.ReadFile(filepath.Join(dir, second.Backup))
	if err != nil || !bytes.Equal(backup, before) {
		t.Fatalf("backup did not preserve the prior bytes: %v", err)
	}
}
