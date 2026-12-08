package connections

import (
	"context"
	"net/http"
	"testing"
)

// A connection that declares a credential reference but is probed with no
// reader must fail. Before this case existed the probe skipped the read and
// asked the upstream anonymously; an upstream that answered would have been
// reported as a real balance reading, which is the worst kind of wrong answer
// here — it looks like a measurement.
func TestProbeRefusesADeclaredReferenceWithNoReader(t *testing.T) {
	item := fixtureConnection()
	item.Refresh = nil
	item.CredentialRef = &CredentialRef{Kind: "environment", Name: "FIXTURE_AUTH"}
	called := false
	get := func(*http.Request) (*http.Response, error) {
		called = true
		return responseWith(http.StatusOK, `{"data":{"balance":1}}`), nil
	}
	_, err := Probe(context.Background(), item, nil, get, nil)
	if err == nil {
		t.Fatal("a declared reference with no reader must be refused")
	}
	if err != ErrNoCredentialStore {
		t.Fatalf("the refusal must name the missing store, got %v", err)
	}
	if called {
		t.Fatal("the request reached the upstream with no credential at all")
	}
}
