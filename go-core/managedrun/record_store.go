package managedrun

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxRecordBytes   = 8 * 1024
	recordFileSuffix = ".record.json"
)

var (
	ErrRecordMalformedOnDisk  = errors.New("record_malformed")
	ErrRecordUnreadableOnDisk = errors.New("record_unreadable")
	ErrRecordUnsafeRunID      = errors.New("record_unsafe_run_id")
	ErrRecordDisappeared      = errors.New("record_disappeared_between_plan_and_apply")
)

type RecordStore struct{ root string }

func RecordStoreAt(root string) (*RecordStore, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	return &RecordStore{root: root}, nil
}

func (s *RecordStore) pathFor(runID string) (string, error) {
	if !safeLeaseRunID(runID) {
		return "", ErrRecordUnsafeRunID
	}
	return filepath.Join(s.root, runID+recordFileSuffix), nil
}

type recordWire struct {
	RunID        string  `json:"run_id"`
	Stage        string  `json:"stage"`
	ClaimVersion uint64  `json:"claim_version"`
	Termination  *string `json:"termination"`
	UpdatedAtMs  int64   `json:"updated_at_ms"`
}

func validateRecordWire(w recordWire) error {
	if strings.TrimSpace(w.RunID) == "" || strings.TrimSpace(w.Stage) == "" || w.ClaimVersion == 0 {
		return ErrRecordMalformedOnDisk
	}
	return nil
}

func (r *RunRecord) marshal() ([]byte, error) {
	w := recordWire{RunID: r.RunID, Stage: r.Stage, ClaimVersion: r.ClaimVersion, Termination: r.Termination, UpdatedAtMs: r.UpdatedAtMs}
	if err := validateRecordWire(w); err != nil {
		return nil, err
	}
	return json.Marshal(w)
}

func (s *RecordStore) Write(record *RunRecord) error {
	if record == nil {
		return ErrRecordMalformedOnDisk
	}
	path, err := s.pathFor(record.RunID)
	if err != nil {
		return err
	}
	payload, err := record.marshal()
	if err != nil {
		return err
	}
	expect := string(payload)
	return atomicReplace(path, payload, func(staged []byte) error {
		if string(staged) != expect {
			return errors.New("record readback mismatch")
		}
		var w recordWire
		if err := json.Unmarshal(staged, &w); err != nil {
			return err
		}
		return validateRecordWire(w)
	})
}

func (s *RecordStore) Lookup(runID string) RecordLookup {
	path, err := s.pathFor(runID)
	if err != nil {
		return RecordLookup{UnreadableReason: "record_unsafe_run_id"}
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return RecordLookup{Missing: true}
	}
	if err != nil {
		return RecordLookup{UnreadableReason: "record_unreadable"}
	}
	if info.Size() > maxRecordBytes {
		return RecordLookup{UnreadableReason: "record_too_large"}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return RecordLookup{UnreadableReason: "record_unreadable"}
	}
	var w recordWire
	if err := json.Unmarshal(data, &w); err != nil {
		return RecordLookup{UnreadableReason: "record_malformed"}
	}
	if err := validateRecordWire(w); err != nil {
		return RecordLookup{UnreadableReason: "record_malformed"}
	}
	rec := &RunRecord{RunID: w.RunID, Stage: w.Stage, ClaimVersion: w.ClaimVersion, Termination: w.Termination, UpdatedAtMs: w.UpdatedAtMs}
	if rec.RunID != runID {
		return RecordLookup{UnreadableReason: "record_malformed"}
	}
	return RecordLookup{Record: rec}
}

func (s *RecordStore) ApplyRecovery(report RecoveryReport, nowMs int64) ([]string, error) {
	var written []string
	for _, item := range report.Reclaimed {
		lookup := s.Lookup(item.RunID)
		if lookup.Record == nil {
			return written, ErrRecordDisappeared
		}
		reason := item.Reason
		record := &RunRecord{
			RunID:        item.RunID,
			Stage:        string(Failed),
			ClaimVersion: lookup.Record.ClaimVersion,
			Termination:  &reason,
			UpdatedAtMs:  nowMs,
		}
		if err := s.Write(record); err != nil {
			return written, err
		}
		written = append(written, item.RunID)
	}
	return written, nil
}
