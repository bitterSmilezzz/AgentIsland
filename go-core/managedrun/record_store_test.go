package managedrun

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRecordStoreWriteAndLookupRoundTrip(t *testing.T) {
	store, err := RecordStoreAt(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := &RunRecord{RunID: "run-a", Stage: string(Executing), ClaimVersion: 1, UpdatedAtMs: 100}
	if err := store.Write(rec); err != nil {
		t.Fatal(err)
	}
	lookup := store.Lookup("run-a")
	if lookup.Missing || lookup.Record == nil || lookup.Record.Stage != string(Executing) {
		t.Fatalf("%+v", lookup)
	}
}

func TestRecordStoreLookupMissingIsSeparateFromMalformed(t *testing.T) {
	store, _ := RecordStoreAt(t.TempDir())
	lookup := store.Lookup("missing")
	if !lookup.Missing {
		t.Fatal(lookup)
	}
}

func TestRecordStoreApplyRecoveryWritesFailed(t *testing.T) {
	store, _ := RecordStoreAt(t.TempDir())
	_ = store.Write(&RunRecord{RunID: "orphan", Stage: string(Executing), ClaimVersion: 3, UpdatedAtMs: 1})
	report := RecoveryReport{Reclaimed: []RecoveredRun{{RunID: "orphan", Reason: OrphanAfterRestart}}}
	written, err := store.ApplyRecovery(report, 999)
	if err != nil || len(written) != 1 {
		t.Fatalf("%v %v", written, err)
	}
	lookup := store.Lookup("orphan")
	if lookup.Record.Stage != string(Failed) || lookup.Record.Termination == nil {
		t.Fatalf("%+v", lookup.Record)
	}
}

func TestRecoverOnStartupReclaimsOrphanAndClearsLease(t *testing.T) {
	dir := t.TempDir()
	leases, _ := LeaseStoreAt(filepath.Join(dir, "leases"))
	records, _ := RecordStoreAt(filepath.Join(dir, "records"))
	stale, _ := OpenLease("run-1", string(Executing), nil, 0, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000})
	if err := leases.Write(stale); err != nil {
		t.Fatal(err)
	}
	if err := records.Write(&RunRecord{RunID: "run-1", Stage: string(Executing), ClaimVersion: 1, UpdatedAtMs: 0}); err != nil {
		t.Fatal(err)
	}
	outcome, err := RecoverOnStartup(leases, records, 3001)
	if err != nil {
		t.Fatal(err)
	}
	if len(outcome.Reclaimed) != 1 || outcome.LeasesCleared != 1 {
		t.Fatalf("%+v", outcome)
	}
	lookup := records.Lookup("run-1")
	if lookup.Record.Stage != string(Failed) {
		t.Fatalf("%+v", lookup.Record)
	}
	_, err = leases.Read("run-1")
	if !errors.Is(err, ErrLeaseNotFound) {
		t.Fatalf("lease cleared: %v", err)
	}
}

func TestRecoverOnStartupLeavesUnknownLeaseInPlace(t *testing.T) {
	dir := t.TempDir()
	leases, _ := LeaseStoreAt(filepath.Join(dir, "leases"))
	records, _ := RecordStoreAt(filepath.Join(dir, "records"))
	stale, _ := OpenLease("run-2", string(Executing), nil, 0, LeasePolicy{TTLMs: 1000, RenewIntervalMs: 100})
	_ = leases.Write(stale)
	// no record -> unknown, lease must remain
	outcome, err := RecoverOnStartup(leases, records, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if len(outcome.Unknown) != 1 || outcome.LeasesCleared != 0 {
		t.Fatalf("%+v", outcome)
	}
	if _, err := leases.Read("run-2"); err != nil {
		t.Fatal("unknown lease must stay")
	}
}

func TestRecordStoreRejectsZeroClaimVersion(t *testing.T) {
	store, _ := RecordStoreAt(t.TempDir())
	err := store.Write(&RunRecord{RunID: "run-z", Stage: string(Queued), ClaimVersion: 0, UpdatedAtMs: 1})
	if !errors.Is(err, ErrRecordMalformedOnDisk) {
		t.Fatalf("got %v", err)
	}
}

func TestRecordStoreLookupRejectsDiskIdentityMismatch(t *testing.T) {
	store, _ := RecordStoreAt(t.TempDir())
	path := filepath.Join(store.root, "run-a.record.json")
	if err := os.WriteFile(path, []byte(`{"run_id":"run-b","stage":"executing","claim_version":1,"termination":null,"updated_at_ms":0}`), 0o600); err != nil {
		t.Fatal(err)
	}
	lookup := store.Lookup("run-a")
	if lookup.UnreadableReason != "record_malformed" {
		t.Fatalf("%+v", lookup)
	}
}
