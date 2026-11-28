package workspaces

import (
	"errors"
	"strings"
	"unicode"

	"agentisland.local/core/prompts"

	"agentisland.local/core/provider"
)

// validateJournal mirrors the Rust record guard: identities, capacity,
// revision bounds, profile references, backup names, and the invariant that a
// finished phase always names the backup it published.
func validateJournal(items []JournalRecord) error {
	if len(items) > 200 {
		return errors.New("操作记录格式或容量不受支持，历史保留")
	}
	seen := make(map[string]bool, len(items))
	for _, record := range items {
		if !ValidUUID(record.OperationID) || seen[record.OperationID] ||
			!ValidUUID(record.WorkspaceID) ||
			record.WorkspaceRevision > maxSafeInt ||
			record.ProfileID == "" || len(record.ProfileID) > 160 ||
			strings.ContainsFunc(record.ProfileID, unicode.IsControl) ||
			prompts.KnownPrivate(record.ProfileID) ||
			record.CreatedMS < 0 ||
			record.RecoveryOf != nil && !ValidUUID(*record.RecoveryOf) {
			return errors.New("操作记录字段不受支持，原件保留")
		}
		seen[record.OperationID] = true
		if record.BackupName != nil {
			if _, ok := provider.ParseBackupName(*record.BackupName); !ok {
				return errors.New("操作记录字段不受支持，原件保留")
			}
		}
		switch record.Phase {
		case "pending", "failed":
			if record.BackupName != nil {
				return errors.New("操作记录字段不受支持，原件保留")
			}
		case "applied", "restored":
			if record.BackupName == nil {
				return errors.New("操作记录字段不受支持，原件保留")
			}
		default:
			return errors.New("操作记录阶段无效，原件保留")
		}
	}
	return nil
}
