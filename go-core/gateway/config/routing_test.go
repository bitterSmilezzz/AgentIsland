package config

import (
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

const yamlRouting = `schema_version: 1
listen: {host: 127.0.0.1, port: 3425}
upstreams:
  - name: up
    base_url: https://api.example.com/v1
    auth_ref: ENV:K
    models: [plain, vision]
tokens:
  - id: local
    hash: sha256:abc
    allow_models: ["*"]
routes:
  - model: plain
    strategy: order
    members: [up]
  - model: vision
    strategy: order
    members: [up]
routing:
  aliases:
    - name: fast
      model: plain
  rules:
    - name: image
      target: vision
      conditions:
        - kind: has_image
          expected: true
`

// TestRoutingDecodesAndResolves pins the added block: aliases and rules decode
// strictly and resolve the way the operator declared them.
func TestRoutingDecodesAndResolves(t *testing.T) {
	cfg, err := Decode([]byte(yamlRouting))
	if err != nil {
		t.Fatalf("routing block must decode: %v", err)
	}
	if len(cfg.Routing.Aliases) != 1 || cfg.Routing.Aliases[0].Name != "fast" {
		t.Fatalf("aliases: %+v", cfg.Routing.Aliases)
	}
	resolver, err := cfg.Resolver()
	if err != nil {
		t.Fatal(err)
	}
	image := true
	if got := resolver.Resolve("fast", gateway.Facts{HasImage: &image}); got.Model != "vision" || got.Source != "rule:image" {
		t.Fatalf("a matching rule wins: %+v", got)
	}
	no := false
	if got := resolver.Resolve("fast", gateway.Facts{HasImage: &no}); got.Model != "plain" || got.Source != "alias:fast" {
		t.Fatalf("an alias resolves: %+v", got)
	}
}

// TestRoutingRefusalsAreFieldProblems pins that a bad routing block fails the
// load and names the block, so a preview shows where to look.
func TestRoutingRefusalsAreFieldProblems(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		expect string
	}{
		{
			"alias names nothing", func(c *Config) {
				c.Routing.Aliases = []gateway.Alias{{Name: "x", Model: "nope"}}
			}, "routing.aliases",
		},
		{
			"alias shadows a model", func(c *Config) {
				c.Routing.Aliases = []gateway.Alias{{Name: "plain", Model: "vision"}}
			}, "routing.aliases",
		},
		{
			"unknown condition kind", func(c *Config) {
				c.Routing.Rules = []gateway.Rule{{Name: "r", Target: "plain",
					Conditions: []gateway.Condition{{Kind: gateway.ConditionKind("bogus")}}}}
			}, "conditions[0].kind",
		},
		{
			"rule without target", func(c *Config) {
				c.Routing.Rules = []gateway.Rule{{Name: "r"}}
			}, "routing.rules",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := sample()
			tc.mutate(&c)
			err := Validate(c, nil)
			if err == nil || !strings.Contains(err.Error(), tc.expect) {
				t.Fatalf("want %q, got %v", tc.expect, err)
			}
		})
	}
}

// TestNoRoutingBlockKeepsOldConfig is the compatibility contract: a config
// written before this block existed resolves exactly as it did.
func TestNoRoutingBlockKeepsOldConfig(t *testing.T) {
	cfg, err := Decode([]byte(yamlLegacyMembers))
	if err != nil {
		t.Fatalf("an existing config must still decode: %v", err)
	}
	if len(cfg.Routing.Aliases) != 0 || len(cfg.Routing.Rules) != 0 {
		t.Fatalf("no routing declared, none may appear: %+v", cfg.Routing)
	}
	resolver, err := cfg.Resolver()
	if err != nil {
		t.Fatal(err)
	}
	if got := resolver.Resolve("m", gateway.Facts{}); got.Model != "m" || got.Source != "direct" {
		t.Fatalf("a declared model resolves to itself: %+v", got)
	}
}
