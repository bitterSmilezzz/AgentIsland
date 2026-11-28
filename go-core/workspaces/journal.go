package workspaces

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"
)

const journalCap = 512 * 1024

type JournalRecord struct {
	OperationID       string  `json:"operation_id"`
	WorkspaceID       string  `json:"workspace_id"`
	WorkspaceRevision uint64  `json:"workspace_revision"`
	ProfileID         string  `json:"profile_id"`
	RecoveryOf        *string `json:"recovery_of"`
	CreatedMS         int64   `json:"created_ms"`
	Phase             string  `json:"phase"`
	BackupName        *string `json:"backup_name"`
	Warning           bool    `json:"warning"`
}

// JournalPath derives the operations file from the workspace store path:
// both files live side by side and neither path comes from the webview.
func JournalPath(workspacePath string) string {
	return filepath.Join(filepath.Dir(workspacePath), "workspace-operations.v1.json")
}

var errJournalFormat = errors.New("操作记录损坏或格式不支持，原件保留")

// UnmarshalJSON distinguishes omitted or null required values from zero values.
func (r *JournalRecord) UnmarshalJSON(data []byte) error {
	type record JournalRecord
	var fields struct {
		record
		WorkspaceRevision *uint64 `json:"workspace_revision"`
		CreatedMS         *int64  `json:"created_ms"`
		Warning           *bool   `json:"warning"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&fields); err != nil || fields.WorkspaceRevision == nil || fields.CreatedMS == nil || fields.Warning == nil {
		return errJournalFormat
	}
	*r = JournalRecord(fields.record)
	r.WorkspaceRevision, r.CreatedMS, r.Warning = *fields.WorkspaceRevision, *fields.CreatedMS, *fields.Warning
	return nil
}

// ReadJournal lists durable configuration operations. A missing file starts
// with an empty list. Malformed or unsupported records prevent updates.
func ReadJournal(path string) ([]JournalRecord, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return []JournalRecord{}, nil
	}
	if err != nil {
		return nil, errors.New("操作记录不可读，原件保留")
	}
	if !info.Mode().IsRegular() || info.Size() > journalCap {
		return nil, errors.New("操作记录文件类型或大小不受支持")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("操作记录无法打开")
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("操作记录无法读取")
	}
	data, err := io.ReadAll(io.LimitReader(file, journalCap+1))
	if err != nil {
		return nil, errors.New("操作记录无法读取")
	}
	if len(data) > journalCap {
		return nil, errors.New("操作记录超过容量")
	}
	return decodeJournal(data)
}

func decodeJournal(data []byte) ([]JournalRecord, error) {
	var journal struct {
		SchemaVersion uint32          `json:"schema_version"`
		Items         []JournalRecord `json:"items"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if !utf8.Valid(data) || decoder.Decode(&journal) != nil || decoder.Decode(new(any)) != io.EOF || journal.Items == nil {
		return nil, errJournalFormat
	}
	if journal.SchemaVersion != 1 {
		return nil, errors.New("操作记录格式或容量不受支持，历史保留")
	}
	if err := validateJournal(journal.Items); err != nil {
		return nil, err
	}
	return journal.Items, nil
}
