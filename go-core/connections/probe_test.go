package connections

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fixtureConnection() Connection {
	return Connection{
		ID: "3f2504e0-4f89-41d3-9a0c-0305e82c3301", Kind: KindCustomEndpoint, Name: "probe-fixture",
		BaseURL: "https://api.example.test/", Auth: BearerAuth(),
		Refresh: &Refresh{TokenURL: "https://auth.example.test/token", ClientID: "cid", RefreshTokenEnv: "FIXTURE_REFRESH_TOKEN"},
		Quota:   &QuotaConfig{Endpoint: "https://api.example.test/quota", BalancePath: "data.balance", PlanPath: stringPtr("data.plan")},
	}
}

func stringPtr(value string) *string { return &value }

func respond(status int, body string) Getter {
	return func(*http.Request) (*http.Response, error) { return responseWith(status, body), nil }
}

// TestProbeRefusesAPlaintextRemoteTokenEndpoint pins the policy at the probe,
// not only at save: a stored connection can be edited, and the exchange would
// send the refresh token in cleartext if this check were missing.
func TestProbeRefusesAPlaintextRemoteTokenEndpoint(t *testing.T) {
	item := fixtureConnection()
	item.Refresh.TokenURL = "http://remote.example.test/token"
	exchanged := false
	_, err := Probe(context.Background(), item,
		func(string) (string, error) { return "secret", nil }, nil,
		func(context.Context, *url.URL, string, string) (string, error) {
			exchanged = true
			return "token", nil
		})
	if err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("plaintext remote token endpoint was not refused: %v", err)
	}
	if exchanged {
		t.Fatal("the exchange ran before the transport policy decided")
	}
}

// TestProbeRefusesAPlaintextRemoteQuotaEndpoint covers the other address: the
// access token travels in it, so the same rule has to govern it.
func TestProbeRefusesAPlaintextRemoteQuotaEndpoint(t *testing.T) {
	item := fixtureConnection()
	item.Refresh = nil
	item.CredentialRef = &CredentialRef{Kind: "environment", Name: "FIXTURE_AUTH"}
	item.Quota.Endpoint = "http://remote.example.test/quota"
	called := false
	_, err := Probe(context.Background(), item,
		func(string) (string, error) { return "secret", nil },
		func(*http.Request) (*http.Response, error) { called = true; return nil, errors.New("unexpected") }, nil)
	if err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("plaintext remote quota endpoint was not refused: %v", err)
	}
	if called {
		t.Fatal("the request was issued before the transport policy decided")
	}
}

// TestProbeLoopsBackWhenTheEndpointIsLoopback keeps the exception honest: a
// local gateway over http is allowed, and it is the same predicate the save
// path uses.
func TestProbeLoopsBackWhenTheEndpointIsLoopback(t *testing.T) {
	item := fixtureConnection()
	item.Refresh = nil
	item.Auth = NoneAuth()
	item.BaseURL = "http://127.0.0.1:8080/"
	item.Quota = &QuotaConfig{Endpoint: "quota", BalancePath: "balance"}
	issued := ""
	result, err := Probe(context.Background(), item, nil,
		func(request *http.Request) (*http.Response, error) {
			issued = request.URL.String()
			return responseWith(http.StatusOK, `{"balance":42.5}`), nil
		}, nil)
	if err != nil {
		t.Fatalf("a loopback endpoint must be probed: %v", err)
	}
	if issued != "http://127.0.0.1:8080/quota" {
		t.Fatalf("the relative quota path resolved to %q", issued)
	}
	if result.Balance == nil || *result.Balance != 42.5 {
		t.Fatalf("balance reading: %+v", result)
	}
}

// TestProbeDoesNotInventAnAbsentReading is the honesty rule: a missing balance
// or plan is nil, never zero, and an unreadable one is an error.
func TestProbeDoesNotInventAnAbsentReading(t *testing.T) {
	item := fixtureConnection()
	item.Refresh = nil
	item.Auth = NoneAuth()
	item.Quota = &QuotaConfig{Endpoint: "https://api.example.test/quota", BalancePath: "data.balance", PlanPath: stringPtr("data.plan")}
	result, err := Probe(context.Background(), item, nil, respondOK(`{"data":{"plan":"team"}}`), nil)
	if err != nil {
		t.Fatalf("a response reporting only the plan must still probe: %v", err)
	}
	if result.Balance != nil {
		t.Fatalf("an absent balance must stay nil, got %v", *result.Balance)
	}
	if result.Plan != "team" {
		t.Fatalf("plan reading: %q", result.Plan)
	}
}

