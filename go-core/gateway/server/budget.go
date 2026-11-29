package server

import (
	"encoding/json"

	"agentisland.local/core/gateway"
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

// reserveBudget takes the in-flight claim for one request, reading the recorded
// spend from the journal so a restart cannot hand a spent budget back.
//
// Every path that refuses here writes no ledger entry and sends nothing: the
// claim is the gate, not a record.
func (s *Server) reserveBudget(token, model, remoteAddr string, estimate uint64) (gateway.Reservation, bool, string) {
	policy, err := s.tokenPolicy(token, model, remoteAddr)
	if err != nil {
		return gateway.Reservation{}, false, err.Error()
	}
	if policy.Budget == 0 {
		// Nothing declared, nothing to reserve.
		return gateway.Reservation{}, true, ""
	}
	// The claim is capped at what is actually left. Taking the whole declared
	// ceiling would make a small budget unusable: a request declaring eight
	// output tokens against six remaining would be refused although it could
	// legitimately run and simply be cut off by the upstream. The claim below
	// one token means there is nothing left at all.
	remaining := uint64(0)
	if policy.Used < policy.Budget {
		remaining = policy.Budget - policy.Used
	}
	if held := s.reservations.Held(token); held >= remaining {
		return gateway.Reservation{}, false, gateway.TokenBudgetExceeded
	}
	if room := remaining - s.reservations.Held(token); estimate > room {
		estimate = room
	}
	claim, ok := s.reservations.Reserve(token, estimate, policy.Used, policy.Budget)
	if !ok {
		return gateway.Reservation{}, false, gateway.TokenBudgetExceeded
	}
	return claim, true, ""
}

// settleBudget releases the claim. The recorded usage replaces it on the next
// request, because the journal is read again then.
func (s *Server) settleBudget(token string, claim gateway.Reservation) {
	s.reservations.Settle(token, claim)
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
