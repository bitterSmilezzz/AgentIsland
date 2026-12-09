package connections

import (
	"testing"
)

// PlaintextCredentialAllowed is the save-time gate for a connection that would
// send a credential over a channel that is not TLS. It had no case of its own,
// and it consults three independent destinations: the base URL (only when the
// connection actually authenticates), the refresh endpoint, and the quota
// endpoint. Each destination can leak the same secret, so each is a separate
// way for the gate to be wrong.
//
// The three properties worth pinning are that an insecure destination refuses
// the save, that a connection with no authentication is allowed over plaintext
// (there is no credential to leak), and that a loopback HTTP destination is
// treated as secure — the product accepts it elsewhere, so the gate must agree
// rather than contradict the rest of the system.

func httpConnection(baseURL string, auth AuthScheme) Connection {
	return Connection{ID: "conn-1", Kind: Kind("magpie"), Name: "N", BaseURL: baseURL, Auth: auth}
}

func TestPlaintextCredentialIsRefusedWhenTheDestinationIsNotTLS(t *testing.T) {
	cases := []struct {
		name string
		item Connection
	}{
		{"remote plaintext base url with bearer", httpConnection("http://gw.example.invalid/v1", BearerAuth())},
		{"remote plaintext base url with header auth", httpConnection("http://gw.example.invalid/v1", HeaderAuth("X-Api-Key"))},
		{"refresh endpoint is plaintext",
			Connection{BaseURL: "https://gw.example.invalid/v1", Auth: BearerAuth(),
				Refresh: &Refresh{TokenURL: "http://idp.example.invalid/token", ClientID: "c", RefreshTokenEnv: "TOKEN"}}},
		{"quota endpoint is plaintext",
			Connection{BaseURL: "https://gw.example.invalid/v1", Auth: BearerAuth(),
				Quota: &QuotaConfig{Endpoint: "http://gw.example.invalid/quota", BalancePath: "data.x"}}},
		{"unparseable base url",
			Connection{BaseURL: "://not a url", Auth: BearerAuth()}},
		{"non-http scheme",
			Connection{BaseURL: "ftp://gw.example.invalid/v1", Auth: BearerAuth()}},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			if PlaintextCredentialAllowed(item.item) {
				t.Fatalf("%s was allowed to save a plaintext credential", item.name)
			}
		})
	}
}

func TestPlaintextIsAllowedWhenThereIsNoCredentialToLeak(t *testing.T) {
	// A connection with no authentication carries nothing secret in transit, so
	// refusing it would block a legitimate local or public service for no gain.
	// The gate must key on the authentication, not on the scheme alone.
	if !PlaintextCredentialAllowed(httpConnection("http://gw.example.invalid/v1", NoneAuth())) {
		t.Fatal("an unauthenticated plaintext connection was refused")
	}
	// And an http connection with no auth but with a plaintext refresh endpoint
	// is still... refused? No: a refresh endpoint is only consulted by the
	// authenticated refresh flow, and this connection has no auth at all. The
	// gate is written to refuse it regardless, so that is the current contract
	// and it is harmless — recording it here keeps the behaviour from drifting
	// silently in either direction.
	withRefresh := Connection{BaseURL: "http://gw.example.invalid/v1", Auth: NoneAuth(),
		Refresh: &Refresh{TokenURL: "http://idp.example.invalid/token"}}
	if PlaintextCredentialAllowed(withRefresh) {
		t.Fatal("the current contract refuses even an unauthenticated plaintext refresh endpoint; a change here must be deliberate")
	}
}

func TestLoopbackPlaintextIsSecureForTheGateToo(t *testing.T) {
	// The rest of the product accepts http on loopback. If this gate disagreed
	// it would refuse to save the very configuration the connect path supports,
	// and the user would see "saved" and "cannot connect" depending on which
	// check ran.
	for _, baseURL := range []string{
		"http://127.0.0.1:8080/v1",
		"http://localhost:8080/v1",
		"http://[::1]:8080/v1",
	} {
		if !PlaintextCredentialAllowed(httpConnection(baseURL, BearerAuth())) {
			t.Fatalf("loopback %s was refused", baseURL)
		}
	}
	// A hostname that merely contains "localhost" is not loopback: the check
	// parses the host, so this must still be refused.
	if PlaintextCredentialAllowed(httpConnection("http://localhost.evil.invalid/v1", BearerAuth())) {
		t.Fatal("a hostname containing localhost was treated as loopback")
	}
}

func TestHTTPSIsAlwaysAllowed(t *testing.T) {
	// TLS is the answer to every case above, so it must not be caught by any of
	// the three destination checks.
	if !PlaintextCredentialAllowed(httpConnection("https://gw.example.invalid/v1", BearerAuth())) {
		t.Fatal("an https connection was refused")
	}
	withRefresh := Connection{BaseURL: "https://gw.example.invalid/v1", Auth: BearerAuth(),
		Refresh: &Refresh{TokenURL: "https://idp.example.invalid/token"}}
	if !PlaintextCredentialAllowed(withRefresh) {
		t.Fatal("an https connection with a refresh endpoint was refused")
	}
	withQuota := Connection{BaseURL: "https://gw.example.invalid/v1", Auth: BearerAuth(),
		Quota: &QuotaConfig{Endpoint: "https://gw.example.invalid/quota"}}
	if !PlaintextCredentialAllowed(withQuota) {
		t.Fatal("an https connection with a quota endpoint was refused")
	}
}
