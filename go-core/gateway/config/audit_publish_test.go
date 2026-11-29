package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPublishWithAuditRecordsTheChange is the end-to-end shape: publish a change
// and read the trail back, with the credential reference still absent.
func TestPublishWithAuditRecordsTheChange(t *testing.T) {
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

	if err := PublishWithAudit(path, "cli", "switch strategy", before, after, 1_700_000_000_000); err != nil {
		t.Fatalf("publish: %v", err)
	}
	records, err := ReadAudit(AuditPathFor(path))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("one accepted change, one record: %+v", records)
	}
	record := records[0]
	if record.Actor != "cli" || record.Reason != "switch strategy" {
		t.Fatalf("the record must say who and why: %+v", record)
	}
	// The strategy change is recorded; the credential reference is only named.
	var sawStrategy, sawAuth bool
	for _, entry := range record.Diff {
		if entry.Path == "routes[0].strategy" && entry.After == "rotate" {
			sawStrategy = true
		}
		if strings.Contains(entry.Path, "auth_ref") {
			t.Fatalf("a credential reference must not be in the diff: %+v", entry)
		}
	}
	for _, path := range record.Redacted {
		if strings.Contains(path, "auth_ref") {
			sawAuth = true
		}
	}
	if !sawStrategy || !sawAuth {
		t.Fatalf("both changes must be visible, one without its value: diff=%+v redacted=%v", record.Diff, record.Redacted)
	}
	body, err := os.ReadFile(AuditPathFor(path))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "BEFORE_REF") || strings.Contains(string(body), "AFTER_REF") {
		t.Fatalf("the journal must not carry the reference values: %s", body)
	}
	// The published file does carry them: it is the configuration, not a log.
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(written), "AFTER_REF") {
		t.Fatalf("the config itself must hold the new reference: %s", written)
	}
}

// TestPublishWithAuditNoChangeWritesNoRecord keeps a no-op publish from
// producing a record that would look like a change happened.
func TestPublishWithAuditNoChangeWritesNoRecord(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	cfg := sample()
	if err := Publish(path, cfg); err != nil {
		t.Fatal(err)
	}
	if err := PublishWithAudit(path, "cli", "", cfg, cfg, 1); err != nil {
		t.Fatalf("no-op publish: %v", err)
	}
	records, err := ReadAudit(AuditPathFor(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("nothing changed, nothing recorded: %+v", records)
	}
}

// TestPublishWithAuditRefusesInvalidConfig keeps the audit from describing a
// change that was never applied.
func TestPublishWithAuditRefusesInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	before := sample()
	if err := Publish(path, before); err != nil {
		t.Fatal(err)
	}
	broken := sample()
	broken.Routes[0].Members = nil
	if err := PublishWithAudit(path, "cli", "", before, broken, 1); err == nil {
		t.Fatal("an invalid config must be refused")
	}
	if records, err := ReadAudit(AuditPathFor(path)); err != nil || len(records) != 0 {
		t.Fatalf("a refused publish must leave no record: %+v %v", records, err)
	}
}
