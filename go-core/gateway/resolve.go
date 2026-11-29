package gateway

import (
	"errors"
	"strings"
)

// Alias is one client-facing name that resolves to a model the routes declare.
// It exists so a client can send "fast" without the operator having to declare
// a second route with its own members.
type Alias struct {
	Name  string `json:"name"`
	Model string `json:"model"`
}

// Resolution is the outcome of turning a requested model name into the model a
// route is declared for.
type Resolution struct {
	Model string
	// Source records where the model came from: "direct", "alias:<name>",
	// "rule:<name>". It is the same vocabulary RouteSelection uses, so a
	// ledger entry and a routing decision describe themselves the same way.
	Source string
	// Unrouted reports that nothing resolved the requested name.
	Unrouted bool
}

// MaxAliasDepth bounds an alias chain. A chain longer than this is treated as
// a configuration mistake rather than walked forever.
const MaxAliasDepth = 8

// The resolver refusal codes. They are stable.
const (
	ResolverDuplicateAlias = "duplicate_alias"
	ResolverEmptyAlias     = "empty_alias"
	ResolverAliasChain     = "alias_chain"
	ResolverAliasCycle     = "alias_cycle"
	ResolverAliasShadows   = "alias_shadows_model"
	ResolverUnknownAlias   = "unknown_alias_target"
	ResolverRuleNoTarget   = "rule_without_target"
	ResolverRuleTargetGone = "rule_target_unknown"
	ResolverDuplicateRule  = "duplicate_rule"
)

// ResolverRefusal is the reason an alias or rule set was rejected.
type ResolverRefusal struct {
	Code string
	// Name is the alias or rule the refusal is about. It is a declared name,
	// never request content.
	Name string
}

func (e *ResolverRefusal) Error() string {
	if e.Name == "" {
		return e.Code
	}
	return e.Code + ": " + e.Name
}

// Resolver turns a requested model into a declared model. It is pure: the same
// request and the same facts always produce the same answer, which is what
// makes the ledger reconcilable.
type Resolver struct {
	aliases map[string]string
	rules   []Rule
	models  map[string]bool
}

// NewResolver validates and builds a resolver. models is the set of model names
// the routes declare: an alias or a rule that names something outside it is
// refused here rather than failing at request time with an empty selection.
func NewResolver(aliases []Alias, rules []Rule, models []string) (*Resolver, error) {
	known := make(map[string]bool, len(models))
	for _, model := range models {
		if strings.TrimSpace(model) == "" {
			return nil, &ResolverRefusal{Code: ResolverEmptyAlias}
		}
		known[model] = true
	}
	r := &Resolver{aliases: make(map[string]string, len(aliases)), rules: rules, models: known}
	for _, alias := range aliases {
		name := strings.TrimSpace(alias.Name)
		target := strings.TrimSpace(alias.Model)
		if name == "" || target == "" {
			return nil, &ResolverRefusal{Code: ResolverEmptyAlias, Name: name}
		}
		if known[name] {
			// An alias that repeats a model name would make the requested name
			// ambiguous: the operator cannot tell which one they meant.
			return nil, &ResolverRefusal{Code: ResolverAliasShadows, Name: name}
		}
		if _, exists := r.aliases[name]; exists {
			return nil, &ResolverRefusal{Code: ResolverDuplicateAlias, Name: name}
		}
		r.aliases[name] = target
	}
	// Walk every alias to its end once, so a cycle is a load-time refusal
	// instead of a loop on the first request that names it.
	for name := range r.aliases {
		if _, err := r.followAlias(name); err != nil {
			return nil, err
		}
	}
	seenRules := make(map[string]bool, len(rules))
	for _, rule := range r.rules {
		name := strings.TrimSpace(rule.Name)
		if name == "" {
			return nil, &ResolverRefusal{Code: ResolverRuleNoTarget}
		}
		if seenRules[name] {
			return nil, &ResolverRefusal{Code: ResolverDuplicateRule, Name: name}
		}
		seenRules[name] = true
		if strings.TrimSpace(rule.Target) == "" {
			return nil, &ResolverRefusal{Code: ResolverRuleNoTarget, Name: name}
		}
		if !known[rule.Target] && r.aliases[rule.Target] == "" {
			return nil, &ResolverRefusal{Code: ResolverRuleTargetGone, Name: name}
		}
	}
	return r, nil
}

// followAlias walks an alias chain to the model it finally names.
func (r *Resolver) followAlias(name string) (string, error) {
	current := name
	seen := make(map[string]bool, MaxAliasDepth)
	for depth := 0; depth < MaxAliasDepth; depth++ {
		next, ok := r.aliases[current]
		if !ok {
			if r.models[current] {
				return current, nil
			}
			// The chain ended on a name nothing declares.
			return "", &ResolverRefusal{Code: ResolverUnknownAlias, Name: current}
		}
		if seen[current] {
			return "", &ResolverRefusal{Code: ResolverAliasCycle, Name: current}
		}
		seen[current] = true
		current = next
	}
	return "", &ResolverRefusal{Code: ResolverAliasChain, Name: name}
}

// Resolve turns a requested model into a declared one.
//
// Order: a matching condition rule first (declaration order is the only thing
// the operator fully controls), then an alias, then the name itself when a
// route declares it. A rule whose target cannot be resolved is skipped rather
// than silently sending the request to the wrong place; construction already
// refused such a rule, so this only guards a later edit.
func (r *Resolver) Resolve(model string, facts Facts) Resolution {
	requested := strings.TrimSpace(model)
	for _, rule := range r.rules {
		if !rule.Matches(facts) {
			continue
		}
		target, ok := r.follow(rule.Target)
		if !ok {
			continue
		}
		return Resolution{Model: target, Source: "rule:" + rule.Name}
	}
	if _, ok := r.aliases[requested]; ok {
		if resolved, err := r.followAlias(requested); err == nil {
			return Resolution{Model: resolved, Source: "alias:" + requested}
		}
	}
	if r.models[requested] {
		return Resolution{Model: requested, Source: "direct"}
	}
	return Resolution{Unrouted: true}
}

// follow resolves a rule target through the alias table.
func (r *Resolver) follow(target string) (string, bool) {
	if r.models[target] {
		return target, true
	}
	if _, ok := r.aliases[target]; !ok {
		return "", false
	}
	resolved, err := r.followAlias(target)
	if err != nil {
		return "", false
	}
	return resolved, true
}

// ErrUnrouted reports that a requested model matched nothing declared.
var ErrUnrouted = errors.New("gateway: model is not declared")
