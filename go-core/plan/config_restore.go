package plan

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func (s *ConfigStore) backupRecord(backupID string) (receipt, error) {
	if !strings.HasPrefix(backupID, "backup-") || !validUUIDText(strings.TrimPrefix(backupID, "backup-")) {
		return receipt{}, errors.New("invalid")
	}
	body, present, err := readOptional(filepath.Join(s.recordsDir, backupID, "receipt.json"))
	if err != nil || !present {
		return receipt{}, errors.New("invalid")
	}
	var raw map[string]any
	if err := decodeStrict(body, &raw); err != nil {
		return receipt{}, errors.New("invalid")
	}
	var record receipt
	encoded, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(encoded, &record) != nil || record.SchemaVersion != 1 {
		return receipt{}, errors.New("invalid")
	}
	return record, nil
}

// PreviewRestore checks that the backup belongs to the current configuration
// and that its saved body is safe before offering a restore.
func (s *ConfigStore) PreviewRestore(revision, backupID string) (Preview, error) {
	s.pending = nil
	command, err := s.command()
	if err != nil {
		return Preview{}, errors.New("invalid")
	}
	settingsBytes, _, err := readOptional(filepath.Join(s.configDir, "settings.json"))
	if err != nil {
		return Preview{}, err
	}
	if digest([]byte(command+"|"+digest(settingsBytes)+"|"+s.ownerHash())) != revision {
		return Preview{}, errors.New("changed")
	}
	record, err := s.backupRecord(backupID)
	if err != nil {
		return Preview{}, err
	}
	if record.AfterHash != digest(settingsBytes) || record.OwnerAfterHash != s.ownerHash() {
		return Preview{}, errors.New("changed")
	}
	restored := []byte{}
	if record.Before != nil {
		restored = []byte(*record.Before)
	}
	value, err := DecodeSettings(restored)
	if err != nil {
		return Preview{}, err
	}
	installed, err := HookInstalled(value, record.OwnerBefore, command)
	if err != nil {
		return Preview{}, err
	}
	ids, _, err := s.readBackups()
	if err != nil {
		return Preview{}, err
	}
	if len(ids) >= BackupLimit {
		return Preview{}, errors.New("capacity")
	}
	id := newUUIDText()
	s.pending = &configPending{id: id, action: ActionRestore, revision: revision, after: restored, owner: record.OwnerBefore, installed: installed}
	return Preview{PlanID: id, Action: ActionRestore, InstalledBefore: true, InstalledAfter: installed, Scope: "AgentIsland 本地恢复记录", Notice: "恢复旧版本并保留当前配置；不会回答或批准方案。"}, nil
}

// BackupReceipts returns the receipt records for the UI list.
func (s *ConfigStore) BackupReceipts() ([]BackupRecord, error) {
	_, records, err := s.readBackups()
	return records, err
}

var _ = os.ErrNotExist
