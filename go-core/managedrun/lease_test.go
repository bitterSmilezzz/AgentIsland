package managedrun

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestLeasePolicyMustFitSeveralRenewalsPerTTL(t *testing.T) {
	for _, bad := range []LeasePolicy{{0, 1000}, {1000, 0}, {2999, 1000}, {2, 1}} {
		if err := bad.Validate(); !errors.Is(err, ErrLeaseTTLTooShort) && !errors.Is(err, ErrLeasePolicyInvalid) {
			t.Fatalf("policy %+v was accepted", bad)
		}
	}
	/* Exactly three intervals fit, which is the floor; one more millisecond is
	 * not required, so this one must pass. */
	if err := (LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000}).Validate(); err != nil {
		t.Fatalf("three renewals per TTL is the floor: %v", err)
	}
}

func TestLeaseRefusesEmptyIdentity(t *testing.T) {
	for _, pair := range [][2]string{{"", "executing"}, {"run-1", "   "}} {
		if _, err := OpenLease(pair[0], pair[1], nil, 0, LeasePolicy{TTLMs: 9000, RenewIntervalMs: 1000}); err == nil {
			t.Fatalf("empty identity accepted: %q %q", pair[0], pair[1])
		}
	}
}

func TestRenewIsMonotonicUnderAClockGoingBackwards(t *testing.T) {
	lease, err := OpenLease("run-1", "executing", nil, 5000, LeasePolicy{TTLMs: 9000, RenewIntervalMs: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if !lease.Renew(6000) {
		t.Fatal("a later instant must advance the lease")
	}
	if lease.RenewedAtMs != 6000 {
		t.Fatalf("renewed at %d", lease.RenewedAtMs)
	}
	if lease.Renew(4000) {
		t.Fatal("a backwards clock must not advance the lease")
	}
	if lease.RenewedAtMs != 6000 {
		t.Fatalf("the reference point moved backwards: %d", lease.RenewedAtMs)
	}
	if lease.Renewals != 2 {
		t.Fatalf("every beat counts, even a refused one: %d", lease.Renewals)
	}
}

func TestExpiryUsesTheTTLAndNotTheRenewalCount(t *testing.T) {
	lease, err := OpenLease("run-1", "executing", nil, 0, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if lease.Expired(3000) {
		t.Fatal("exactly at the TTL is not yet expired")
	}
	if !lease.Expired(3001) {
		t.Fatal("one millisecond past the TTL is expired")
	}
	lease.Renew(2000)
	if !lease.Expired(5001) {
		t.Fatal("the original TTL must have expired at 3001; the renewal moves it")
	}
	/* The renewal moved the reference point to 2000, so the lease stays alive
	 * until 5000 and expires one millisecond later. */
	if lease.Expired(5000) {
		t.Fatal("a renewed lease is alive at exactly one TTL after the renewal")
	}
	if !lease.Expired(5001) {
		t.Fatal("the renewed lease expires one TTL after the renewal")
	}
}

func TestUpdateRecordsTheCurrentStageAndProcess(t *testing.T) {
	pid := uint32(7)
	lease, err := OpenLease("run-1", "executing", nil, 0, LeasePolicy{TTLMs: 9000, RenewIntervalMs: 1000})
	if err != nil {
		t.Fatal(err)
	}
	lease.Update("reviewing", &pid)
	if lease.Stage != "reviewing" || lease.PID == nil || *lease.PID != 7 {
		t.Fatalf("snapshot must describe now: %+v", lease)
	}
	lease.Update("   ", nil)
	if lease.Stage != "reviewing" || lease.PID != nil {
		t.Fatalf("a blank stage is not a stage, a nil pid is: %+v", lease)
	}
}

func TestLeaseRoundTripsThroughTheOnDiskShape(t *testing.T) {
	pid := uint32(11)
	lease, err := OpenLease("run-1", "executing", &pid, 1234, LeasePolicy{TTLMs: 9000, RenewIntervalMs: 1000})
	if err != nil {
		t.Fatal(err)
	}
	lease.Renew(2345)
	data, err := json.Marshal(lease)
	if err != nil {
		t.Fatal(err)
	}
	var back RunLease
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if back.RunID != lease.RunID || back.Stage != lease.Stage || back.RenewedAtMs != 2345 || back.Renewals != 1 || back.Policy != lease.Policy || back.PID == nil || *back.PID != 11 {
		t.Fatalf("round trip lost a field: %+v", back)
	}
}

func TestLeaseRefusesAPolicyThatWouldKillLiveRuns(t *testing.T) {
	/* A record whose TTL cannot fit the renewals its own interval implies is
	 * rejected rather than trusted: accepting it would mark live runs orphaned. */
	data := []byte(`{"run_id":"run-1","stage":"executing","renewed_at_ms":0,"pid":null,"ttl_ms":1500,"renew_interval_ms":1000,"renewals":0}`)
	var lease RunLease
	if err := json.Unmarshal(data, &lease); !errors.Is(err, ErrLeaseTTLTooShort) {
		t.Fatalf("short TTL on disk: got %v, want lease_ttl_too_short_for_interval", err)
	}
	/* A missing field is not patched over with a default. */
	if err := json.Unmarshal([]byte(`{"run_id":"run-1","stage":"executing","renewed_at_ms":0,"pid":null,"renewals":0}`), &lease); err == nil {
		t.Fatal("a lease without its policy must be refused")
	}
}
