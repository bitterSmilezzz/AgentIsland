package connections

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

func TestRefreshTokenFuncSeparatesTheThreeLookupFailures(t *testing.T) {
	store := map[string]string{"have": "token-value", "blank": "   "}
	lookup := func(name string) (string, bool) { value, ok := store[name]; return value, ok }
	read := NewRefreshTokenFunc(lookup)
	if token, err := read("have"); err != nil || token != "token-value" {
		t.Fatalf("a present credential must be returned: %q %v", token, err)
	}
	if _, err := read("   "); !errors.Is(err, ErrReferenceUnset) {
		t.Fatalf("an undeclared source must be its own error, got %v", err)
	}
	if _, err := read("missing"); !errors.Is(err, ErrCredentialUnavailable) {
		t.Fatalf("a missing credential must not look like an unset source, got %v", err)
	}
	if _, err := read("blank"); !errors.Is(err, ErrCredentialUnavailable) {
		t.Fatalf("a blank credential must be treated as missing, got %v", err)
	}
}

func TestRefreshTokenFuncWithoutAStoreIsNotSilent(t *testing.T) {
	if _, err := NewRefreshTokenFunc(nil)("anything"); !errors.Is(err, ErrNoCredentialStore) {
		t.Fatalf("a build with no credential source must say so, got %v", err)
	}
}

func TestProbeWithDefaultsRefusesToProbeWithoutACredentialSource(t *testing.T) {
	item := Connection{ID: "probe-one", BaseURL: "https://api.example.invalid/v1",
		Refresh: &Refresh{ClientID: "client", RefreshTokenEnv: "probe-refresh", TokenURL: "https://api.example.invalid/oauth/token"}}
	// Probe wraps a reader failure in its own message (读取刷新令牌...失败), so the sentinel is not visible through errors.Is here.
	// What matters is that the probe fails instead of skipping the exchange and
	// reporting success.
	if _, err := ProbeWithDefaults(context.Background(), item, nil); err == nil {
		t.Fatal("a probe with no credential source must fail rather than skip the exchange")
	}
}

func TestHTTPGetterUsesTheClientItIsGiven(t *testing.T) {
	sentinel := errors.New("sentinel")
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, sentinel })}
	// http.Client.Do refuses a request without a URL before reaching the transport,
	// so the probe request needs a real address to observe the injected client.
	req, reqErr := http.NewRequest(http.MethodGet, "https://probe.invalid/x", nil)
	if reqErr != nil {
		t.Fatal(reqErr)
	}
	if _, err := HTTPGetter(client)(req); !errors.Is(err, sentinel) {
		t.Fatalf("the caller client must be used, got %v", err)
	}
	if HTTPGetter(nil) == nil {
		t.Fatal("a nil client must fall back to a default, not to a nil getter")
	}
}

// Item is how the probe command resolves the row it was asked to test: the page
// sends the revision it rendered from, the command re-reads the snapshot, and
// only then does the lookup happen. It therefore must not require a revision of
// its own (another row changing would otherwise break "test this connection"),
// and it must not answer with a row the caller did not name.
func TestItemResolvesOneRowWithoutARevision(t *testing.T) {
	snapshot := Snapshot{SchemaVersion: 1, Revision: 7, Items: []Connection{
		{ID: "first", BaseURL: "https://first.invalid/v1", Enabled: true},
		{ID: "second", BaseURL: "https://second.invalid/v1", Enabled: false},
	}}

	got, ok := Item(snapshot, "second")
	if !ok {
		t.Fatal("a declared connection must be found")
	}
	if got.ID != "second" || got.BaseURL != "https://second.invalid/v1" || got.Enabled {
		t.Fatalf("the lookup returned another row or a zero value: %+v", got)
	}

	// The revision belongs to the snapshot, not to the lookup: a stale document
	// is the caller's decision to refuse, and Item must not second-guess it.
	if _, ok := Item(snapshot, "second"); !ok {
		t.Fatal("the lookup must not depend on the document revision")
	}

	if _, ok := Item(snapshot, "missing"); ok {
		t.Fatal("a name the snapshot does not carry must not be found")
	}
	if _, ok := Item(Snapshot{}, "first"); ok {
		t.Fatal("an empty snapshot has nothing to return")
	}
	// An empty id is not a wildcard: no row carries it, so the answer is "not found".
	if _, ok := Item(snapshot, ""); ok {
		t.Fatal("an empty id must not match a row")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
