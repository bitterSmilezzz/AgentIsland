package plan

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Action names a hook configuration change.
type Action string

const (
	ActionEnable      Action = "enable"
	ActionDisable     Action = "disable"
	ActionRestore     Action = "restore"
	ActionTrashBackup Action = "trash_backup"
)

// BackupRecord describes one retained settings snapshot.
type BackupRecord struct {
	ID               string `json:"id"`
	CreatedMS        int64  `json:"created_ms"`
	ConfiguredBefore bool   `json:"configured_before"`
	RestoreAvailable bool   `json:"restore_available"`
}

// Inspection is the read-only view of the current hook configuration.
type Inspection struct {
	Revision      string         `json:"revision"`
	Installed     bool           `json:"installed"`
	Writable      bool           `json:"writable"`
	Notice        string         `json:"notice"`
	Backups       []string       `json:"backups"`
	BackupRecords []BackupRecord `json:"backup_records"`
}

// Preview describes a pending configuration change.
type Preview struct {
	PlanID          string `json:"plan_id"`
	Action          Action `json:"action"`
	InstalledBefore bool   `json:"installed_before"`
	InstalledAfter  bool   `json:"installed_after"`
	Scope           string `json:"scope"`
	Notice          string `json:"notice"`
}

// Applied is the verified result of a configuration change.
type Applied struct {
	Verified  bool   `json:"verified"`
	Installed bool   `json:"installed"`
	BackupID  string `json:"backup_id"`
	Notice    string `json:"notice"`
}

// ConfigStore owns the settings file, the owner marker and the backups.
type ConfigStore struct {
	configDir  string
	recordsDir string
	binaryPath string
	trashDir   string
	pending    *configPending
}

type configPending struct {
	id        string
	action    Action
	revision  string
	after     []byte
	owner     *Owner
	installed bool
	cleanup   string
}

type receipt struct {
	SchemaVersion  int     `json:"schema_version"`
	Before         *string `json:"before"`
	OwnerBefore    *Owner  `json:"owner_before"`
	AfterHash      string  `json:"after_hash"`
	OwnerAfterHash string  `json:"owner_after_hash"`
}

// NewConfigStore returns a store for the given paths.
func NewConfigStore(configDir, recordsDir, binaryPath string) *ConfigStore {
	return &ConfigStore{configDir: configDir, recordsDir: recordsDir, binaryPath: binaryPath}
}

func (s *ConfigStore) command() (string, error) {
	info, err := os.Lstat(s.binaryPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || !binaryIsExecutable(info) || !filepath.IsAbs(s.binaryPath) {
		return "", errors.New("invalid")
	}
	// The POSIX check asked for an execute bit, which Windows does not have;
	// there a launchable program is recognised by its suffix instead.
	if !hookBinaryHasExecutableExtension(s.binaryPath) {
		return "", errors.New("invalid")
	}
	if len(s.binaryPath) > 2048 || strings.ContainsFunc(s.binaryPath, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", errors.New("invalid")
	}
	return "'" + strings.ReplaceAll(s.binaryPath, "'", string([]byte{39, 92, 39, 39})) + "' --claude-plan-hook", nil
}

func readOptional(path string) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || !fileModeIsPrivate(info, path) {
		return nil, false, errors.New("invalid")
	}
	bytes, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	return bytes, true, nil
}

func (s *ConfigStore) ownerPath() string {
	return filepath.Join(s.recordsDir, "owner.json")
}

func (s *ConfigStore) readOwner() (*Owner, error) {
	bytes, present, err := readOptional(s.ownerPath())
	if err != nil || !present {
		return nil, err
	}
	var raw map[string]any
	if err := decodeStrict(bytes, &raw); err != nil {
		return nil, errors.New("invalid")
	}
	var owner Owner
	encoded, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(encoded, &owner) != nil || owner.SchemaVersion != 1 || owner.Command == "" {
		return nil, errors.New("invalid")
	}
	return &owner, nil
}

func (s *ConfigStore) ownerHash() string {
	bytes, present, err := readOptional(s.ownerPath())
	if err != nil || !present {
		return ""
	}
	return digest(bytes)
}

func validUUIDText(value string) bool {
	if len(value) != 36 || value[8] != '-' || value[13] != '-' || value[18] != '-' || value[23] != '-' {
		return false
	}
	for index, r := range value {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			continue
		}
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

func newUUIDText() string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return ""
	}
	dst := make([]byte, 36)
	hex.Encode(dst[0:8], raw[0:4])
	dst[8] = '-'
	hex.Encode(dst[9:13], raw[4:6])
	dst[13] = '-'
	hex.Encode(dst[14:18], raw[6:8])
	dst[18] = '-'
	hex.Encode(dst[19:23], raw[8:10])
	dst[23] = '-'
	hex.Encode(dst[24:36], raw[10:16])
	return string(dst)
}

// Observe reads the current configuration without changing anything.
func (s *ConfigStore) Observe() (Inspection, error) {
	command, err := s.command()
	if err != nil {
		return Inspection{}, errors.New("invalid")
	}
	settingsBytes, _, err := readOptional(filepath.Join(s.configDir, "settings.json"))
	if err != nil {
		return Inspection{}, err
	}
	value, err := DecodeSettings(settingsBytes)
	if err != nil {
		return Inspection{}, errors.New("invalid")
	}
	owner, err := s.readOwner()
	if err != nil {
		return Inspection{}, err
	}
	installed, err := HookInstalled(value, owner, command)
	if err != nil {
		return Inspection{}, err
	}
	backups, records, err := s.readBackups()
	if err != nil {
		return Inspection{}, err
	}
	revision := digest([]byte(command + "|" + digest(settingsBytes) + "|" + s.ownerHash()))
	return Inspection{Revision: revision, Installed: installed, Writable: true, Notice: "只读方案钩子；核对后才会修改 Claude 配置。", Backups: backups, BackupRecords: records}, nil
}

func (s *ConfigStore) readBackups() ([]string, []BackupRecord, error) {
	entries, err := os.ReadDir(s.recordsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	ids := []string{}
	records := []BackupRecord{}
	for _, entry := range entries {
		name := entry.Name()
		if name == "owner.json" || name == "runtime.json" {
			continue
		}
		if !strings.HasPrefix(name, "backup-") || !validUUIDText(strings.TrimPrefix(name, "backup-")) {
			return nil, nil, errors.New("invalid")
		}
		body, present, err := readOptional(filepath.Join(s.recordsDir, name, "receipt.json"))
		if err != nil || !present {
			return nil, nil, errors.New("invalid")
		}
		var raw map[string]any
		if err := decodeStrict(body, &raw); err != nil {
			return nil, nil, errors.New("invalid")
		}
		var record receipt
		encoded, err := json.Marshal(raw)
		if err != nil || json.Unmarshal(encoded, &record) != nil || record.SchemaVersion != 1 {
			return nil, nil, errors.New("invalid")
		}
		ids = append(ids, name)
		records = append(records, BackupRecord{ID: name, ConfiguredBefore: record.Before != nil, RestoreAvailable: true})
	}
	return ids, records, nil
}
