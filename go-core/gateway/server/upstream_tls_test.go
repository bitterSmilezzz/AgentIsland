package server

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestUpstreamTransportPinsTLS12 pins the properties SEC-01's "TLS/认证" clause is
// about, on the transport the gateway actually sends credentials over.
//
// Why a gate rather than a comment: the previous code used http.DefaultTransport,
// whose TLSClientConfig is nil. A nil config does not mean "safe default" — it means
// "whatever the runtime still accepts", and Go still completes a TLS 1.0 handshake.
// Nothing in the repository asserted the floor, so removing it would not turn any
// check red.
func TestUpstreamTransportPinsTLS12(t *testing.T) {
	transport := upstreamTransport()
	if transport.TLSClientConfig == nil {
		t.Fatal("the upstream transport must carry an explicit TLS config, not nil")
	}
	if transport.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Fatalf("TLS floor is %#x, want %#x", transport.TLSClientConfig.MinVersion, tls.VersionTLS12)
	}
	// InsecureSkipVerify would make the floor cosmetic: the credential would go to
	// whoever answered the handshake.
	if transport.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("upstream TLS must keep verifying certificates")
	}

	// The wiring assertion. Without it the two cases above pass while production
	// quietly keeps http.DefaultTransport: the factory would be dead code that no
	// caller uses, and dropping "Transport: upstreamTransport()" from New would turn
	// no check red. Assert on the server New actually built, not on the factory.
	server := newTestServer(t, testConfig("https://example.invalid"))
	wired, ok := server.client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("the gateway client must use its own transport, got %T", server.client.Transport)
	}
	if wired.TLSClientConfig == nil || wired.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Fatalf("New must wire the pinned transport, got TLS config %+v", wired.TLSClientConfig)
	}
}

// TestGatewayRefusesAnUpstreamThatOnlySpeaksTLS10 is the behavioural half: a server
// limited to TLS 1.0 must be rejected during the handshake. That is the difference
// between "we set a field" and "a weak upstream cannot be talked to".
func TestGatewayRefusesAnUpstreamThatOnlySpeaksTLS10(t *testing.T) {
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(chatReply))
	}))
	upstream.TLS = &tls.Config{MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS10}
	upstream.StartTLS()
	defer upstream.Close()

	// The modern upstream below is reachable only because its certificate is
	// trusted here explicitly. The legacy one is not trusted at all: this test is
	// about the version floor, so trust is removed from both sides to keep the two
	// failures from being confused.
	roots := x509.NewCertPool()
	roots.AddCert(upstream.Certificate())
	client := &http.Client{Transport: transportWithRoots(roots)}

	req, err := http.NewRequest(http.MethodPost, upstream.URL, strings.NewReader(chatBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	_, err = client.Do(req)
	if err == nil {
		t.Fatal("a TLS 1.0-only upstream must not be accepted")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "tls") {
		t.Fatalf("the refusal must happen at the TLS layer, got %v", err)
	}

	// Negative control: with the same transport, a TLS 1.2+ peer that we do trust
	// still answers. Without this, the case above could pass because the client is
	// simply broken.
	good := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("{}"))
	}))
	good.StartTLS()
	defer good.Close()
	goodRoots := x509.NewCertPool()
	goodRoots.AddCert(good.Certificate())
	response, err := (&http.Client{Transport: transportWithRoots(goodRoots)}).Get(good.URL)
	if err != nil {
		t.Fatalf("a trusted TLS 1.2+ upstream must stay reachable: %v", err)
	}
	response.Body.Close()
}

// transportWithRoots is the production transport with a fixture trust root. Only
// the root differs; the version floor comes from upstreamTransport itself, which is
// what the test above is checking.
func transportWithRoots(roots *x509.CertPool) *http.Transport {
	transport := upstreamTransport()
	// Clone, not a struct copy: tls.Config embeds a sync.RWMutex, so copying it by
	// value trips go vet and would hand the clone a lock that is already in use.
	config := transport.TLSClientConfig.Clone()
	config.RootCAs = roots
	transport.TLSClientConfig = config
	return transport
}
