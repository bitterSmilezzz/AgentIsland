package workspaces

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"agentisland.local/core/internal/wirejson"
	"agentisland.local/core/provider"
)

// JournalContext identifies the workspace revision and profile a durable
// configuration operation was previewed against.
type JournalContext struct {
	ID                  string  `json:"id"`
	ExpectedRevision    uint64  `json:"expected_revision"`
	ProfileID           string  `json:"profile_id"`
	RecoveryOperationID *string `json:"recovery_operation_id"`
}

// JournalApplied is the provider receipt plus the journal identity that
// recorded it. A missing identity means the write happened but the record did
// not, which is reported rather than hidden.
type JournalApplied struct {
	provider.ApplyResult
	OperationID *string `json:"operation_id"`
}

// JournalStore owns the durable operations file.
type JournalStore struct{ path string }

func NewJournalStore(path string) JournalStore { return JournalStore{path: path} }

// List reads and validates every record, preserving the original bytes on any
// doubt about shape or capacity.
func (s JournalStore) List() ([]JournalRecord, error) {
	return ReadJournal(s.path)
}

func (s JournalStore) write(items []JournalRecord) error {
	if err := validateJournal(items); err != nil {
		return err
	}
	payload, err := wirejson.Encode(struct {
		SchemaVersion uint32          `json:"schema_version"`
		Items         []JournalRecord `json:"items"`
	}{SchemaVersion: 1, Items: items}, "")
	if err != nil {
		return errors.New("操作记录无法编码")
	}
	payload = bytes.TrimSuffix(payload, []byte{'\n'})
	if len(payload) > journalCap {
		return errors.New("操作记录达到容量上限，历史保留")
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.New("操作记录目录无法创建")
	}
	temp, err := os.CreateTemp(dir, ".operations-*.tmp")
	if err != nil {
		return errors.New("操作记录保存失败，原件保留")
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(payload); err != nil {
		temp.Close()
		return errors.New("操作记录保存失败，原件保留")
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return errors.New("操作记录保存失败，原件保留")
	}
	if err := temp.Close(); err != nil {
		return errors.New("操作记录保存失败，原件保留")
	}
	staged, err := os.ReadFile(temp.Name())
	if err != nil {
		return errors.New("操作记录保存失败，原件保留")
	}
	if _, err := decodeJournal(staged); err != nil || !bytes.Equal(payload, staged) {
		return errors.New("操作记录保存失败，原件保留")
	}
	if err := os.Rename(temp.Name(), s.path); err != nil {
		return errors.New("操作记录保存失败，原件保留")
	}
	return nil
}

// Execute records Pending before running the mutation. A refused record
// prevents the write; a record that cannot be finalized is reported alongside
// the successful write instead of pretending the write failed.
func (s JournalStore) Execute(ctx JournalContext, recovery *string, nowMS int64, write func() (provider.ApplyResult, error)) (JournalApplied, error) {
	operationID, err := s.begin(ctx, recovery, nowMS)
	if err != nil {
		return JournalApplied{}, err
	}
	result, writeErr := write()
	if writeErr != nil {
		_ = s.finish(operationID, "failed", nil, false)
		return JournalApplied{}, writeErr
	}
	phase := "applied"
	if recovery != nil {
		phase = "restored"
	}
	recorded := s.finish(operationID, phase, &result.BackupName, result.RecordWarning != nil) == nil
	if !recorded {
		warning := "配置已写入，工作空间操作记录未完成；保留本次备份并在配置页核对，勿重复应用。"
		result.RecordWarning = &warning
	}
	applied := JournalApplied{ApplyResult: result}
	if recorded {
		applied.OperationID = &operationID
	}
	return applied, nil
}

var journalWriteMu sync.Mutex

func (s JournalStore) begin(ctx JournalContext, recovery *string, nowMS int64) (string, error) {
	journalWriteMu.Lock()
	defer journalWriteMu.Unlock()
	items, err := s.List()
	if err != nil {
		return "", err
	}
	if (recovery != nil) != (ctx.RecoveryOperationID != nil) {
		return "", errors.New("恢复操作身份不完整")
	}
	if recovery != nil {
		found := false
		for _, record := range items {
			if record.OperationID == *ctx.RecoveryOperationID && record.WorkspaceID == ctx.ID &&
				record.ProfileID == ctx.ProfileID && record.BackupName != nil && *record.BackupName == *recovery &&
				(record.Phase == "applied" || record.Phase == "restored") {
				found = true
				break
			}
		}
		if !found {
			return "", errors.New("恢复记录或备份不属于此组合")
		}
	}
	if len(items) >= 200 {
		return "", errors.New("操作记录达到容量上限，历史保留")
	}
	id := newUUID()
	items = append(items, JournalRecord{
		OperationID: id, WorkspaceID: ctx.ID, WorkspaceRevision: ctx.ExpectedRevision,
		ProfileID: ctx.ProfileID, RecoveryOf: ctx.RecoveryOperationID,
		CreatedMS: nowMS, Phase: "pending",
	})
	if err := s.write(items); err != nil {
		return "", err
	}
	return id, nil
}

func (s JournalStore) finish(id, phase string, backup *string, warning bool) error {
	journalWriteMu.Lock()
	defer journalWriteMu.Unlock()
	items, err := s.List()
	if err != nil {
		return err
	}
	for i := range items {
		if items[i].OperationID == id && items[i].Phase == "pending" {
			items[i].Phase, items[i].BackupName, items[i].Warning = phase, backup, warning
			return s.write(items)
		}
	}
	return errors.New("操作记录已变化")
}
