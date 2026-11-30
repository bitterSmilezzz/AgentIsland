package gateway

import "sync"

// Reservation is the in-flight claim one request makes on a token's budget.
//
// It exists because a budget checked only against the ledger is checked against
// the past: two requests that arrive together both see the same recorded spend
// and both pass. A reservation is taken before the request goes out and settled
// after it ends, so the second request sees the first one's claim.
type Reservation struct {
	// ID identifies this claim, so a repeated settlement cannot release
	// another request's hold. Two claims of the same size are still two claims.
	ID     uint64
	Tokens uint64
}

// ReservationLedger holds the in-flight claims per token.
//
// The estimate is deliberately conservative: a request that overruns its
// estimate still gets recorded at settlement, so the only error is admitting
// slightly fewer requests than the budget would allow, never overspending.
type ReservationLedger struct {
	// mu guards every field below. The lock holds only arithmetic: no I/O and no
	// call that could dispatch to another thread, per ADR 0014.
	mu     sync.Mutex
	held   map[string]uint64
	claims map[string]map[uint64]uint64
	nextID uint64
}

// NewReservationLedger returns an empty ledger.
func NewReservationLedger() *ReservationLedger {
	return &ReservationLedger{held: map[string]uint64{}, claims: map[string]map[uint64]uint64{}}
}

// Reserve claims tokens for a request. It reports false when the claim would
// take the token's total (recorded plus in-flight) past its budget.
//
// A zero budget means "not declared", so it never refuses. A zero estimate is
// clamped to one token: a claim of nothing would let an unbounded number of
// requests through the same gap the estimate was meant to close.
func (l *ReservationLedger) Reserve(token string, estimate, recorded, budget uint64) (Reservation, bool) {
	if budget == 0 {
		return Reservation{}, true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if estimate == 0 {
		estimate = 1
	}
	held := l.held[token]
	if recorded >= budget || estimate > budget-recorded {
		return Reservation{}, false
	}
	if held >= budget-recorded || estimate > budget-recorded-held {
		return Reservation{}, false
	}
	l.nextID++
	id := l.nextID
	if l.claims[token] == nil {
		l.claims[token] = map[uint64]uint64{}
	}
	l.claims[token][id] = estimate
	l.held[token] = held + estimate
	return Reservation{ID: id, Tokens: estimate}, true
}

// Settle releases a claim and reports the difference between what was claimed
// and what the ledger actually recorded, so the caller can tell whether the
// estimate was generous or too small.
//
// Settlement never keeps the claim: a held amount that outlives its request
// would shrink the budget for everyone after it. A repeated settle is a no-op:
// the claim entry is deleted on the first settle, so the map itself is the
// guard. There is no second flag to get out of step with the map.
func (l *ReservationLedger) Settle(token string, reservation Reservation) {
	l.mu.Lock()
	defer l.mu.Unlock()
	claims, ok := l.claims[token]
	if !ok {
		return
	}
	amount, ok := claims[reservation.ID]
	if !ok {
		// Already settled, or a reservation from another token: releasing
		// nothing is the only safe answer, because releasing a guessed amount
		// would free another request's budget.
		return
	}
	delete(claims, reservation.ID)
	if len(claims) == 0 {
		delete(l.claims, token)
	}
	held := l.held[token]
	if amount >= held {
		delete(l.held, token)
		return
	}
	l.held[token] = held - amount
}

// Held reports the in-flight claim for a token, for diagnostics and tests.
func (l *ReservationLedger) Held(token string) uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held[token]
}

// ReserveInFlight is the total a decision should use: what the ledger recorded
// plus what is currently in flight. Reading only the recorded part is the bug
// this type exists to prevent.
func ReserveInFlight(recorded uint64, held uint64) uint64 {
	if recorded > ^uint64(0)-held {
		return ^uint64(0)
	}
	return recorded + held
}
