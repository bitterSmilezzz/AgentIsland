package config

import (
	"fmt"
	"strings"

	"agentisland.local/core/gateway"
)

// RoutingRules is the optional facts-based routing block: aliases the client
// may ask for, and rules that pick a target from what the request carries.
type RoutingRules struct {
	Aliases []gateway.Alias `yaml:"aliases,omitempty"`
	Rules   []gateway.Rule  `yaml:"rules,omitempty"`
}

// models lists the model names the routes declare.
func (c Config) models() []string {
	out := make([]string, 0, len(c.Routes))
	for _, route := range c.Routes {
		out = append(out, route.Model)
	}
	return out
}

// Resolver builds the routing resolver for this configuration. Every refusal
// is a load-time error: an alias or rule that names nothing declared would
// otherwise fail on the first request that happens to match it.
func (c Config) Resolver() (*gateway.Resolver, error) {
	return gateway.NewResolver(c.Routing.Aliases, c.Routing.Rules, c.models())
}

// validateRouting checks the routing block. The resolver does the real work;
// this only reports the refusal as a field problem so a preview shows where.
func validateRouting(cfg Config, add func(string, string)) {
	if _, err := cfg.Resolver(); err != nil {
		reason := err.Error()
		switch {
		case strings.HasPrefix(reason, gateway.ResolverDuplicateAlias):
			add("routing.aliases", reason)
		case strings.HasPrefix(reason, gateway.ResolverAliasShadows):
			add("routing.aliases", reason)
		case strings.HasPrefix(reason, gateway.ResolverAliasCycle), strings.HasPrefix(reason, gateway.ResolverAliasChain):
			add("routing.aliases", reason)
		case strings.HasPrefix(reason, gateway.ResolverUnknownAlias), strings.HasPrefix(reason, gateway.ResolverEmptyAlias):
			add("routing.aliases", reason)
		case strings.HasPrefix(reason, gateway.ResolverRuleNoTarget), strings.HasPrefix(reason, gateway.ResolverRuleTargetGone),
			strings.HasPrefix(reason, gateway.ResolverDuplicateRule):
			add("routing.rules", reason)
		default:
			add("routing", reason)
		}
	}
	// A rule whose conditions cannot all be satisfied by any request is not an
	// error (facts arrive per request), but a rule with an unknown condition
	// kind is: it would never match and the operator would never learn why.
	for i, rule := range cfg.Routing.Rules {
		for j, condition := range rule.Conditions {
			if !knownConditionKind(condition.Kind) {
				add(fmt.Sprintf("routing.rules[%d].conditions[%d].kind", i, j),
					"unknown condition kind "+string(condition.Kind))
			}
		}
		if strings.TrimSpace(rule.Name) == "" {
			add(fmt.Sprintf("routing.rules[%d].name", i), "must not be empty")
		}
	}
}

func knownConditionKind(kind gateway.ConditionKind) bool {
	for _, known := range []gateway.ConditionKind{
		gateway.ConditionProject, gateway.ConditionLocalTime, gateway.ConditionHasImage,
		gateway.ConditionContextMentions, gateway.ConditionPathWithin, gateway.ConditionContextDepth,
	} {
		if kind == known {
			return true
		}
	}
	return false
}
