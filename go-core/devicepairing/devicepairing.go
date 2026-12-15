// Package devicepairing holds TASK-12's cross-device pairing judgements:
// single-use expiring pairing codes, per-kind capability differences, and a
// single owner for a write claim. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/device_pairing.rs.
//
// Pure judgement only: no QR image, no server, no storage. Distinct from
// NOT-04's push device registry — this layer answers "which device became a
// trusted end" and "what can each end do", not "where does a push go".
package devicepairing

// DeviceKind is the kind of terminal.
type DeviceKind string

const (
	KindDesktop DeviceKind = "desktop"
	KindMobile  DeviceKind = "mobile"
	KindWeb     DeviceKind = "web"
)

func (k DeviceKind) String() string { return string(k) }

// Capability is one action a terminal can perform.
type Capability string

const (
	CapReadTasks      Capability = "read_tasks"
	CapReadPlan       Capability = "read_plan"
	CapAnswer         Capability = "answer"
	CapTriggerRun     Capability = "trigger_run"
	CapManageMachines Capability = "manage_machines"
	CapReceivePush    Capability = "receive_push"
)

// CapabilitiesFor returns the fixed capability set of a terminal kind.
func CapabilitiesFor(kind DeviceKind) []Capability {
	switch kind {
	case KindDesktop:
		return []Capability{CapReadTasks, CapReadPlan, CapAnswer, CapTriggerRun, CapManageMachines, CapReceivePush}
	case KindMobile:
		return []Capability{CapReadTasks, CapReadPlan, CapAnswer, CapReceivePush}
	case KindWeb:
		return []Capability{CapReadTasks, CapReadPlan, CapAnswer}
	}
	return nil
}

// CapabilityDiff is the honest capability statement for one terminal kind:
// what it can do and what it cannot (listed, not silently hidden).
type CapabilityDiff struct {
	Kind        DeviceKind
	Available   []Capability
	Unavailable []Capability
}

func (d CapabilityDiff) Supports(c Capability) bool {
	for _, a := range d.Available {
		if a == c {
			return true
		}
	}
	return false
}

// CapabilityDiffFor computes a kind's difference against the full set (desktop).
func CapabilityDiffFor(kind DeviceKind) CapabilityDiff {
	available := CapabilitiesFor(kind)
	full := CapabilitiesFor(KindDesktop)
	unavailable := make([]Capability, 0, len(full))
	for _, c := range full {
		if d := (CapabilityDiff{Available: available}); !d.Supports(c) {
			unavailable = append(unavailable, c)
		}
	}
	return CapabilityDiff{Kind: kind, Available: available, Unavailable: unavailable}
}

// PairingRefusal is a fixed refusal code.
type PairingRefusal string

const (
	RefusalCodeInvalid            PairingRefusal = "code_invalid"
	RefusalCodeExpired            PairingRefusal = "code_expired"
	RefusalClaimHeldByOtherDevice PairingRefusal = "claim_held_by_other_device"
)

// PairingCode is one code, single use and expiring.
type PairingCode struct {
	Code        string
	IssuedAtMS  int64
	ExpiresAtMS int64
	Used        bool
}

// PairingCodeTTLMS is the default pairing-code lifetime: 120 seconds.
const PairingCodeTTLMS int64 = 120 * 1000

// PairingManager is the in-memory pairing judgement state.
type PairingManager struct {
	codes   []PairingCode
	devices map[string]DeviceKind
	claims  map[string]string
}

// New returns an empty manager.
func New() *PairingManager {
	return &PairingManager{devices: map[string]DeviceKind{}, claims: map[string]string{}}
}

// IssueCode issues one pairing code valid until now+ttl (ttl at least 1s).
func (m *PairingManager) IssueCode(code string, nowMS, ttlMS int64) {
	if ttlMS < 1000 {
		ttlMS = 1000
	}
	m.codes = append(m.codes, PairingCode{Code: code, IssuedAtMS: nowMS, ExpiresAtMS: nowMS + ttlMS})
}

// Pair binds a device using a code. The code must exist, be unused (a replay
// is refused) and not expired; a successful pair consumes it immediately.
func (m *PairingManager) Pair(code, deviceID string, kind DeviceKind, nowMS int64) (DeviceKind, PairingRefusal) {
	idx := -1
	for i := range m.codes {
		if m.codes[i].Code == code {
			idx = i
			break
		}
	}
	if idx < 0 {
		return "", RefusalCodeInvalid
	}
	entry := &m.codes[idx]
	if entry.Used {
		return "", RefusalCodeInvalid
	}
	if nowMS >= entry.ExpiresAtMS {
		return "", RefusalCodeExpired
	}
	entry.Used = true
	m.devices[deviceID] = kind
	return kind, ""
}

// DeviceSupports reports whether a paired device has a capability. An unpaired
// device has none.
func (m *PairingManager) DeviceSupports(deviceID string, c Capability) bool {
	kind, ok := m.devices[deviceID]
	if !ok {
		return false
	}
	for _, available := range CapabilitiesFor(kind) {
		if available == c {
			return true
		}
	}
	return false
}

// Claim takes the write ownership of a claim for a device. The first caller
// owns it; the same device may continue; another device is refused.
func (m *PairingManager) Claim(claimID, deviceID string) PairingRefusal {
	if holder, held := m.claims[claimID]; held {
		if holder != deviceID {
			return RefusalClaimHeldByOtherDevice
		}
		return ""
	}
	m.claims[claimID] = deviceID
	return ""
}

// ClaimsHeld is how many claims a device currently holds.
func (m *PairingManager) ClaimsHeld(deviceID string) int {
	n := 0
	for _, holder := range m.claims {
		if holder == deviceID {
			n++
		}
	}
	return n
}
