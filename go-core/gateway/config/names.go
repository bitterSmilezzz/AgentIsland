package config

import "fmt"

// MaxConfigNameBytes bounds every operator-declared name that the ledger
// stores: token ids, route models, upstream names, member names, alias and rule
// names, projects.
//
// The bound is one number rather than seven because the reason is one record:
// ledger.MaxRecordBytes caps a single line, and a request fills token, model,
// upstream, requested, routing and project from these names, on top of the
// governance tags. Measured with all six saturated and tags present: 96 bytes
// each reaches 2113 — already over the cap; 80 reaches 1973 and still writes.
// The measured crossover is what set this number, not a round guess.
//
// It is a byte bound because the capped thing is the encoded record: names are
// stored as JSON, so escaping counts.
const MaxConfigNameBytes = 80

// checkName reports a declared name that the journal could not store.
func checkName(path, kind, value string, add func(string, string)) {
	if len(value) > MaxConfigNameBytes {
		add(path, fmt.Sprintf("%s must encode to at most %d bytes, got %d", kind, MaxConfigNameBytes, len(value)))
	}
}

// validateNames walks every configuration name that reaches the ledger.
//
// Splitting it from the per-block validators keeps the rule in one place: a new
// name field added to the ledger has one function to extend, not five.
func validateNames(cfg Config, add func(string, string)) {
	for i, u := range cfg.Upstreams {
		checkName(fmt.Sprintf("upstreams[%d].name", i), "upstream name", u.Name, add)
	}
	for i, t := range cfg.Tokens {
		checkName(fmt.Sprintf("tokens[%d].id", i), "token id", t.ID, add)
		checkName(fmt.Sprintf("tokens[%d].project", i), "project", t.Project, add)
	}
	for i, r := range cfg.Routes {
		checkName(fmt.Sprintf("routes[%d].model", i), "route model", r.Model, add)
		for j, m := range r.Members {
			checkName(fmt.Sprintf("routes[%d].members[%d]", i, j), "member name", m, add)
		}
		for j, a := range r.Candidates {
			checkName(fmt.Sprintf("routes[%d].candidates[%d].name", i, j), "member name", a.Name, add)
			checkName(fmt.Sprintf("routes[%d].candidates[%d].model", i, j), "model override", a.Model, add)
		}
	}
	for i, alias := range cfg.Routing.Aliases {
		checkName(fmt.Sprintf("routing.aliases[%d].name", i), "alias name", alias.Name, add)
		checkName(fmt.Sprintf("routing.aliases[%d].model", i), "alias target", alias.Model, add)
	}
	for i, rule := range cfg.Routing.Rules {
		checkName(fmt.Sprintf("routing.rules[%d].name", i), "rule name", rule.Name, add)
		checkName(fmt.Sprintf("routing.rules[%d].target", i), "rule target", rule.Target, add)
	}
}
