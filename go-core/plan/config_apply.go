package plan

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Preview computes a pending change after checking the revision.
func (s *ConfigStore) Preview(action Action, revision string) (Preview, error) {
	s.pending = nil
	command, err := s.command()
	if err != nil {
		return Preview{}, errors.New("invalid")
	}
	settingsBytes, _, err := readOptional(filepath.Join(s.configDir, "settings.json"))
	if err != nil {
		return Preview{}, err
	}
	value, err := DecodeSettings(settingsBytes)
	if err != nil {
		return Preview{}, errors.New("invalid")
	}
	if digest([]byte(command+"|"+digest(settingsBytes)+"|"+s.ownerHash())) != revision {
		return Preview{}, errors.New("changed")
	}
	owner, err := s.readOwner()
	if err != nil {
		return Preview{}, err
	}
	installed, err := HookInstalled(value, owner, command)
	if err != nil {
		return Preview{}, err
	}
	var after []byte
	var afterOwner *Owner
	installedAfter := installed
	switch action {
	case ActionEnable:
		if installed {
			return Preview{}, errors.New("ownership")
		}
		edited, err := EditHooks(value, true, command)
		if err != nil {
			return Preview{}, err
		}
		if after, err = EncodeSettings(edited); err != nil {
			return Preview{}, err
		}
		afterOwner = &Owner{SchemaVersion: 1, Command: command}
		installedAfter = true
	case ActionDisable:
		if !installed || owner == nil {
			return Preview{}, errors.New("ownership")
		}
		edited, err := EditHooks(value, false, owner.Command)
		if err != nil {
			return Preview{}, err
		}
		if after, err = EncodeSettings(edited); err != nil {
			return Preview{}, err
		}
		installedAfter = false
	default:
		return Preview{}, errors.New("unsupported")
	}
	ids, _, err := s.readBackups()
	if err != nil {
		return Preview{}, err
	}
	if len(ids) >= BackupLimit {
		return Preview{}, errors.New("capacity")
	}
	id := newUUIDText()
	s.pending = &configPending{id: id, action: action, revision: revision, after: after, owner: afterOwner, installed: installedAfter}
	return Preview{PlanID: id, Action: action, InstalledBefore: installed, InstalledAfter: installedAfter, Scope: "Claude Code 默认用户设置 · 只读方案钩子", Notice: "核对后修改并保留旧版本；不会回答或批准方案。"}, nil
}

// Cancel drops the pending preview.
func (s *ConfigStore) Cancel() {
	s.pending = nil
}

// Apply commits the pending preview after rechecking the revision.
func (s *ConfigStore) Apply(planID string) (Applied, error) {
	if s.pending == nil || s.pending.id != planID {
		return Applied{}, errors.New("expired")
	}
	pending := s.pending
	s.pending = nil
	command, err := s.command()
	if err != nil {
		return Applied{}, errors.New("invalid")
	}
	settingsBytes, _, err := readOptional(filepath.Join(s.configDir, "settings.json"))
	if err != nil {
		return Applied{}, err
	}
	if digest([]byte(command+"|"+digest(settingsBytes)+"|"+s.ownerHash())) != pending.revision {
		return Applied{}, errors.New("changed")
	}
	if pending.action == ActionTrashBackup {
		if err := s.trashBackup(pending.cleanup); err != nil {
			return Applied{}, err
		}
		return Applied{Verified: true, Installed: pending.installed, BackupID: pending.cleanup, Notice: "已移入废纸篓，Claude 配置未修改。"}, nil
	}
	if err := os.MkdirAll(s.recordsDir, 0o700); err != nil {
		return Applied{}, errors.New("invalid")
	}
	info, err := os.Lstat(s.recordsDir)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || !dirModeIsPrivate(info, s.recordsDir) {
		return Applied{}, errors.New("invalid")
	}
	backupName := "backup-" + newUUIDText()
	backupDir := filepath.Join(s.recordsDir, backupName)
	if err := os.Mkdir(backupDir, 0o700); err != nil {
		return Applied{}, errors.New("invalid")
	}
	var before *string
	if len(settingsBytes) > 0 {
		value := string(settingsBytes)
		before = &value
	}
	owner, _ := s.readOwner()
	ownerAfterHash := ""
	if pending.action != ActionDisable && pending.owner != nil {
		ownerBytes, _ := json.Marshal(pending.owner)
		ownerAfterHash = digest(ownerBytes)
	}
	record := receipt{SchemaVersion: 1, Before: before, OwnerBefore: owner, AfterHash: digest(pending.after), OwnerAfterHash: ownerAfterHash}
	recordBytes, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return Applied{}, errors.New("invalid")
	}
	recordBytes = append(recordBytes, byte(10))
	if err := os.WriteFile(filepath.Join(backupDir, "receipt.json"), recordBytes, 0o600); err != nil {
		return Applied{}, errors.New("uncertain")
	}
	if err := atomicWrite(filepath.Join(s.configDir, "settings.json"), pending.after); err != nil {
		return Applied{}, errors.New("uncertain")
	}
	if pending.owner == nil {
		if err := os.Remove(s.ownerPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return Applied{}, errors.New("uncertain")
		}
	} else {
		ownerBytes, _ := json.Marshal(pending.owner)
		if err := atomicWrite(s.ownerPath(), ownerBytes); err != nil {
			return Applied{}, errors.New("uncertain")
		}
	}
	current, _, err := readOptional(filepath.Join(s.configDir, "settings.json"))
	verified := err == nil && digest(current) == digest(pending.after)
	notice := "配置已更新并保留旧版本；不会回答或批准方案。"
	if !verified {
		return Applied{Verified: false, Installed: pending.installed, BackupID: backupName, Notice: "修改结果未完整核实，请重新读取；不要重复确认。"}, nil
	}
	return Applied{Verified: true, Installed: pending.installed, BackupID: backupName, Notice: notice}, nil
}

func atomicWrite(path string, body []byte) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return err
	}
	if _, err := temp.Write(body); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
