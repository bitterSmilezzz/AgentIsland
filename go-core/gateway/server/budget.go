package server

import (
	"encoding/json"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/ledger"
)

// budgetEstimate is the in-flight claim one request makes before its real usage
// is known.
//
// The claim's job is narrow: stop two requests that arrive together from both
// passing a budget checked only against what the journal has recorded. It is
// therefore a *lower bound* on what the request will consume, not an upper
// bound: the declared output ceiling is the cheapest honest floor (a request
// that declares eight output tokens will be billed at least those), and the
// input side is left to settlement because the gateway cannot price it before
// the upstream answers.
//
// Using an upper bound here was the first attempt and it was wrong in a way a
// test caught immediately: a small budget was consumed by the estimate alone, so
// the very first request was refused. A reservation that refuses work the budget
// can afford is not conservative, it is broken.
func budgetEstimate(bodyBytes int, maxOutput int) uint64 {
	_ = bodyBytes
	if maxOutput <= 0 {
		// With no declared ceiling the request claims the smallest unit that
		// still closes the window: one token per in-flight request.
		return 1
	}
	return uint64(maxOutput)
}

// budgetHold binds the ledger attribution to the same policy used to admit the request.
type budgetHold struct {
	token   gateway.Reservation
	group   gateway.Reservation
	route   gateway.Reservation
	groupID string
	routeID string
	project string
}

func (h budgetHold) Empty() bool {
	return h.token.Tokens == 0 && h.group.Tokens == 0 && h.route.Tokens == 0
}

const budgetLedgerUnavailable = "budget_ledger_unavailable"

// Serialize the read and reserve step with claim release. A completed request
// publishes its result before releasing its claim, so a reader cannot miss both.
func (s *Server) reserveBudget(token, model, remoteAddr string, estimate uint64) (budgetHold, bool, string) {
	s.mu.Lock()
	policy, ok := s.policies[token]
	groupBudget, groupDeclared := s.groupBudgets[policy.Group]
	routeBudget := s.routeBudgets[model]
	s.mu.Unlock()
	if !ok {
		return budgetHold{}, false, gateway.TokenUnknown
	}
	if err := policy.Allows(model, remoteAddr, s.now().UnixMilli()); err != nil {
		return budgetHold{}, false, err.Error()
	}
	hold := budgetHold{project: policy.Project}
	if groupDeclared {
		hold.groupID = ledger.NewID("quota-group", policy.Group)
	}
	// The route budget is keyed on the route model, which is exactly what the
	// ledger freezes on every record: no extra field is needed to attribute an
	// old request to the route it ran.
	if routeBudget != 0 {
		hold.routeID = model
	}
	if policy.Budget == 0 && groupBudget == 0 && routeBudget == 0 {
		return hold, true, ""
	}

	s.budgetMu.Lock()
	defer s.budgetMu.Unlock()
	entries, err := s.ledger.Reconcile()
	if err != nil {
		return budgetHold{}, false, budgetLedgerUnavailable
	}
	var tokenUsed, groupUsed, routeUsed uint64
	for _, entry := range entries {
		usage := gateway.SpendUsage(entry.Upstream, entry.Usage)
		if policy.Budget != 0 && entry.Token == token {
			tokenUsed = addBudgetUsage(tokenUsed, usage)
		}
		if groupBudget != 0 && entry.GroupID == hold.groupID {
			groupUsed = addBudgetUsage(groupUsed, usage)
		}
		if routeBudget != 0 && entry.Model == hold.routeID {
			routeUsed = addBudgetUsage(routeUsed, usage)
		}
	}
	hold.token, ok = reserveRemaining(s.reservations, token, estimate, tokenUsed, policy.Budget)
	if !ok {
		return budgetHold{}, false, gateway.TokenBudgetExceeded
	}
	hold.group, ok = reserveRemaining(s.groupReservations, hold.groupID, estimate, groupUsed, groupBudget)
	if !ok {
		s.reservations.Settle(token, hold.token)
		return budgetHold{}, false, gateway.GroupBudgetExceeded
	}
	hold.route, ok = reserveRemaining(s.routeReservations, hold.routeID, estimate, routeUsed, routeBudget)
	if !ok {
		s.reservations.Settle(token, hold.token)
		s.groupReservations.Settle(hold.groupID, hold.group)
		return budgetHold{}, false, gateway.RouteBudgetExceeded
	}
	return hold, true, ""
}

func addBudgetUsage(used uint64, usage map[string]int64) uint64 {
	for _, key := range [...]string{"input", "output"} {
		if value := usage[key]; value > 0 {
			used = gateway.ReserveInFlight(used, uint64(value))
		}
	}
	return used
}

func reserveRemaining(claims *gateway.ReservationLedger, key string, estimate, recorded, budget uint64) (gateway.Reservation, bool) {
	if budget == 0 {
		return gateway.Reservation{}, true
	}
	used := gateway.ReserveInFlight(recorded, claims.Held(key))
	if used >= budget {
		return gateway.Reservation{}, false
	}
	if room := budget - used; estimate > room {
		estimate = room
	}
	return claims.Reserve(key, estimate, recorded, budget)
}

func (s *Server) settleBudget(token string, hold budgetHold) {
	s.budgetMu.Lock()
	defer s.budgetMu.Unlock()
	s.reservations.Settle(token, hold.token)
	s.groupReservations.Settle(hold.groupID, hold.group)
	s.routeReservations.Settle(hold.routeID, hold.route)
}

// maxOutputOf reads the declared output ceiling from the request body.
//
// It reads the three fields the protocols actually use — max_tokens (Chat and
// Messages), max_output_tokens (Responses) and generationConfig.maxOutputTokens
// (Gemini) — and reports 0 when none is declared. A missing ceiling is not
// treated as a guess: the estimate then claims the smallest unit that still
// closes the window.
func maxOutputOf(body []byte) int {
	var probe struct {
		MaxTokens        int `json:"max_tokens"`
		MaxOutputTokens  int `json:"max_output_tokens"`
		GenerationConfig struct {
			MaxOutputTokens int `json:"maxOutputTokens"`
		} `json:"generationConfig"`
	}
	if json.Unmarshal(body, &probe) != nil {
		return 0
	}
	if probe.MaxOutputTokens > 0 {
		return probe.MaxOutputTokens
	}
	if probe.GenerationConfig.MaxOutputTokens > 0 {
		return probe.GenerationConfig.MaxOutputTokens
	}
	return probe.MaxTokens
}
