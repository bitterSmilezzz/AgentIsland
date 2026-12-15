package devicepairing

import "testing"

func TestPairingCodeIsSingleUseAndExpires(t *testing.T) {
	m := New()
	m.IssueCode("QR-123", 1000, PairingCodeTTLMS)
	if kind, refusal := m.Pair("QR-123", "phone-1", KindMobile, 2000); refusal != "" || kind != KindMobile {
		t.Fatalf("a fresh code must pair: %q %q", kind, refusal)
	}
	// Replay: the same code scanned again is refused.
	if _, refusal := m.Pair("QR-123", "phone-2", KindMobile, 3000); refusal != RefusalCodeInvalid {
		t.Fatalf("a used code must be refused as invalid, got %q", refusal)
	}
	// Expired code.
	m2 := New()
	m2.IssueCode("QR-OLD", 1000, PairingCodeTTLMS)
	if _, refusal := m2.Pair("QR-OLD", "phone-3", KindMobile, 1000+PairingCodeTTLMS+1); refusal != RefusalCodeExpired {
		t.Fatalf("an expired code must be code_expired, got %q", refusal)
	}
	// Boundary: at expires_at it is already expired.
	m3 := New()
	m3.IssueCode("QR-E", 1000, 5000)
	if _, refusal := m3.Pair("QR-E", "phone-4", KindMobile, 6000); refusal != RefusalCodeExpired {
		t.Fatalf("the expiry instant itself must count as expired, got %q", refusal)
	}
	// An unknown code is invalid.
	if _, refusal := m.Pair("nope", "phone-5", KindMobile, 3000); refusal != RefusalCodeInvalid {
		t.Fatalf("an unknown code must be code_invalid, got %q", refusal)
	}
	// A ttl below 1s is raised to 1s.
	m4 := New()
	m4.IssueCode("QR-MIN", 0, 1)
	if _, refusal := m4.Pair("QR-MIN", "phone-6", KindMobile, 999); refusal != "" {
		t.Fatalf("a sub-second ttl must still last at least one second: %q", refusal)
	}
}

func TestCapabilityDifferencesAreExplicitPerKind(t *testing.T) {
	mobile := CapabilityDiffFor(KindMobile)
	if !mobile.Supports(CapAnswer) || mobile.Supports(CapTriggerRun) || mobile.Supports(CapManageMachines) {
		t.Fatalf("mobile set wrong: %+v", mobile)
	}
	if len(mobile.Unavailable) != 2 {
		t.Fatalf("unavailable capabilities must be listed explicitly: %+v", mobile.Unavailable)
	}
	web := CapabilityDiffFor(KindWeb)
	if !web.Supports(CapReadPlan) || web.Supports(CapReceivePush) {
		t.Fatalf("web set wrong: %+v", web)
	}
	found := false
	for _, c := range web.Unavailable {
		if c == CapReceivePush {
			found = true
		}
	}
	if !found {
		t.Fatal("web must list receive_push as unavailable")
	}
	desktop := CapabilityDiffFor(KindDesktop)
	if len(desktop.Unavailable) != 0 || len(desktop.Available) != 6 {
		t.Fatalf("desktop is the full set: %+v", desktop)
	}
}

func TestPairedDeviceGetsOnlyItsOwnCapabilities(t *testing.T) {
	m := New()
	m.IssueCode("QR-1", 1000, PairingCodeTTLMS)
	if _, r := m.Pair("QR-1", "phone-1", KindMobile, 2000); r != "" {
		t.Fatal(r)
	}
	if !m.DeviceSupports("phone-1", CapReadPlan) {
		t.Fatal("a mobile device can read plans")
	}
	if m.DeviceSupports("phone-1", CapTriggerRun) {
		t.Fatal("a mobile device must not trigger runs")
	}
	if m.DeviceSupports("stranger", CapReadTasks) {
		t.Fatal("an unpaired device has no capability")
	}
}

func TestWriteClaimBelongsToOneDeviceOnly(t *testing.T) {
	m := New()
	if r := m.Claim("claim-1", "phone-1"); r != "" {
		t.Fatal(r)
	}
	if r := m.Claim("claim-1", "phone-1"); r != "" {
		t.Fatal("the same device may continue")
	}
	if r := m.Claim("claim-1", "phone-2"); r != RefusalClaimHeldByOtherDevice {
		t.Fatalf("another device must be refused, got %q", r)
	}
	if n := m.ClaimsHeld("phone-1"); n != 1 {
		t.Fatalf("claims held: %d", n)
	}
	if n := m.ClaimsHeld("phone-2"); n != 0 {
		t.Fatalf("a refused claim must not count: %d", n)
	}
	// A different claim id is a fresh ownership race.
	if r := m.Claim("claim-2", "phone-2"); r != "" {
		t.Fatal("a new claim id may be taken by another device")
	}
	if n := m.ClaimsHeld("phone-1"); n != 1 {
		t.Fatalf("claims held after second claim: %d", n)
	}
}
