package connections

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

// Production wiring for Probe (GW-01). Probe takes its collaborators as
// parameters so the parser never decides where a credential comes from. The
// token exchange already lives in ExchangeRefreshToken; the two pieces that had
// no production implementation were the credential lookup and the request
// issuer.
var (
	// ErrReferenceUnset means the connection declared no credential source at all:
	// a configuration problem, not a missing secret.
	ErrReferenceUnset = errors.New("连接未声明刷新令牌的来源")
	// ErrNoCredentialStore means this build has no way to read a credential.
	ErrNoCredentialStore = errors.New("本构建没有可用的凭据来源")
	// ErrCredentialUnavailable means a source was declared but produced no value.
	ErrCredentialUnavailable = errors.New("读取刷新令牌失败")
)

// KeychainLookup resolves a credential reference to its value. The probe never
// reads the environment or a keychain itself.
type KeychainLookup func(name string) (string, bool)

// NewRefreshTokenFunc adapts a lookup to the probe contract. The three failures
// stay distinguishable because the UI has to say which one happened, and a blank
// value counts as missing: sending an empty token would come back as an
// authorisation error and hide the real cause.
func NewRefreshTokenFunc(lookup KeychainLookup) RefreshTokenFunc {
	return func(ref string) (string, error) {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return "", ErrReferenceUnset
		}
		if lookup == nil {
			return "", ErrNoCredentialStore
		}
		value, ok := lookup(ref)
		if !ok || strings.TrimSpace(value) == "" {
			return "", ErrCredentialUnavailable
		}
		return value, nil
	}
}

// Built-in probes use the endpoint explicitly declared for each stage, and
// nothing else: no redirect, no environment proxy, no compressed response.
// Inheriting http.DefaultTransport would quietly add all three, which the
// read-only transport contract forbids.
var probeTransport = &http.Transport{
	Proxy:              nil,
	DisableCompression: true,
}

var defaultProbeClient = &http.Client{
	Timeout:   probeTimeout,
	Transport: probeTransport,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// HTTPGetter wraps a client as the probe request issuer, so a caller can supply
// its own timeout or instrumentation instead of the default one.
func HTTPGetter(client *http.Client) Getter {
	if client == nil {
		client = defaultProbeClient
	}
	return client.Do
}

// ProbeWithDefaults wires the production collaborators. Passing nil yields a probe
// that reports ErrNoCredentialStore rather than silently skipping the exchange.
func ProbeWithDefaults(ctx context.Context, item Connection, lookup KeychainLookup) (ProbeResult, error) {
	return Probe(ctx, item, NewRefreshTokenFunc(lookup), HTTPGetter(nil), ExchangeRefreshToken)
}
