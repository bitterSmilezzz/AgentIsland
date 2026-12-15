// Package pushguard holds NOT-04's mobile-entry judgements: the device
// registry, one-time pairing codes, revocation, and bounded offline
// compensation. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/push_guard.rs.
//
// Pure judgement only: no APNs/FCM networking, no real mobile app, no deep
// links. Those need a mobile client and developer credentials.
package pushguard

import "strings"

// PushKind separates third-party channel pushes from a self-owned app's
// registered device. The requirement says the two must be separate: a relayed
// channel is not a device this registry manages.
type PushKind string

const (
	KindChannel   PushKind = "channel"
	KindNativeApp PushKind = "native_app"
)

// DeviceManaged reports whether this kind is governed by the device registry.
func (k PushKind) DeviceManaged() bool { return k == KindNativeApp }

// Device is one registered mobile device.
type Device struct {
	ID          string
	Platform    string
	DeviceToken string
	PairedAtMS  int64
	LastSeenMS  int64
	Revoked     bool
}

// PairingCode is a one-time code with an expiry.
type PairingCode struct {
	Code        string
	ExpiresAtMS int64
}

// Valid reports whether the code is still usable at nowMS (strictly before
// expiry).
func (p PairingCode) Valid(nowMS int64) bool { return nowMS < p.ExpiresAtMS }

// PendingPush is one notification waiting for an offline device.
type PendingPush struct {
	EventID     string
	CreatedAtMS int64
	Title       string
}

const (
	// CompensateCap is how many offline notifications one device keeps.
	CompensateCap = 20
	// CompensateWindowMS is how long an offline notification stays deliverable.
	CompensateWindowMS int64 = 24 * 60 * 60 * 1000
)

// PushRefusal is a fixed refusal code.
type PushRefusal string

const (
	RefusalDeviceNotFound    PushRefusal = "device_not_found"
	RefusalDeviceRevoked     PushRefusal = "device_revoked"
	RefusalChannelMisrouted  PushRefusal = "channel_misrouted"
	RefusalCompensateExpired PushRefusal = "compensate_expired"
)

// Registry is the in-memory device registry.
type Registry struct {
	devices map[string]*Device
	pairing *PairingCode
	pending map[string][]PendingPush
}

// New returns an empty registry.
func New() *Registry {
	return &Registry{devices: map[string]*Device{}, pending: map[string][]PendingPush{}}
}

// IssuePairingCode issues a one-time pairing code valid for ttlMS (at least 1s).
func (r *Registry) IssuePairingCode(code string, nowMS, ttlMS int64) {
	if ttlMS < 1000 {
		ttlMS = 1000
	}
	r.pairing = &PairingCode{Code: strings.TrimSpace(code), ExpiresAtMS: nowMS + ttlMS}
}

// RegisterWithCode registers a device using the pairing code. A wrong or
// expired code is refused; the same device id re-registers idempotently
// (updates token and last-seen, clears revocation); a successful registration
// consumes the code.
func (r *Registry) RegisterWithCode(code, deviceID, platform, deviceToken string, nowMS int64) (*Device, bool) {
	if r.pairing == nil || r.pairing.Code != code || !r.pairing.Valid(nowMS) {
		return nil, false
	}
	r.pairing = nil
	d, ok := r.devices[deviceID]
	if !ok {
		d = &Device{ID: deviceID, Platform: platform, PairedAtMS: nowMS}
		r.devices[deviceID] = d
	}
	d.DeviceToken = deviceToken
	d.LastSeenMS = nowMS
	d.Revoked = false
	return d, true
}

// Revoke marks a device revoked and drops its offline queue. It reports
// whether the device existed.
func (r *Registry) Revoke(deviceID string) bool {
	d, ok := r.devices[deviceID]
	if !ok {
		return false
	}
	d.Revoked = true
	delete(r.pending, deviceID)
	return true
}

// Precheck is the push-side gate: a channel push is misrouted on the device
// path; an unknown device is refused; a revoked device is refused immediately
// (no network retry — that is not a transient link problem).
func (r *Registry) Precheck(kind PushKind, deviceID string) (*Device, PushRefusal) {
	if !kind.DeviceManaged() {
		return nil, RefusalChannelMisrouted
	}
	d, ok := r.devices[deviceID]
	if !ok {
		return nil, RefusalDeviceNotFound
	}
	if d.Revoked {
		return nil, RefusalDeviceRevoked
	}
	return d, ""
}

// EnqueueOffline accumulates one offline notification for a device. A revoked
// device accumulates nothing. The same event id is not enqueued twice. Past
// CompensateCap the oldest entry is dropped.
func (r *Registry) EnqueueOffline(deviceID, eventID, title string, nowMS int64) {
	if d, ok := r.devices[deviceID]; ok && d.Revoked {
		return
	}
	queue := r.pending[deviceID]
	for _, p := range queue {
		if p.EventID == eventID {
			return
		}
	}
	if len(queue) >= CompensateCap {
		queue = queue[1:]
	}
	r.pending[deviceID] = append(queue, PendingPush{EventID: eventID, CreatedAtMS: nowMS, Title: title})
}

// DrainOffline returns the device's still-in-window notifications and clears
// the queue. Entries older than CompensateWindowMS are not compensated — a
// stale reminder is history, not a reminder.
func (r *Registry) DrainOffline(deviceID string, nowMS int64) []PendingPush {
	queue := r.pending[deviceID]
	delete(r.pending, deviceID)
	out := make([]PendingPush, 0, len(queue))
	for _, p := range queue {
		if nowMS-p.CreatedAtMS <= CompensateWindowMS {
			out = append(out, p)
		}
	}
	return out
}
