package managedrun

import (
	"errors"
	"testing"
	"time"
)

func TestSupervisedRunPersistsLeaseOnStart(t *testing.T) {
	store, err := LeaseStoreAt(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, target, lifecycle := startFixture(t)
	launcher := &fakeLauncher{pid: 42}
	run, refusal := StartSupervisedRun(lifecycle, project, target, RunRoleExecutor, 1, "runner-a", 1,
		time.Second, launcher, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000}, 1000, store, nil)
	if refusal != nil {
		t.Fatal(refusal)
	}
	disk, err := store.Read(target.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if disk.Stage != string(Executing) || disk.RenewedAtMs != 1000 {
		t.Fatalf("%+v", disk)
	}
	_ = run
}

func TestSupervisedRunHeartbeatMirrorsRenewalToDisk(t *testing.T) {
	store, err := LeaseStoreAt(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, target, lifecycle := startFixture(t)
	run, refusal := StartSupervisedRun(lifecycle, project, target, RunRoleExecutor, 1, "runner-a", 1,
		time.Second, &fakeLauncher{pid: 42}, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000}, 1000, store, nil)
	if refusal != nil {
		t.Fatal(refusal)
	}
	if !run.Heartbeat(2500) {
		t.Fatal("heartbeat must advance")
	}
	disk, err := store.Read(target.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if disk.RenewedAtMs != 2500 || disk.Renewals != 1 {
		t.Fatalf("%+v", disk)
	}
}

func TestSupervisedRunClearsLeaseWhenUserCancels(t *testing.T) {
	store, err := LeaseStoreAt(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, target, lifecycle := startFixture(t)
	run, refusal := StartSupervisedRun(lifecycle, project, target, RunRoleExecutor, 1, "runner-a", 1,
		time.Second, &fakeLauncher{pid: 42}, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000}, 1000, store, nil)
	if refusal != nil {
		t.Fatal(refusal)
	}
	if err := run.CancelByUser(); err != nil && !errors.As(err, new(*SuperviseError)) {
		t.Fatal(err)
	}
	_, err = store.Read(target.RunID)
	if !errors.Is(err, ErrLeaseNotFound) {
		t.Fatalf("terminal run must clear lease file: %v", err)
	}
}

func TestStartSupervisedRunRefusesWhenLeasePersistFails(t *testing.T) {
	store, err := LeaseStoreAt(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bad := failingPersister{store: store}
	project, target, lifecycle := startFixture(t)
	launcher := &fakeLauncher{pid: 42}
	_, refusal := StartSupervisedRun(lifecycle, project, target, RunRoleExecutor, 1, "runner-a", 1,
		time.Second, launcher, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000}, 1000, bad, nil)
	if refusal == nil || refusal.Kind != StartRefusedByLease {
		t.Fatalf("got %v", refusal)
	}
	if launcher.stops == 0 {
		t.Fatal("persist failure must reclaim the process")
	}
}

type failingPersister struct{ store *LeaseStore }

func (f failingPersister) Persist(*RunLease) error { return ErrLeaseMalformedOnDisk }
func (f failingPersister) Clear(string) error      { return nil }
