package server

import (
	"net/http"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

// TestTokenAddressLimitIsEnforcedEndToEnd pins the fourth token limit on the
// real request path. Expiry, budget and model scope all have end-to-end
// evidence; the address list had none, so a refusal that only existed in the
// pure rule would have looked identical to one wired in.
func TestTokenAddressLimitIsEnforcedEndToEnd(t *testing.T) {
	up, seen := upstreamRecorder(t)
	cfg := testConfig(up.URL)
	// httptest.NewRequest sets RemoteAddr to 192.0.2.1:1234, which is the client
	// address this surface actually sees. Declaring the loopback address here
	// would make the test pass for the wrong reason — the request would be denied
	// and the failure would look like a wiring bug.
	cfg.Tokens[0].AllowIPs = []string{"192.0.2.1"}
	s := newTestServer(t, cfg)
	if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("an allowed address must pass: %d %q", w.Code, w.Body.String())
	}
	if len(*seen) != 1 {
		t.Fatalf("the allowed request must reach the upstream: %d", len(*seen))
	}
}

// TestTokenAddressDeniedRefusesBeforeSending pins the refusal itself, and that
// it happens before the upstream sees anything: a request from an unlisted
// address must not spend an upstream call.
func TestTokenAddressDeniedRefusesBeforeSending(t *testing.T) {
	up, seen := upstreamRecorder(t)
	cfg := testConfig(up.URL)
	cfg.Tokens[0].AllowIPs = []string{"10.9.9.9"}
	s := newTestServer(t, cfg)
	w := ask(t, s, chatAsk)
	if w.Code != http.StatusForbidden {
		t.Fatalf("an unlisted address must be refused: %d %q", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), gateway.TokenAddressDenied) {
		t.Fatalf("the refusal must name the code: %s", w.Body.String())
	}
	if len(*seen) != 0 {
		t.Fatalf("nothing may reach the upstream from a denied address: %d", len(*seen))
	}
	if entries := reconcile(t, s); len(entries) != 0 {
		t.Fatalf("a refused request writes no ledger entry: %+v", entries)
	}
}