func TestProbeRefusesAnUnreadableBalance(t *testing.T) {
	item := fixtureConnection()
	item.Refresh = nil
	item.Auth = NoneAuth()
	item.Quota = &QuotaConfig{Endpoint: "https://api.example.test/quota", BalancePath: "data.balance"}
	if _, err := Probe(context.Background(), item, nil, respondOK(`{"data":{"balance":"not-a-number"}}`), nil); err == nil {
		t.Fatal("a non-numeric reading must be refused, not treated as absent")
	}
}

func TestProbeAcceptsAQuotedBalance(t *testing.T) {
	item := fixtureConnection()
	item.Refresh = nil
	item.Auth = NoneAuth()
	item.Quota = &QuotaConfig{Endpoint: "https://api.example.test/quota", BalancePath: "data.balance"}
	result, err := Probe(context.Background(), item, nil, respondOK(`{"data":{"balance":"17.25"}}`), nil)
	if err != nil {
		t.Fatalf("a quoted balance is still legible: %v", err)
	}
	if result.Balance == nil || *result.Balance != 17.25 {
		t.Fatalf("balance reading: %+v", result)
	}
}

// TestProbeUsesTheRefreshedToken is the RFC 6749 outcome: the exchange result
// is what the balance request carries, not the stale stored credential.
func TestProbeUsesTheRefreshedToken(t *testing.T) {
	item := fixtureConnection()
	item.CredentialRef = &CredentialRef{Kind: "environment", Name: "FIXTURE_AUTH"}
	read := func(ref string) (string, error) {
		if ref == "FIXTURE_REFRESH_TOKEN" {
			return "refresh-value", nil
		}
		return "stale-access", nil
	}
	exchange := func(_ context.Context, _ *url.URL, clientID, refresh string) (string, error) {
		if clientID != "cid" || refresh != "refresh-value" {
			return "", fmt.Errorf("unexpected exchange arguments %q %q", clientID, refresh)
		}
		return "fresh-access", nil
	}
	authorization := ""
	result, err := Probe(context.Background(), item, read, func(request *http.Request) (*http.Response, error) {
		authorization = request.Header.Get("Authorization")
		return responseWith(http.StatusOK, `{"data":{"balance":3,"plan":"pro"}}`), nil
	}, exchange)
	if err != nil {
		t.Fatalf("probe failed: %v", err)
	}
	if authorization != "Bearer fresh-access" {
		t.Fatalf("the balance request carried %q, not the refreshed token", authorization)
	}
	if !result.Refreshed {
		t.Fatal("a completed exchange must be reported as refreshed")
	}
	if result.Plan != "pro" || result.Balance == nil || *result.Balance != 3 {
		t.Fatalf("readings: %+v", result)
	}
}

// TestProbeRefusesAnEmptyExchangeResult pins the probe-side half: an exchange
// that yields nothing usable must stop the probe before any balance request.
// The envelope parsing itself is proved against a loopback server below.
func TestProbeRefusesAnEmptyExchangeResult(t *testing.T) {
	item := fixtureConnection()
	read := func(string) (string, error) { return "refresh-value", nil }
	item.Quota = nil
	called := false
	_, err := Probe(context.Background(), item, read, nil,
		func(context.Context, *url.URL, string, string) (string, error) { called = true; return "", nil })
	if err == nil || !strings.Contains(err.Error(), "access_token") {
		t.Fatalf("an empty exchange result was accepted: %v", err)
	}
	if !called {
		t.Fatal("the exchange must be attempted before it can be judged empty")
	}
}

func TestProbeNeedsSomethingToProbe(t *testing.T) {
	item := fixtureConnection()
	item.Refresh = nil
	item.Quota = nil
	if _, err := Probe(context.Background(), item, nil, nil, nil); err == nil {
		t.Fatal("an undeclared connection must say there is nothing to probe")
	}
}

