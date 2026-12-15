package pushguard

import (
	"fmt"
	"testing"
)

func registered(t *testing.T, r *Registry) {
	t.Helper()
	r.IssuePairingCode("code-1", 1000, 60000)
	if _, ok := r.RegisterWithCode("code-1", "dev-1", "ios", "token-a", 1000); !ok {
		t.Fatal("registration must succeed with a fresh pairing code")
	}
}

func TestChannelPushIsNotDeviceManaged(t *testing.T) {
	r := New()
	if _, code := r.Precheck(KindChannel, "any-id"); code != RefusalChannelMisrouted {
		t.Fatalf("a channel push must be refused on the device path, got %q", code)
	}
	if KindChannel.DeviceManaged() {
		t.Fatal("a channel push is not governed by the device registry")
	}
	if !KindNativeApp.DeviceManaged() {
		t.Fatal("the native app kind is device managed")
	}
}

func TestPairingCodeIsOneTimeAndExpires(t *testing.T) {
	r := New()
	r.IssuePairingCode("123456", 1000, 60000)
	if _, ok := r.RegisterWithCode("123456", "dev-1", "ios", "token-a", 2000); !ok {
		t.Fatal("a fresh code must register")
	}
	// One-time: the same code again is refused.
	if _, ok := r.RegisterWithCode("123456", "dev-2", "ios", "token-b", 2000); ok {
		t.Fatal("a consumed pairing code must not register a second device")
	}
	// An expired code is refused.
	r.IssuePairingCode("999999", 1000, 10000)
	if _, ok := r.RegisterWithCode("999999", "dev-3", "android", "token-c", 20000); ok {
		t.Fatal("an expired pairing code must be refused")
	}
	// A wrong code is refused.
	r.IssuePairingCode("222222", 1000, 60000)
	if _, ok := r.RegisterWithCode("333333", "dev-4", "ios", "token-d", 2000); ok {
		t.Fatal("a wrong pairing code must be refused")
	}
	// Expiry boundary: exactly at expires_at it is no longer valid.
	if (PairingCode{Code: "x", ExpiresAtMS: 5000}).Valid(5000) {
		t.Fatal("the expiry instant itself must be invalid")
	}
	// A ttl under 1s is raised to 1s.
	r.IssuePairingCode("555555", 0, 1)
	if _, ok := r.RegisterWithCode("555555", "dev-5", "ios", "token-e", 999); !ok {
		t.Fatal("a sub-second ttl must still last at least one second")
	}
}

func TestRevokedDeviceRefusesPushImmediately(t *testing.T) {
	r := New()
	registered(t, r)
	if _, code := r.Precheck(KindNativeApp, "dev-1"); code != "" {
		t.Fatalf("a live device must pass, got %q", code)
	}
	if !r.Revoke("dev-1") {
		t.Fatal("revoking a known device must report true")
	}
	if _, code := r.Precheck(KindNativeApp, "dev-1"); code != RefusalDeviceRevoked {
		t.Fatalf("a revoked device must be refused immediately, got %q", code)
	}
	if r.Revoke("missing-device") {
		t.Fatal("revoking an unknown device must report false")
	}
	// Unknown device, known kind: device_not_found (not revoked).
	if _, code := r.Precheck(KindNativeApp, "other"); code != RefusalDeviceNotFound {
		t.Fatalf("an unknown device must be device_not_found, got %q", code)
	}
}

func TestReregisteringTheSameDeviceIsIdempotentAndClearsRevocation(t *testing.T) {
	r := New()
	registered(t, r)
	r.Revoke("dev-1")
	r.IssuePairingCode("code-2", 5000, 60000)
	d, ok := r.RegisterWithCode("code-2", "dev-1", "ios", "token-new", 5000)
	if !ok {
		t.Fatal("re-pairing a revoked device must be allowed")
	}
	if d.DeviceToken != "token-new" || d.Revoked || d.LastSeenMS != 5000 {
		t.Fatalf("re-registration must update the token and clear revocation: %+v", d)
	}
	if len(r.devices) != 1 {
		t.Fatalf("the same device id must not produce a second instance: %d", len(r.devices))
	}
	// PairedAt stays the first pairing's timestamp.
	if d.PairedAtMS != 1000 {
		t.Fatalf("paired_at must keep the first pairing: %d", d.PairedAtMS)
	}
}

func TestOfflineCompensationIsBoundedDedupeAndDropsExpired(t *testing.T) {
	r := New()
	registered(t, r)

	// 25 distinct events: cap 20 drops the oldest five.
	for i := 0; i < 25; i++ {
		r.EnqueueOffline("dev-1", fmt.Sprintf("evt-%d", i), fmt.Sprintf("notice %d", i), int64(2000+i))
	}
	// Same event id is not enqueued twice.
	r.EnqueueOffline("dev-1", "evt-24", "replay", 3000)

	drained := r.DrainOffline("dev-1", 3000)
	if len(drained) != CompensateCap {
		t.Fatalf("cap must bound the queue: %d", len(drained))
	}
	if drained[0].EventID != "evt-5" {
		t.Fatalf("the oldest five must be evicted, first is %q", drained[0].EventID)
	}
	if drained[len(drained)-1].EventID != "evt-24" {
		t.Fatalf("last is %q", drained[len(drained)-1].EventID)
	}
	// Draining clears the queue.
	if again := r.DrainOffline("dev-1", 3000); len(again) != 0 {
		t.Fatalf("a drained queue must be empty: %d", len(again))
	}

	// An entry older than the 24h window is not compensated.
	r.EnqueueOffline("dev-1", "old-1", "yesterday", 10000)
	if expired := r.DrainOffline("dev-1", 10000+CompensateWindowMS+1000); len(expired) != 0 {
		t.Fatalf("an out-of-window notification must not be compensated: %+v", expired)
	}
	// Exactly at the window's edge it still is compensated (<= window).
	r.EnqueueOffline("dev-1", "edge-1", "at the edge", 10000)
	if edge := r.DrainOffline("dev-1", 10000+CompensateWindowMS); len(edge) != 1 {
		t.Fatalf("an entry exactly at the window edge must still be delivered: %d", len(edge))
	}
}

func TestRevokedDeviceAccumulatesNoOfflineNotifications(t *testing.T) {
	r := New()
	registered(t, r)
	r.Revoke("dev-1")
	r.EnqueueOffline("dev-1", "evt-a", "after revoke", 5000)
	if got := r.DrainOffline("dev-1", 5000); len(got) != 0 {
		t.Fatalf("a revoked device must accumulate nothing: %+v", got)
	}
	// Revoking also drops what was queued before the revocation.
	r2 := New()
	registered(t, r2)
	r2.EnqueueOffline("dev-1", "evt-b", "before revoke", 5000)
	r2.Revoke("dev-1")
	if got := r2.DrainOffline("dev-1", 5000); len(got) != 0 {
		t.Fatalf("revocation must clear the offline queue: %+v", got)
	}
}
