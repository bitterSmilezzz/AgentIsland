package managedrun

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Lease files survive process exit so recovery can read them on restart.
// Ported from archive managed_run_lease.rs (LeaseStore).

const maxLeaseBytes = 8 * 1024
const leaseFileSuffix = ".lease.json"

var (
	ErrLeaseNotFound            = errors.New("lease_not_found")
	ErrLeaseMalformedOnDisk     = errors.New("lease_malformed")
	ErrLeaseUnreadableOnDisk    = errors.New("lease_unreadable")
	ErrLeaseDirectoryUnreadable = errors.New("lease_directory_unreadable")
	ErrLeaseUnsafeRunID         = errors.New("lease_unsafe_run_id")
)

type LeaseStore struct{ root string }

func LeaseStoreAt(root string) (*LeaseStore, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	return &LeaseStore{root: root}, nil
}

func safeLeaseRunID(runID string) bool {
	if runID == "" || len(runID) > 128 {
		return false
	}
	for _, r := range runID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func (s *LeaseStore) pathFor(runID string) (string, error) {
	if !safeLeaseRunID(runID) {
		return "", ErrLeaseUnsafeRunID
	}
	return filepath.Join(s.root, runID+leaseFileSuffix), nil
}

type LeaseScanEntry struct {
	RunID   string
	Lease   *RunLease
	Refusal string // lease_malformed | lease_unreadable; empty when readable
}

func (s *LeaseStore) Write(lease *RunLease) error {
	if lease == nil {
		return ErrLeaseMalformedOnDisk
	}
	path, err := s.pathFor(lease.RunID)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(lease)
	if err != nil {
		return err
	}
	expect := string(payload)
	return atomicReplace(path, payload, func(staged []byte) error {
		if string(staged) != expect {
			return errors.New("lease readback mismatch")
		}
		var back RunLease
		if err := json.Unmarshal(staged, &back); err != nil {
			return err
		}
		if back.RunID != lease.RunID {
			return ErrLeaseMalformedOnDisk
		}
		return nil
	})
}

func (s *LeaseStore) Read(runID string) (*RunLease, error) {
	path, err := s.pathFor(runID)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrLeaseNotFound
	}
	if err != nil {
		return nil, ErrLeaseUnreadableOnDisk
	}
	if info.Size() > maxLeaseBytes {
		return nil, ErrLeaseUnreadableOnDisk
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, ErrLeaseUnreadableOnDisk
	}
	var lease RunLease
	if err := json.Unmarshal(data, &lease); err != nil {
		return nil, ErrLeaseMalformedOnDisk
	}
	if lease.RunID != runID {
		return nil, ErrLeaseMalformedOnDisk
	}
	return &lease, nil
}

func (s *LeaseStore) Clear(runID string) error {
	path, err := s.pathFor(runID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (s *LeaseStore) Scan() ([]LeaseScanEntry, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, ErrLeaseDirectoryUnreadable
	}
	var names []string
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasSuffix(name, leaseFileSuffix) {
			continue
		}
		stem := strings.TrimSuffix(name, leaseFileSuffix)
		if !safeLeaseRunID(stem) {
			continue
		}
		names = append(names, stem)
	}
	sort.Strings(names)
	var out []LeaseScanEntry
	for _, runID := range names {
		lease, err := s.Read(runID)
		switch {
		case errors.Is(err, ErrLeaseNotFound):
			continue
		case errors.Is(err, ErrLeaseMalformedOnDisk):
			out = append(out, LeaseScanEntry{RunID: runID, Refusal: "lease_malformed"})
		case errors.Is(err, ErrLeaseUnreadableOnDisk):
			out = append(out, LeaseScanEntry{RunID: runID, Refusal: "lease_unreadable"})
		case err != nil:
			return nil, err
		default:
			out = append(out, LeaseScanEntry{RunID: runID, Lease: lease})
		}
	}
	return out, nil
}

func (s *LeaseStore) Sweep(nowMs int64) (LeaseSweep, error) {
	entries, err := s.Scan()
	if err != nil {
		return LeaseSweep{}, err
	}
	var sweep LeaseSweep
	for _, ent := range entries {
		if ent.Refusal != "" {
			sweep.Unknown = append(sweep.Unknown, UnknownRun{RunID: ent.RunID, Reason: ent.Refusal})
			continue
		}
		lease := ent.Lease
		switch Reconcile(lease.Snapshot(), nowMs, lease.Policy.TTLMs) {
		case ReclaimOrphaned:
			sweep.Orphaned = append(sweep.Orphaned, lease.RunID)
		case KeepRunning:
			sweep.Alive = append(sweep.Alive, lease.RunID)
		case LeaveAlone, NotExecuting:
			sweep.Untouched = append(sweep.Untouched, lease.RunID)
		case UnknownStage:
			sweep.Unknown = append(sweep.Unknown, UnknownRun{RunID: lease.RunID, Reason: "lease_unknown_stage"})
		}
	}
	return sweep, nil
}
