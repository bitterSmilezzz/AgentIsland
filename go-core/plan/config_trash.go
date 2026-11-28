package plan

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// NewConfigStoreWithTrash adds the destination used when a backup is cleared.
func NewConfigStoreWithTrash(configDir, recordsDir, binaryPath, trashDir string) *ConfigStore {
	store := NewConfigStore(configDir, recordsDir, binaryPath)
	store.trashDir = trashDir
	return store
}

// PreviewTrash offers to remove one backup record after verifying its receipt.
func (s *ConfigStore) PreviewTrash(revision, backupID string) (Preview, error) {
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
	if _, err := s.backupRecord(backupID); err != nil {
		return Preview{}, err
	}
	value, err := DecodeSettings(settingsBytes)
	if err != nil {
		return Preview{}, err
	}
	owner, err := s.readOwner()
	if err != nil {
		return Preview{}, err
	}
	installed, err := HookInstalled(value, owner, command)
	if err != nil {
		return Preview{}, err
	}
	id := newUUIDText()
	s.pending = &configPending{id: id, action: ActionTrashBackup, revision: revision, after: settingsBytes, installed: installed, cleanup: backupID}
	return Preview{PlanID: id, Action: ActionTrashBackup, InstalledBefore: installed, InstalledAfter: installed, Scope: "AgentIsland 本地恢复记录", Notice: "移入废纸篓后，此条恢复入口移除；Claude 配置保持原样。"}, nil
}

func (s *ConfigStore) trashBackup(backupID string) error {
	backupDir := filepath.Join(s.recordsDir, backupID)
	if !strings.HasPrefix(backupID, "backup-") || !validUUIDText(strings.TrimPrefix(backupID, "backup-")) {
		return errors.New("invalid")
	}
	destination := s.trashDir
	if destination == "" {
		return errors.New("invalid")
	}
	if err := os.MkdirAll(destination, 0o700); err != nil {
		return errors.New("uncertain")
	}
	name := backupID + "-" + time.Now().Format("20060102150405")
	if err := os.Rename(backupDir, filepath.Join(destination, name)); err != nil {
		return errors.New("uncertain")
	}
	return nil
}
