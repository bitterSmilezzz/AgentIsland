package config

import (
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

func uint32Ptr(v uint32) *uint32 { return &v }

const yamlLegacyMembers = "schema_version: 1\nlisten: {host: 127.0.0.1, port: 3425}\nupstreams:\n  - name: up\n    base_url: https://api.example.com/v1\n    auth_ref: ENV:TEST_KEY\n    models: [m]\ntokens:\n  - id: local\n    hash: sha256:abc\n    allow_models: [\"*\"]\nroutes:\n  - model: m\n    strategy: smart\n    members: [up]\n"

const yamlCandidateAttributes = "schema_version: 1\nlisten: {host: 127.0.0.1, port: 3425}\nupstreams:\n  - name: a\n    base_url: https://api.example.com/v1\n    auth_ref: ENV:K\n    models: [m]\n  - name: b\n    base_url: https://api.example.com/v1\n    auth_ref: ENV:K\n    models: [m]\ntokens:\n  - id: local\n    hash: sha256:abc\n    allow_models: [\"*\"]\nroutes:\n  - model: m\n    strategy: weight\n    members: [a, b]\n    candidates:\n      - name: a\n        weight: 3\n      - name: b\n        paused: true\n"

const yamlMisspeltCandidateField = "schema_version: 1\nlisten: {host: 127.0.0.1, port: 3425}\nupstreams:\n  - name: up\n    base_url: https://api.example.com/v1\n    auth_ref: ENV:K\n    models: [m]\ntokens:\n  - id: local\n    hash: sha256:abc\n    allow_models: [\"*\"]\nroutes:\n  - model: m\n    strategy: weight\n    members: [up]\n    candidates:\n      - name: up\n        wieght: 3\n"

// TestOldMemberShapeStillDecodesAndRoundTrips is the compatibility contract:
// a configuration written as members: [name] keeps its meaning, and a config
// without candidate attributes re-encodes without inventing a new block.
func TestOldMemberShapeStillDecodesAndRoundTrips(t *testing.T) {
	cfg, err := Decode([]byte(yamlLegacyMembers))
	if err != nil {
		t.Fatalf("an existing config must still decode: %v", err)
	}
	if len(cfg.Routes) != 1 || len(cfg.Routes[0].Members) != 1 || cfg.Routes[0].Members[0] != "up" {
		t.Fatalf("members changed shape: %+v", cfg.Routes[0].Members)
	}
	encoded, err := Encode(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "candidates") {
		t.Fatalf("no attributes declared, so none may be written:\n%s", encoded)
	}
	reloaded, err := Decode(encoded)
	if err != nil {
		t.Fatalf("re-encoded config must decode: %v\n%s", err, encoded)
	}
	if reloaded.Routes[0].Members[0] != "up" || len(reloaded.Routes[0].Candidates) != 0 {
		t.Fatalf("round trip changed the route: %+v", reloaded.Routes[0])
	}
}

// TestCandidateAttributesDecodeAndResolve pins the single added shape: one
// optional block, keyed by member name, resolved onto the route's order.
func TestCandidateAttributesDecodeAndResolve(t *testing.T) {
	cfg, err := Decode([]byte(yamlCandidateAttributes))
	if err != nil {
		t.Fatalf("declared attributes must decode: %v", err)
	}
	resolved := cfg.Routes[0].ResolvedCandidates()
	if len(resolved) != 2 {
		t.Fatalf("resolved count: %d", len(resolved))
	}
	if resolved[0].Name != "a" || resolved[0].Weight == nil || *resolved[0].Weight != 3 || resolved[0].Paused {
		t.Fatalf("a must carry weight 3 and be running: %+v", resolved[0])
	}
	if resolved[1].Name != "b" || resolved[1].Weight != nil || !resolved[1].Paused {
		t.Fatalf("b must be paused with an undeclared weight: %+v", resolved[1])
	}
	if resolved[0].HealthScore != nil || resolved[0].Usage != nil || resolved[0].Issued != 0 {
		t.Fatalf("runtime readings must not be declarable: %+v", resolved[0])
	}
}

// TestValidateRejectsBadCandidates states each refusal that keeps selection
// from naming something the runtime cannot serve.
func TestValidateRejectsBadCandidates(t *testing.T) {
	cases := []struct {
		name   string
		build  func(c *Config)
		expect string
	}{
		{
			name:   "undeclared member",
			build:  func(c *Config) { c.Routes[0].Members = []string{"nope"} },
			expect: "routes[0].members[0]: unknown upstream nope",
		},
		{
			name:   "duplicate member",
			build:  func(c *Config) { c.Routes[0].Members = []string{"up", "up"} },
			expect: "routes[0].members[1]: duplicate member up",
		},
		{
			name: "attributes for an unlisted member",
			build: func(c *Config) {
				c.Routes[0].Candidates = []CandidateAttributes{{Name: "other", Weight: uint32Ptr(2)}}
			},
			expect: "routes[0].candidates[0].name: names a member the route does not list: other",
		},
		{
			name: "duplicate attributes",
			build: func(c *Config) {
				c.Routes[0].Candidates = []CandidateAttributes{{Name: "up"}, {Name: "up"}}
			},
			expect: "routes[0].candidates[1].name: duplicate attributes for up",
		},
		{
			name: "zero weight",
			build: func(c *Config) {
				c.Routes[0].Candidates = []CandidateAttributes{{Name: "up", Weight: uint32Ptr(0)}}
			},
			expect: "routes[0].candidates[0].weight: must be >= 1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := sample()
			tc.build(&c)
			err := Validate(c, nil)
			if err == nil || !strings.Contains(err.Error(), tc.expect) {
				t.Fatalf("want %q, got %v", tc.expect, err)
			}
		})
	}
}

