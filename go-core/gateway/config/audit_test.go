package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAuditNeverRecordsCredentialValues is the red line: a changed auth_ref is
// reported as a path that changed, never with its value, because the value is a
// reference that must not be copied into a second log.
func TestAuditNeverRecordsCredentialValues(t *testing.T) {
	diff := []Diff{
		{Path: "upstreams[0].auth_ref", Before: "KEYCHAIN:old-name", After: "KEYCHAIN:new-name"},
		{Path: "tokens[0].hash", Before: "sha256:aaa", After: "sha256:bbb"},
		{Path: "routes[0].strategy", Before: "order", After: "smart"},
	}
	recordable, redacted, err := SplitDiff(diff)
	if err != nil {
		t.Fatal(err)
	}
	if len(recordable) != 1 || recordable[0].Path != "routes[0].strategy" {
		t.Fatalf("only the non-sensitive path is recordable: %+v", recordable)
	}
	if len(redacted) != 2 {
		t.Fatalf("both sensitive paths must still be reported as changed: %v", redacted)
	}
	blob, err := json.Marshal(AuditRecord{Version: AuditVersion, Diff: recordable, Redacted: redacted})
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"KEYCHAIN:old-name", "KEYCHAIN:new-name", "sha256:aaa", "sha256:bbb"} {
		if strings.Contains(string(blob), secret) {
			t.Fatalf("a credential value leaked into the audit record: %s", blob)
		}
	}
}

// TestAppendAuditRefusesSensitiveValuesAtWriteTime pins that the split happens
// inside the writer, not only when a caller remembers to call it.
func TestAppendAuditRefusesSensitiveValuesAtWriteTime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.jsonl")
	record := AuditRecord{
		Actor: "cli",
		Diff: []Diff{
			{Path: "upstreams[0].auth_ref", Before: "ENV:A", After: "ENV:B"},
			{Path: "routes[0].strategy", Before: "order", After: "rotate"},
		},
	}
	if err := AppendAudit(path, record); err != nil {
		t.Fatalf("append: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "ENV:A") || strings.Contains(string(body), "ENV:B") {
		t.Fatalf("the writer must strip sensitive values: %s", body)
	}
	if !strings.Contains(string(body), "upstreams[0].auth_ref") {
		t.Fatalf("the changed path must still appear: %s", body)
	}
	if !strings.Contains(string(body), "rotate") {
		t.Fatalf("the recordable change must appear: %s", body)
	}
}

// TestAuditRoundTrip pins that a written record reads back with the same fields.
func TestAuditRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	for i, actor := range []string{"cli", "desktop"} {
		if err := AppendAudit(path, AuditRecord{AtMS: int64(1000 + i), Actor: actor,
			Reason: "tier switch", Diff: []Diff{{Path: "model", Before: "a", After: "b"}}}); err != nil {
			t.Fatalf("append %s: %v", actor, err)
		}
	}
	records, err := ReadAudit(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(records) != 2 || records[0].Actor != "cli" || records[1].Actor != "desktop" {
		t.Fatalf("order must be file order: %+v", records)
	}
	if records[0].Version != AuditVersion {
		t.Fatalf("version must travel: %+v", records[0])
	}
	if records[0].Diff[0].After != "b" {
		t.Fatalf("diff must survive: %+v", records[0].Diff)
	}
}

// TestAuditReportsATruncatedTail keeps "no more entries" apart from "the last
// one is broken": a half-written record is an error, not silence.
func TestAuditReportsATruncatedTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	if err := AppendAudit(path, AuditRecord{AtMS: 1, Actor: "cli",
		Diff: []Diff{{Path: "model", Before: "a", After: "b"}}}); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(string(body)+"{\"v\":1,\"at_ms\":2,\"ac"), 0o600); err != nil {
		t.Fatal(err)
	}
	records, err := ReadAudit(path)
	if err == nil {
		t.Fatal("a truncated tail must be reported")
	}
	if len(records) != 1 {
		t.Fatalf("the readable records must still be returned: %+v", records)
	}
}

// TestAuditRefusesUnknownVersion pins that a future record is not guessed at.
func TestAuditRefusesUnknownVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	if err := os.WriteFile(path, []byte("{\"v\":99,\"at_ms\":1,\"actor\":\"cli\",\"diff\":[]}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadAudit(path); err == nil {
		t.Fatal("an unknown version must be refused")
	}
}

// TestAuditMissingFileIsNotAnError keeps an empty journal from looking broken.
func TestAuditMissingFileIsNotAnError(t *testing.T) {
	records, err := ReadAudit(filepath.Join(t.TempDir(), "absent.jsonl"))
	if err != nil || len(records) != 0 {
		t.Fatalf("absent journal: %v %v", records, err)
	}
}
