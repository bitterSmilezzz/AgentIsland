package managedrun

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func openStore(t *testing.T) *LeaseStore {
	t.Helper()
	store, err := LeaseStoreAt(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestLeaseStoreWriteAndReadRoundTrip(t *testing.T) {
	store := openStore(t)
	pid := uint32(9)
	lease, err := OpenLease("run-abc", string(Executing), &pid, 1000, LeasePolicy{TTLMs: 9000, RenewIntervalMs: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write(lease); err != nil {
		t.Fatal(err)
	}
	back, err := store.Read("run-abc")
	if err != nil {
		t.Fatal(err)
	}
	if back.RenewedAtMs != 1000 || back.Stage != string(Executing) {
		t.Fatalf("%+v", back)
	}
}

func TestLeaseStoreMissingIsNotUnreadable(t *testing.T) {
	store := openStore(t)
	_, err := store.Read("run-missing")
	if !errors.Is(err, ErrLeaseNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestLeaseStoreRejectsIdentityMismatchOnRead(t *testing.T) {
	store := openStore(t)
	path := filepath.Join(store.root, "run-a.lease.json")
	if err := os.WriteFile(path, []byte(`{"run_id":"run-b","stage":"executing","renewed_at_ms":0,"pid":null,"ttl_ms":9000,"renew_interval_ms":1000,"renewals":0}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := store.Read("run-a")
	if !errors.Is(err, ErrLeaseMalformedOnDisk) {
		t.Fatalf("got %v", err)
	}
}

func TestLeaseStoreScanIgnoresStagingArtifacts(t *testing.T) {
	store := openStore(t)
	lease, _ := OpenLease("run-1", string(Executing), nil, 0, LeasePolicy{TTLMs: 9000, RenewIntervalMs: 1000})
	if err := store.Write(lease); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.root, "run-1.lease.json.staged"), []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := store.Scan()
	if err != nil || len(entries) != 1 || entries[0].Lease == nil {
		t.Fatalf("scan: %v %+v", err, entries)
	}
}

func TestLeaseStoreSweepUsesEachLeasesOwnTTL(t *testing.T) {
	store := openStore(t)
	fresh, _ := OpenLease("alive", string(Executing), nil, 5000, LeasePolicy{TTLMs: 9000, RenewIntervalMs: 1000})
	stale, _ := OpenLease("orphan", string(Executing), nil, 0, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000})
	_ = store.Write(fresh)
	_ = store.Write(stale)
	sweep, err := store.Sweep(3001)
	if err != nil {
		t.Fatal(err)
	}
	if len(sweep.Orphaned) != 1 || sweep.Orphaned[0] != "orphan" {
		t.Fatalf("orphaned: %+v", sweep.Orphaned)
	}
	if len(sweep.Alive) != 1 || sweep.Alive[0] != "alive" {
		t.Fatalf("alive: %+v", sweep.Alive)
	}
}

func TestLeaseStoreClearRemovesFinishedRuns(t *testing.T) {
	store := openStore(t)
	lease, _ := OpenLease("run-x", string(Executing), nil, 0, LeasePolicy{TTLMs: 9000, RenewIntervalMs: 1000})
	_ = store.Write(lease)
	if err := store.Clear("run-x"); err != nil {
		t.Fatal(err)
	}
	_, err := store.Read("run-x")
	if !errors.Is(err, ErrLeaseNotFound) {
		t.Fatal(err)
	}
}

func TestLeaseStoreUnreadableOversizeFile(t *testing.T) {
	store := openStore(t)
	path := filepath.Join(store.root, "big.lease.json")
	body := make([]byte, maxLeaseBytes+1)
	for i := range body {
		body[i] = 'x'
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := store.Read("big")
	if !errors.Is(err, ErrLeaseUnreadableOnDisk) {
		t.Fatalf("got %v", err)
	}
}
func TestLeaseStoreSweepHonoursTheLeasesPolicyTTL(t *testing.T) {
	store := openStore(t)
	lease, _ := OpenLease("long-ttl", string(Executing), nil, 9500, LeasePolicy{TTLMs: 9000, RenewIntervalMs: 1000})
	if err := store.Write(lease); err != nil {
		t.Fatal(err)
	}
	sweep, err := store.Sweep(10000)
	if err != nil {
		t.Fatal(err)
	}
	if len(sweep.Alive) != 1 || sweep.Alive[0] != "long-ttl" {
		t.Fatalf("a young lease must stay alive: %+v", sweep)
	}
}
func TestLeaseStoreScanSkipsUnsafeFileNames(t *testing.T) {
	store := openStore(t)
	if err := os.WriteFile(filepath.Join(store.root, "bad!.lease.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := store.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("unsafe lease file names must not be scanned: %+v", entries)
	}
}
