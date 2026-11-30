package config

import (
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

func revisionBase() Config {
	cfg := Default()
	cfg.Upstreams = []Upstream{{Name: "a", BaseURL: "https://one.example/v1", AuthRef: "ENV:K1", Models: []string{"m"}}}
	cfg.Tokens = []Token{{ID: "local", Hash: "sha256:abc", AllowModels: []string{"m"}}}
	cfg.Routes = []Route{{Model: "m", Strategy: "order", Members: []string{"a"}}}
	cfg.Currency = "USD"
	cfg.Prices = []gateway.Price{{Model: "m", InputPerM: 100}}
	return cfg
}

// Describe counts collections, so swapping an upstream URL or changing a
// route strategy kept the same label. Revision must change when any field
// that can change an answer changes.
func TestRevisionTracksContentNotCounts(t *testing.T) {
	base := revisionBase()
	cases := []struct {
		name string
		mut  func(*Config)
	}{
		{"upstream url", func(c *Config) { c.Upstreams[0].BaseURL = "https://two.example/v1" }},
		{"upstream credential reference", func(c *Config) { c.Upstreams[0].AuthRef = "ENV:K2" }},
		{"route strategy", func(c *Config) { c.Routes[0].Strategy = "rotate" }},
		{"token project", func(c *Config) { c.Tokens[0].Project = "alpha" }},
		{"currency", func(c *Config) { c.Currency = "CNY" }},
		{"price", func(c *Config) { c.Prices[0].InputPerM = 200 }},
	}
	baseRevision := Revision(base)
	if want := Revision(revisionBase()); baseRevision != want {
		t.Fatalf("Revision must be deterministic: %q vs %q", baseRevision, want)
	}
	for _, c := range cases {
		next := revisionBase()
		c.mut(&next)
		if got := Revision(next); got == baseRevision {
			t.Fatalf("%s changed but the revision did not", c.name)
		}
	}
}

// The revision is a digest, so it must never carry a credential reference
// value: it appears in cache keys and ledger ids.
func TestRevisionCarriesNoSecretValue(t *testing.T) {
	cfg := revisionBase()
	cfg.Upstreams[0].AuthRef = "ENV:SUPER_SECRET_VALUE"
	if value := Revision(cfg); strings.Contains(value, "SUPER_SECRET_VALUE") {
		t.Fatalf("the revision leaked a reference value: %q", value)
	}
}
