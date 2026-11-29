package config

import (
	"os"
	"path/filepath"
)

// AuditPathFor returns the journal path that belongs to a config file. Keeping
// it next to the config means the trail travels with the thing it describes.
func AuditPathFor(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "config.audit.jsonl")
}

// PublishWithAudit writes the configuration and records the accepted change.
//
// The audit entry is written only after the new config is in place: an entry
// describing a change that did not happen would be worse than no entry. When
// the audit write fails the publish still stands — the configuration is already
// applied — and the error says so, so the caller can surface "applied without a
// trail" instead of silently implying a clean record.
func PublishWithAudit(path, actor, reason string, current, next Config, atMS int64) error {
	diff := Preview(current, next)
	if err := Publish(path, next); err != nil {
		return err
	}
	if len(diff) == 0 {
		return nil
	}
	backup := ""
	if name := filepath.Join(filepath.Dir(path), "config.backup"); fileExists(name) {
		backup = filepath.Base(name)
	}
	// The clock is injected: this package does not read time, so a caller can
	// make an audit entry reproducible and a test never depends on the wall clock.
	record := AuditRecord{AtMS: atMS, Actor: actor, Reason: reason, Diff: diff, Backup: backup}
	if err := AppendAudit(AuditPathFor(path), record); err != nil {
		return &AuditRefusal{Code: "audit_write_failed_after_publish"}
	}
	return nil
}

// fileExists is a local probe so this file does not grow a second dependency on
// the publish path's helpers.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
