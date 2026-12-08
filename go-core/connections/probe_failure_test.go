package connections

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

// A refusal has a category, not just a sentence. The interface shows 鉴权失败
// for a 401 and 不可达 for a transport failure, and the user's next step differs:
// fix the credential, or fix the address. Deriving that from the wording would
// break silently the moment a sentence is rephrased.
func TestProbeClassifiesRefusalsByCause(t *testing.T) {
	item := fixtureConnection()
	item.Refresh = nil
	item.CredentialRef = &CredentialRef{Kind: "environment", Name: "FIXTURE_AUTH"}
	read := func(string) (string, error) { return "fixture-token", nil }

	for _, test := range []struct {
		name     string
		status   int
		getter   Getter
		category ProbeFailure
	}{
		{"unauthorized", http.StatusUnauthorized, nil, ProbeFailedAuth},
		{"forbidden", http.StatusForbidden, nil, ProbeFailedPermission},
		{"not found", http.StatusNotFound, nil, ProbeFailedOther},
	} {
		t.Run(test.name, func(t *testing.T) {
			status := test.status
			get := func(*http.Request) (*http.Response, error) {
				return responseWith(status, `{}`), nil
			}
			_, err := Probe(context.Background(), item, read, get, nil)
			if err == nil {
				t.Fatalf("%s must be refused", test.name)
			}
			if got := FailureOf(err); got != test.category {
				t.Fatalf("%s: category %q want %q (%v)", test.name, got, test.category, err)
			}
		})
	}

	// A transport error means the service never answered; that is the only
	// cause that earns "unreachable".
	_, err := Probe(context.Background(), item, read, func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp: connection refused")
	}, nil)
	if got := FailureOf(err); got != ProbeFailedOffline {
		t.Fatalf("a transport failure is offline, got %q (%v)", got, err)
	}

	// A credential problem is its own category: retrying the same request will
	// not help, and the sentence names the reference that failed.
	if _, err := Probe(context.Background(), item, func(string) (string, error) { return "", errors.New("no such env") }, respond(http.StatusOK, `{}`), nil); FailureOf(err) != ProbeFailedCredential {
		t.Fatalf("an unreadable credential is a credential failure, got %q (%v)", FailureOf(err), err)
	}

	// The category survives wrapping and stays absent for a nil error.
	if got := FailureOf(nil); got != "" {
		t.Fatalf("no error must have no category, got %q", got)
	}
	// An error nobody classified is "other", not the first category in the
	// list: calling it auth would tell the user to fix a credential that was
	// never read.
	if got := FailureOf(errors.New("somebody else's error")); got != ProbeFailedOther {
		t.Fatalf("an unclassified error is other, got %q", got)
	}
}
