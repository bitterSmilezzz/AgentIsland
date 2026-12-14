package managedrun

import (
	"errors"
	"testing"
	"time"
)

func TestSupervisedRunPersistsRecordOnStart(t *testing.T) {
	records, err := RecordStoreAt(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, target, lifecycle := startFixture(t)
	run, refusal := StartSupervisedRun(lifecycle, project, target, RunRoleExecutor, 1, "runner-a", 1,
		time.Second, &fakeLauncher{pid: 42}, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000}, 1000, nil, records)
	if refusal != nil {
		t.Fatal(refusal)
	}
	lookup := records.Lookup(target.RunID)
	if lookup.Record == nil || lookup.Record.Stage != string(Executing) || lookup.Record.ClaimVersion != 1 {
		t.Fatalf("%+v", lookup.Record)
	}
	_ = run
}

func TestSupervisedRunCancelWritesTerminalRecord(t *testing.T) {
	records, _ := RecordStoreAt(t.TempDir())
	project, target, lifecycle := startFixture(t)
	run, refusal := StartSupervisedRun(lifecycle, project, target, RunRoleExecutor, 1, "runner-a", 1,
		time.Second, &fakeLauncher{pid: 42}, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000}, 1000, nil, records)
	if refusal != nil {
		t.Fatal(refusal)
	}
	if err := run.CancelByUser(); err != nil && !errors.As(err, new(*SuperviseError)) {
		t.Fatal(err)
	}
	lookup := records.Lookup(target.RunID)
	if lookup.Record.Stage != string(Closed) || lookup.Record.Termination == nil {
		t.Fatalf("%+v", lookup.Record)
	}
}

func TestSupervisedRunRecordFollowsAcceptedReport(t *testing.T) {
	records, _ := RecordStoreAt(t.TempDir())
	project, target, lifecycle := startFixture(t)
	launcher := &fakeLauncher{pid: 42, lines: []string{"RESULT 1 ok"}}
	run, refusal := StartSupervisedRun(lifecycle, project, target, RunRoleExecutor, 1, "runner-a", 1,
		time.Second, launcher, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000}, 1000, nil, records)
	if refusal != nil {
		t.Fatal(refusal)
	}
	if _, err := run.ReadAndAcceptReport(time.Second); err != nil {
		t.Fatal(err)
	}
	lookup := records.Lookup(target.RunID)
	if lookup.Record.Stage != string(Reviewing) {
		t.Fatalf("%+v", lookup.Record)
	}
}

func TestStartSupervisedRunRefusesWhenRecordPersistFails(t *testing.T) {
	records, _ := RecordStoreAt(t.TempDir())
	bad := failingRecordPersister{}
	project, target, lifecycle := startFixture(t)
	launcher := &fakeLauncher{pid: 42}
	_, refusal := StartSupervisedRun(lifecycle, project, target, RunRoleExecutor, 1, "runner-a", 1,
		time.Second, launcher, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000}, 1000, nil, bad)
	if refusal == nil || refusal.Kind != StartRefusedByLease {
		t.Fatalf("got %v", refusal)
	}
	if launcher.stops == 0 {
		t.Fatal("record persist failure must reclaim the process")
	}
	_ = records
}

type failingRecordPersister struct{}

func (failingRecordPersister) Persist(*RunRecord) error { return ErrRecordMalformedOnDisk }