// TestDecodeRejectsUnknownCandidateField keeps the strict decoder strict: the
// candidate block is a struct, so a misspelt key is a refusal, not a silently
// ignored attribute that would change selection without the operator knowing.
func TestDecodeRejectsUnknownCandidateField(t *testing.T) {
	if _, err := Decode([]byte(yamlMisspeltCandidateField)); err == nil || !strings.Contains(err.Error(), "wieght") {
		t.Fatalf("an unknown candidate field must be refused: %v", err)
	}
}

// TestPreviewShowsCandidateAttributes keeps the preview honest: changing a
// weight is a visible change, not something that only exists at request time.
func TestPreviewShowsCandidateAttributes(t *testing.T) {
	before, after := sample(), sample()
	after.Routes[0].Candidates = []CandidateAttributes{{Name: "up", Weight: uint32Ptr(4)}}
	diff := Preview(before, after)
	paths := map[string]Diff{}
	for _, d := range diff {
		paths[d.Path] = d
	}
	weight, ok := paths["routes[0].candidates[0].weight"]
	if !ok || weight.Before != "" || weight.After != "4" {
		t.Fatalf("weight change must be previewed: %+v", diff)
	}
	if _, ok := paths["routes[0].members"]; ok {
		t.Fatalf("members did not change, so it must not appear: %+v", diff)
	}
}

// TestStrategySelectUsesResolvedAttributes is the link between config and
// selection: the attributes the config resolves are the ones the strategy
// reads, so a weight declared in YAML is the weight that decides.
func TestStrategySelectUsesResolvedAttributes(t *testing.T) {
	c := sample()
	c.Routes[0].Members = []string{"up", "alt"}
	c.Upstreams = append(c.Upstreams, Upstream{Name: "alt", BaseURL: "https://api.example.com/v1", AuthRef: "ENV:K", Models: []string{"m"}})
	c.Routes[0].Strategy = gateway.StrategyWeight
	c.Routes[0].Candidates = []CandidateAttributes{{Name: "up", Weight: uint32Ptr(3)}}
	resolved := c.Routes[0].ResolvedCandidates()
	heavy, light := 0, 0
	for round := uint64(0); round < 160; round++ {
		got := c.Routes[0].Strategy.Select(resolved, round)
		if got.Exhausted {
			t.Fatal("route must have candidates")
		}
		if got.Index == 0 {
			heavy++
		} else {
			light++
		}
	}
	if heavy != 120 || light != 40 {
		t.Fatalf("declared weight 3:1 must decide 120:40, got %d:%d", heavy, light)
	}
}
