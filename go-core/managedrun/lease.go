package managedrun

import (
	"encoding/json"
	"errors"
	"strings"
)

// A run lease answers "is anyone still managing this run". Recovery reads it to
// decide what is orphaned, so the judgement and the driver have to agree: a TTL
// nothing renews makes every live run look abandoned.
//
// Three rules, ported from archive/rust-final-2026-11-29:app/src-tauri/src/managed_run_lease.rs:
//
//   - Renewal is the supervisor's heartbeat, not the runner's. A dead runner
//     with a live supervisor is still managed.
//   - The TTL must fit several renewals. Equality is not enough: one scheduling
//     hiccup would then decide a live run is an orphan, so the margin is a
//     hard rule rather than a note.
//   - Renewal is monotonic. A clock that went backwards must not move the
//     reference point backwards with it.

// MinRenewalsPerTTL is how many renewals a TTL must fit. Three, not two: with
// two, one missed beat lands exactly on the boundary.
const MinRenewalsPerTTL = 3

var (
	ErrLeasePolicyInvalid = errors.New("lease_policy_invalid")
	ErrLeaseTTLTooShort   = errors.New("lease_ttl_too_short_for_interval")
)

// LeasePolicy holds the two numbers that can only be judged together.
type LeasePolicy struct {
	TTLMs           int64 `json:"ttl_ms"`
	RenewIntervalMs int64 `json:"renew_interval_ms"`
}

// Validate refuses a policy that would kill live runs.
func (p LeasePolicy) Validate() error {
	if p.TTLMs <= 0 || p.RenewIntervalMs <= 0 {
		return ErrLeasePolicyInvalid
	}
	if p.TTLMs < p.RenewIntervalMs*MinRenewalsPerTTL {
		return ErrLeaseTTLTooShort
	}
	return nil
}

// RunLease is one run's lease as the supervisor holds it.
type RunLease struct {
	RunID       string      `json:"run_id"`
	Stage       string      `json:"stage"`
	PID         *uint32     `json:"pid"`
	RenewedAtMs int64       `json:"renewed_at_ms"`
	Policy      LeasePolicy `json:"policy"`
	Renewals    uint64      `json:"renewals"`
}

// OpenLease starts a lease at a caller-supplied instant, so tests never sleep.
func OpenLease(runID, stage string, pid *uint32, nowMs int64, policy LeasePolicy) (*RunLease, error) {
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(runID) == "" || strings.TrimSpace(stage) == "" {
		return nil, ErrLeasePolicyInvalid
	}
	return &RunLease{RunID: runID, Stage: stage, PID: pid, RenewedAtMs: nowMs, Policy: policy}, nil
}

// Renew counts the beat and advances the instant only forward. It reports
// whether the instant moved: a false answer is a clock anomaly the caller may
// log, but it must keep renewing — stopping would declare the run dead.
func (l *RunLease) Renew(nowMs int64) bool {
	l.Renewals++
	if nowMs > l.RenewedAtMs {
		l.RenewedAtMs = nowMs
		return true
	}
	return false
}

// Update records the current stage and pid; a snapshot must describe now, not
// the moment the lease opened.
func (l *RunLease) Update(stage string, pid *uint32) {
	if strings.TrimSpace(stage) != "" {
		l.Stage = stage
	}
	l.PID = pid
}

// Expired reports whether a run stopped being managed by nowMs.
func (l *RunLease) Expired(nowMs int64) bool {
	return nowMs-l.RenewedAtMs > l.Policy.TTLMs
}

// Snapshot exports what recovery reads from disk.
func (l *RunLease) Snapshot() RunSnapshot {
	return RunSnapshot{
		RunID:          l.RunID,
		Stage:          l.Stage,
		LeaseRenewedMs: l.RenewedAtMs,
		PID:            l.PID,
	}
}

// leaseWire is the on-disk shape: flat fields, no nesting, so the reader stays
// small. The policy is stored flat and rebuilt on the way in.
type leaseWire struct {
	RunID       string  `json:"run_id"`
	Stage       string  `json:"stage"`
	PID         *uint32 `json:"pid"`
	RenewedAtMs int64   `json:"renewed_at_ms"`
	TTLMs       int64   `json:"ttl_ms"`
	IntervalMs  int64   `json:"renew_interval_ms"`
	Renewals    uint64  `json:"renewals"`
}

// MarshalJSON writes the flat on-disk shape.
func (l RunLease) MarshalJSON() ([]byte, error) {
	return json.Marshal(leaseWire{l.RunID, l.Stage, l.PID, l.RenewedAtMs, l.Policy.TTLMs, l.Policy.RenewIntervalMs, l.Renewals})
}

// UnmarshalJSON accepts a lease only when every field is present and the policy
// still validates: a partly readable lease is refused rather than patched.
func (l *RunLease) UnmarshalJSON(data []byte) error {
	var wire leaseWire
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	policy := LeasePolicy{TTLMs: wire.TTLMs, RenewIntervalMs: wire.IntervalMs}
	if err := policy.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(wire.RunID) == "" || strings.TrimSpace(wire.Stage) == "" {
		return ErrLeasePolicyInvalid
	}
	l.RunID, l.Stage, l.PID, l.RenewedAtMs, l.Policy, l.Renewals = wire.RunID, wire.Stage, wire.PID, wire.RenewedAtMs, policy, wire.Renewals
	return nil
}
