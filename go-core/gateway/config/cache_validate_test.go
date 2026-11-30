package config

import (
	"testing"

	"agentisland.local/core/gateway"
)

func cacheProbeConfig() Config {
	cfg := Default()
	cfg.Tokens = []Token{{ID: "local", Hash: "sha256:abc", AllowModels: []string{"m"}}}
	cfg.Upstreams = []Upstream{{Name: "up", BaseURL: "https://api.example.com/v1", AuthRef: "ENV:K", Models: []string{"m"}}}
	cfg.Routes = []Route{{Model: "m", Strategy: "order", Members: []string{"up"}}}
	return cfg
}

// An enabled cache with a zero entry bound is accepted nowhere: the switch
// would be on while every store refused, so the operator would believe a
// cache exists that never held a single answer.
func TestCacheEnabledNeedsAPositiveEntryBound(t *testing.T) {
	for _, c := range []struct {
		name    string
		cache   Cache
		refused bool
	}{
		{"enabled with zero entries", Cache{Enabled: true, MaxEntries: 0}, true},
		{"enabled with negative entries", Cache{Enabled: true, MaxEntries: -1}, true},
		{"enabled with positive entries", Cache{Enabled: true, MaxEntries: 8}, false},
		{"disabled with zero entries", Cache{Enabled: false, MaxEntries: 0}, false},
		{"enabled with negative answer bound", Cache{Enabled: true, MaxEntries: 8, MaxAnswerBytes: -1}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := cacheProbeConfig()
			cfg.Cache = c.cache
			err := Validate(cfg, nil)
			if c.refused && err == nil {
				t.Fatal("this cache block must be refused")
			}
			if !c.refused && err != nil {
				t.Fatalf("this cache block must be accepted: %v", err)
			}
			if err != nil {
				return
			}
			// Accepted must mean usable: a positive bound really stores.
			cache := gateway.NewCache(cfg.Cache.Policy())
			key := gateway.NewCacheKey("up", "m", "chat", []byte("body"))
			stored, reason := cache.StoreWithUsage(key, []byte("x"), "r1", 1, nil)
			if c.cache.Enabled != stored {
				t.Fatalf("enabled=%v but store reported stored=%v (%q)", c.cache.Enabled, stored, reason)
			}
		})
	}
}