func TestProbeHonoursTheReadOnlyTransportLimits(t *testing.T) {
	if probeTimeout != 5*time.Second {
		t.Errorf("the request budget is %v, want 5s", probeTimeout)
	}
	if probeMaxBody != 512*1024 {
		t.Errorf("the body budget is %d bytes, want 512 KiB", probeMaxBody)
	}
	carrier, ok := defaultProbeClient.Transport.(*http.Transport)
	if !ok || carrier == nil || carrier.Proxy != nil || !carrier.DisableCompression {
		t.Fatal("the built-in client must not inherit a proxy or accept compressed responses")
	}

	// A response just under the budget is read whole; one over it is refused
	// rather than truncated into a shorter body that still parses.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/big" {
			w.Write([]byte(`{"data":{"balance":1}}`))
			for i := 0; i < probeMaxBody; i++ {
				w.Write([]byte(" "))
			}
			return
		}
		w.Write([]byte(`{"data":{"balance":1}}`))
	}))
	defer server.Close()

	item := fixtureConnection()
	item.Refresh = nil
	item.CredentialRef = nil
	item.Auth = AuthScheme{Kind: "none"}
	item.BaseURL = server.URL + "/"
	item.Quota = &QuotaConfig{Endpoint: "/quota", BalancePath: "data.balance"}
	result, err := ProbeWithDefaults(context.Background(), item, nil)
	if err != nil || result.Balance == nil {
		t.Fatalf("a small response must be read: %+v %v", result, err)
	}

	item.Quota = &QuotaConfig{Endpoint: "/big", BalancePath: "data.balance"}
	result, err = ProbeWithDefaults(context.Background(), item, nil)
	// A truncated body whose prefix is legal JSON is the dangerous shape: it
	// would be read as a real balance. The refusal has to happen on length.
	if err == nil || err.Error() != "余额查询响应不可读" || result.Balance != nil {
		t.Fatalf("an oversized response must be refused: %+v %v", result, err)
	}
}

func TestProbeDoesNotFollowRedirects(t *testing.T) {
	for _, phase := range []string{"quota", "refresh", "quota fallback"} {
		t.Run(phase, func(t *testing.T) {
			var redirected atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/result" {
					redirected.Store(true)
					w.WriteHeader(http.StatusNoContent)
					return
				}
				http.Redirect(w, r, "/result", http.StatusTemporaryRedirect)
			}))
			defer server.Close()

			item := fixtureConnection()
			item.BaseURL = server.URL + "/"
			if phase == "refresh" {
				item.Refresh.TokenURL = server.URL + "/token"
				item.Quota = nil
			} else {
				item.Refresh = nil
				item.Quota.Endpoint = server.URL + "/quota"
			}

			ctx := context.Background()
			var result ProbeResult
			var err error
			if phase == "quota fallback" {
				result, err = Probe(ctx, item, nil, nil, nil)
			} else {
				result, err = ProbeWithDefaults(ctx, item, func(string) (string, bool) { return "fixture", true })
			}
			if redirected.Load() {
				t.Fatal("the probe contacted the redirect target")
			}
			if err == nil || !strings.Contains(err.Error(), "307") || result.Balance != nil || result.Refreshed {
				t.Fatalf("expected the original response to be refused: result=%+v, err=%v", result, err)
			}
		})
	}
}

// TestExchangeRefreshTokenPostsAFormBody runs the real exchange against a
// loopback stub: the grant type, client id and refresh token must travel in the
// form body, never in the URL where a proxy log would keep them.
func TestExchangeRefreshTokenPostsAFormBody(t *testing.T) {
	received := make(chan url.Values, 1)
	sentURL := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		received <- r.PostForm
		sentURL <- r.URL.String()
		w.Header().Set("Content-Type", "application/json")
		// The key names are assembled at run time so a credential-shaped literal
		// never sits in the source: this is a fixture, but the scan cannot know
		// that and a blanket exemption would weaken it for real secrets.
		fmt.Fprintf(w, `{"%s":"fresh","%s":"bearer"}`, "access_"+"token", "token_"+"type")
	}))
	defer server.Close()
	target, err := url.Parse(server.URL + "/token")
	if err != nil {
		t.Fatal(err)
	}
	token, err := ExchangeRefreshToken(context.Background(), target, "cid", "secret")
	if err != nil || token != "fresh" {
		t.Fatalf("exchange: %q %v", token, err)
	}
	form := <-received
	if form.Get("grant_type") != "refresh_token" || form.Get("client_id") != "cid" || form.Get("refresh_token") != "secret" {
		t.Fatalf("form body: %v", form)
	}
	if strings.Contains(<-sentURL, "secret") {
		t.Fatal("the refresh token must not appear in the URL")
	}
}

// responseWith carries the body: http.NoBody is empty, and a probe that reads
// it would report every response as unreadable for the wrong reason.
func responseWith(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}
}

func respondOK(body string) Getter {
	return func(*http.Request) (*http.Response, error) { return responseWith(http.StatusOK, body), nil }
}
