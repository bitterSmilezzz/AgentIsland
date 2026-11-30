package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openStore(t *testing.T, path string) *Store {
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

// The credential reference is named in the trail and never recorded.
func TestStoreAuditNamesCredentialReferenceWithoutItsValue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	before := sample()
	before.Upstreams[0].AuthRef = "ENV:BEFORE_REF"
	if err := Publish(path, before); err != nil {
		t.Fatal(err)
	}
	after := sample()
	after.Upstreams[0].AuthRef = "ENV:AFTER_REF"
	after.Routes[0].Strategy = "rotate"

	record := AuditRecord{Actor: "cli", Reason: "switch strategy"}
	if _, auditErr, err := openStore(t, path).UpdateWithAudit(after, nil, record); err != nil || auditErr != nil {
		t.Fatalf("publish: %v, audit: %v", err, auditErr)
	}
	records, err := ReadAudit(AuditPathFor(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("one accepted change, one record: %+v", records)
	}
	got := records[0]
	if got.Actor != "cli" || got.Reason != "switch strategy" {
		t.Fatalf("the record must say who and why: %+v", got)
	}
	var sawStrategy, sawAuth bool
	for _, entry := range got.Diff {
		if entry.Path == "routes[0].strategy" && entry.After == "rotate" {
			sawStrategy = true
		}
		if strings.Contains(entry.Path, "auth_ref") {
			t.Fatalf("a credential reference must not be in the diff: %+v", entry)
		}
	}
	for _, p := range got.Redacted {
		if strings.Contains(p, "auth_ref") {
			sawAuth = true
		}
	}
	if !sawStrategy || !sawAuth {
		t.Fatalf("both changes must be visible, one without its value: diff=%+v redacted=%v", got.Diff, got.Redacted)
	}
	body, err := os.ReadFile(AuditPathFor(path))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "BEFORE_REF") || strings.Contains(string(body), "AFTER_REF") {
		t.Fatalf("the journal must not carry the reference values: %s", body)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), "AFTER_REF") {
		t.Fatalf("the config itself must hold the new reference: %s", written)
	}
}

func TestStoreAuditNoChangeWritesNoRecord(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	cfg := sample()
	if err := Publish(path, cfg); err != nil {
		t.Fatal(err)
	}
	if _, auditErr, err := openStore(t, path).UpdateWithAudit(cfg, nil, AuditRecord{Actor: "cli"}); err != nil || auditErr != nil {
		t.Fatalf("no-op publish: %v, audit: %v", err, auditErr)
	}
	records, err := ReadAudit(AuditPathFor(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("nothing changed, nothing recorded: %+v", records)
	}
}

func TestStoreAuditRefusesInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := Publish(path, sample()); err != nil {
		t.Fatal(err)
	}
	broken := sample()
	broken.Routes[0].Members = nil
	if _, _, err := openStore(t, path).UpdateWithAudit(broken, nil, AuditRecord{Actor: "cli"}); err == nil {
		t.Fatal("an invalid config must be refused")
	}
	if records, err := ReadAudit(AuditPathFor(path)); err != nil || len(records) != 0 {
		t.Fatalf("a refused publish must leave no record: %+v %v", records, err)
	}
}
