package server

import (
	"agentisland.local/core/gateway"
)

// tokenPolicy builds the decision for one request: the token's declared limits
// plus what the ledger has actually recorded for it.
//
// The spend is read from the journal rather than from a counter, so a restart, a
// second process, or a failed write cannot make the budget read lower than it
// is. A ledger that cannot be read is a refusal, not a zero: "I could not check"
// must never look like "nothing was spent".
// projectOf returns the operator-declared project for a token. Empty means
// the config declared none; callers must keep that as "unassigned" rather than
// inventing a project name.
func (s *Server) projectOf(token string) string {
	policy, ok := s.policies[token]
	if !ok {
		return ""
	}
	return policy.Project
}

func (s *Server) tokenPolicy(token, model, remoteAddr string) (gateway.TokenPolicy, error) {
	policy, ok := s.policies[token]
	if !ok {
		return gateway.TokenPolicy{}, &gateway.TokenRefusal{Code: gateway.TokenUnknown}
	}
	if err := policy.Allows(model, remoteAddr, s.now().UnixMilli()); err != nil {
		return policy, err
	}
	if policy.Budget == 0 {
		// No budget declared: nothing to look up, and the declared limits above
		// already decided.
		return policy, nil
	}
	entries, err := s.ledger.Reconcile()
	if err != nil {
		return policy, &gateway.TokenRefusal{Code: gateway.TokenUnknown}
	}
	used := uint64(0)
	for _, entry := range entries {
		if entry.Token != token {
			continue
		}
		// A cache hit spent nothing upstream: the figure on its record is the
		// usage it avoided. Budgeting it would spend the same tokens twice —
		// once for the call that stored the answer, once for every hit — and
		// turn a saving into a refusal.
		//
		// Usage is per-request accounting of input plus output; cached and
		// reasoning detail are parts of those two counts and must not be added
		// again.
		usage := gateway.SpendUsage(entry.Upstream, entry.Usage)
		if usage == nil {
			continue
		}
		for _, key := range []string{"input", "output"} {
			if value := usage[key]; value > 0 {
				used += uint64(value)
			}
		}
	}
	policy.Used = used
	if err := policy.Allows(model, remoteAddr, s.now().UnixMilli()); err != nil {
		return policy, err
	}
	return policy, nil
}
