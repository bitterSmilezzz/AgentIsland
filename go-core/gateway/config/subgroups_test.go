package config

import (
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

// TestSubgroupsExpandIntoFlatMembers pins the point of expanding at load time:
// a route can declare nested groups, and what reaches selection is still the
// flat list every strategy was written for.
func TestSubgroupsExpandIntoFlatMembers(t *testing.T) {
	cfg := Default()
	cfg.Listen = Listen{Host: "127.0.0.1", Port: 1}
	cfg.Upstreams = []Upstream{
		{Name: "fast", BaseURL: "https://a.test", AuthRef: "ENV:A", Models: []string{"m"}},
		{Name: "slow", BaseURL: "https://b.test", AuthRef: "ENV:B", Models: []string{"m"}},
	}
	cfg.Tokens = []Token{{ID: "t", Hash: "sha256:" + strings.Repeat("0", 64), AllowModels: []string{"m"}}}
	cfg.Routes = []Route{{
		Model: "m", Strategy: gateway.StrategyOrder,
		Members: []string{"primary"},
		Subgroups: map[string][]CandidateAttributes{
			"primary": {{Name: "fast"}, {Name: "backup"}},
			"backup":  {{Name: "slow"}},
		},
	}}
	expanded, err := ExpandGroups(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := expanded.Routes[0].Members; len(got) != 2 || got[0] != "fast" || got[1] != "slow" {
		t.Fatalf("nested groups must flatten in declaration order: %v", got)
	}
	if err := Validate(expanded, nil); err != nil {
		t.Fatalf("the expanded config must validate: %v", err)
	}
}

// TestSubgroupCycleIsRefusedAtLoad pins that a cycle never reaches request time.
// A group that contains itself would overflow the stack while selecting, and the
// only safe moment to refuse it is load.
func TestSubgroupCycleIsRefusedAtLoad(t *testing.T) {
	cfg := Default()
	cfg.Listen = Listen{Host: "127.0.0.1", Port: 1}
	cfg.Upstreams = []Upstream{{Name: "a", BaseURL: "https://a.test", AuthRef: "ENV:A", Models: []string{"m"}}}
	cfg.Tokens = []Token{{ID: "t", Hash: "sha256:" + strings.Repeat("0", 64), AllowModels: []string{"m"}}}
	cfg.Routes = []Route{{
		Model: "m", Strategy: gateway.StrategyOrder, Members: []string{"one"},
		Subgroups: map[string][]CandidateAttributes{
			"one": {{Name: "two"}},
			"two": {{Name: "one"}},
		},
	}}
	if _, err := ExpandGroups(cfg); err == nil {
		t.Fatal("a cyclic subgroup must be refused")
	}
}

// TestSubgroupLeafSharedByTwoGroupsIsDeduplicated pins the rule FlattenGroup
// documents: a leaf that appears in two subgroups must take one share, not two,
// or the weight intent silently doubles.
func TestSubgroupLeafSharedByTwoGroupsIsDeduplicated(t *testing.T) {
	cfg := Default()
	cfg.Listen = Listen{Host: "127.0.0.1", Port: 1}
	cfg.Upstreams = []Upstream{
		{Name: "shared", BaseURL: "https://a.test", AuthRef: "ENV:A", Models: []string{"m"}},
		{Name: "only", BaseURL: "https://b.test", AuthRef: "ENV:B", Models: []string{"m"}},
	}
	cfg.Tokens = []Token{{ID: "t", Hash: "sha256:" + strings.Repeat("0", 64), AllowModels: []string{"m"}}}
	cfg.Routes = []Route{{
		Model: "m", Strategy: gateway.StrategyOrder,
		Members: []string{"g1", "g2"},
		Subgroups: map[string][]CandidateAttributes{
			"g1": {{Name: "shared"}},
			"g2": {{Name: "shared"}, {Name: "only"}},
		},
	}}
	expanded, err := ExpandGroups(cfg)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, name := range expanded.Routes[0].Members {
		seen[name]++
	}
	if seen["shared"] != 1 {
		t.Fatalf("a shared leaf must appear once, not %d times: %v", seen["shared"], expanded.Routes[0].Members)
	}
	if seen["only"] != 1 {
		t.Fatalf("the other leaf must still be there: %v", expanded.Routes[0].Members)
	}
}

// TestDecodeExpandsSubgroups pins the wiring, not the helper. The three tests
// above call ExpandGroups directly, so they stay green even if Decode stops
// calling it — which is exactly the failure mode a declaration-then-expansion
// design invites.
func TestDecodeExpandsSubgroups(t *testing.T) {
	document := `schema_version: 1
listen:
  host: 127.0.0.1
  port: 18080
upstreams:
  - name: fast
    base_url: https://a.test
    auth_ref: ENV:A
    models: [m]
  - name: slow
    base_url: https://b.test
    auth_ref: ENV:B
    models: [m]
tokens:
  - id: t
    hash: sha256:0000000000000000000000000000000000000000000000000000000000000000
    allow_models: [m]
routes:
  - model: m
    strategy: order
    members: [primary]
    subgroups:
      primary:
        - name: fast
        - name: backup
      backup:
        - name: slow
`
	cfg, err := Decode([]byte(document))
	if err != nil {
		t.Fatalf("decoding must expand the groups: %v", err)
	}
	if got := cfg.Routes[0].Members; len(got) != 2 || got[0] != "fast" || got[1] != "slow" {
		t.Fatalf("Decode must hand back flat members: %v", got)
	}
}
