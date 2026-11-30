package config

import (
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

// TestCandidateModelOverrideMustDifferFromTheRoute pins the load-time refusal of
// an override that names the route model itself: it changes nothing while looking
// like a distinction, and it would hide the fact that no override is in force.
func TestCandidateModelOverrideMustDifferFromTheRoute(t *testing.T) {
	cfg := Default()
	cfg.Listen = Listen{Host: "127.0.0.1", Port: 1}
	cfg.Upstreams = []Upstream{{Name: "up", BaseURL: "https://example.test", AuthRef: "ENV:X", Models: []string{"m"}}}
	cfg.Tokens = []Token{{ID: "t", Hash: "sha256:" + strings.Repeat("0", 64), AllowModels: []string{"m"}}}
	cfg.Routes = []Route{{Model: "m", Strategy: gateway.StrategyOrder, Members: []string{"up"},
		Candidates: []CandidateAttributes{{Name: "up", Model: "m"}}}}
	// A nil resolver skips the credential existence check, which this case is
	// not about.
	err := Validate(cfg, nil)
	if err == nil {
		t.Fatal("an override equal to the route model must be refused")
	}
	if !strings.Contains(err.Error(), "candidates[0].model") {
		t.Fatalf("the refusal must point at the field: %v", err)
	}
}
