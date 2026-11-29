package server

import (
	"errors"
	"math"
	"sync"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// ErrNoCandidate means every member of a route is paused. It is a distinct
// answer from "model not allowed": the route exists and the token may use it,
// but the operator has taken every candidate out of service.
var ErrNoCandidate = errors.New("server: no candidate available")

// This file is the B3 first slice of route selection: one route, its declared
// members, and gateway.Strategy.Select. The chosen member reaches the existing
// forward path unchanged - protocol, credential, conversion and ledger still
// come from config.Upstream. The strategy only decides which one.
//
// Deliberately not here, each with its own later piece: nested groups and
// aliases, conditions/intent/sticky routing, cooldown plus health eviction with
// failover, and client adoption. None of them is emulated or half-declared.
//
// What feeds the strategies is only what this process actually observed:
//   - rotate and weight advance on routing rounds (a round is one selection
//     that produced a candidate);
//   - pace counts requests that were actually sent, and reserves a slot while a
//     selected request is still being prepared, so parallel requests do not all
//     lean on the same candidate in the window between selection and send;
//   - smart reads outcomes attributable to the upstream, and an unobserved
//     member stays unobserved rather than scoring 0 or 100;
//   - usage sums the token usage the ledger recorded, so an upstream that
//     reports nothing keeps an unknown reading instead of 0, and a nonsensical
//     or overflowing report is refused rather than wrapped.
//
// Durable readings across restarts are out of scope for this slice.

type selector struct {
	mu     sync.Mutex
	routes map[string]*routeState
}

type routeState struct {
	strategy gateway.Strategy
	members  []gateway.Candidate // declaration order, weight and pause applied
	rounds   uint64              // completed routing rounds: the rotate and weight ticket
	issued   []uint64            // sent requests per member: the pace reading
	reserved []uint64            // selected but not yet sent: keeps pace fair under load
	usage    []uint64            // recorded token usage per member: the usage reading
	usageSet []bool              // a recorded reading exists; absent is not 0
	passed   []bool              // last attributable outcome per member
	observed []bool              // an outcome is known; absent is not neutral
}

// newSelector builds route state from a validated config. It fails closed: a
// route whose members were not all declared as upstreams would select a
// candidate that cannot be reached, so it is rejected at construction.
func newSelector(cfg config.Config) (*selector, error) {
	declared := make(map[string]bool, len(cfg.Upstreams))
	for _, u := range cfg.Upstreams {
		declared[u.Name] = true
	}
	sel := &selector{routes: make(map[string]*routeState, len(cfg.Routes))}
	for _, r := range cfg.Routes {
		if len(r.Members) == 0 {
			return nil, errors.New("server: route " + r.Model + " has no members")
		}
		members := r.ResolvedCandidates()
		state := &routeState{
			strategy: r.Strategy,
			members:  members,
			reserved: make([]uint64, len(members)),
			issued:   make([]uint64, len(members)),
			usage:    make([]uint64, len(members)),
			usageSet: make([]bool, len(members)),
			passed:   make([]bool, len(members)),
			observed: make([]bool, len(members)),
		}
		for _, m := range members {
			if !declared[m.Name] {
				return nil, errors.New("server: route " + r.Model + " names unknown upstream " + m.Name)
			}
		}
		sel.routes[r.Model] = state
	}
	return sel, nil
}

// pick runs the route's strategy and returns the chosen member. The lock covers
// the computing part only: reading counters, running Select, advancing the
// round, and reserving the pace slot. No I/O and no window/tray call happens
// here.
func (sel *selector) pick(model string) (int, gateway.Candidate, error) {
	state, ok := sel.routes[model]
	if !ok {
		return 0, gateway.Candidate{}, ErrNoCandidate
	}
	sel.mu.Lock()
	defer sel.mu.Unlock()
	choice := state.strategy.Select(state.candidates(), state.rounds)
	if choice.Exhausted {
		return 0, gateway.Candidate{}, ErrNoCandidate
	}
	state.rounds++
	if state.strategy == gateway.StrategyPace {
		state.reserved[choice.Index]++
	}
	return choice.Index, state.members[choice.Index], nil
}

// selectionOf reports the member the strategy would choose for a model with no
// side effects. It exists so a test can state what the selector knows and then
// ask what follows, without sending a request.
func (sel *selector) selectionOf(model string) (int, bool) {
	state, ok := sel.routes[model]
	if !ok {
		return 0, false
	}
	sel.mu.Lock()
	defer sel.mu.Unlock()
	choice := state.strategy.Select(state.candidates(), state.rounds)
	if choice.Exhausted {
		return 0, false
	}
	return choice.Index, true
}

// candidates builds the strategy input. Only observed facts are published:
// a member with no attributable outcome has a nil health score, and a member
// with no recorded usage has a nil reading, which the strategies treat as
// unknown. Pace reads sent plus still-in-flight reservations.
func (st *routeState) candidates() []gateway.Candidate {
	out := make([]gateway.Candidate, len(st.members))
	for i, member := range st.members {
		candidate := gateway.Candidate{
			Name:   member.Name,
			Weight: member.Weight,
			Paused: member.Paused,
			Issued: st.issued[i] + st.reserved[i],
		}
		if st.usageSet[i] {
			usage := st.usage[i]
			candidate.Usage = &usage
		}
		if st.observed[i] {
			score := uint8(0)
			if st.passed[i] {
				score = 100
			}
			candidate.HealthScore = &score
		}
		out[i] = candidate
	}
	return out
}

// dispatched counts a request at the very moment it is sent, and clears the
// reservation pick made in the same critical section. Counting here rather than
// at selection time keeps a candidate that never reached the network from
// inflating the pace reading.
func (sel *selector) dispatched(model string, index int) {
	state, ok := sel.routes[model]
	if !ok || index < 0 || index >= len(state.issued) {
		return
	}
	sel.mu.Lock()
	if state.reserved[index] > 0 {
		state.reserved[index]--
	}
	state.issued[index]++
	sel.mu.Unlock()
}

// release undoes a pace reservation for a request that was refused locally: a
// failed conversion, an unwritable ledger, an unresolvable credential, a
// request that could not be built. A request that never went out says nothing
// about the upstream, so no outcome is recorded.
func (sel *selector) release(model string, index int) {
	state, ok := sel.routes[model]
	if !ok || index < 0 || index >= len(state.reserved) {
		return
	}
	sel.mu.Lock()
	if state.reserved[index] > 0 {
		state.reserved[index]--
	}
	sel.mu.Unlock()
}

// observe records what a request did and what was billed for it. An outcome is
// the request's own result, so it is recorded even when the ledger write failed
// - otherwise smart would lose track of an upstream that fails precisely when
// recording breaks. Usage is an accounting fact, so it only counts once the
// ledger holds it, and its absence stays absent.
func (sel *selector) observe(model string, index int, status ledger.Status, errClass string, clientGone, recorded bool, usage map[string]int64) {
	state, ok := sel.routes[model]
	if !ok || index < 0 || index >= len(state.observed) {
		return
	}
	pass, attributable := outcomeOf(status, errClass, clientGone)
	sel.mu.Lock()
	defer sel.mu.Unlock()
	if attributable {
		state.passed[index], state.observed[index] = pass, true
	}
	if !recorded || usage == nil {
		return
	}
	// The recorded envelope is input plus output, the same pair the ledger
	// keeps; cached and reasoning detail are parts of those two counts.
	input, output := usage["input"], usage["output"]
	if input < 0 || output < 0 {
		// A negative count is not a reading. Refusing it keeps the member
		// unknown instead of folding it into a number no upstream sent.
		return
	}
	state.usage[index] = addUsage(addUsage(state.usage[index], input), output)
	state.usageSet[index] = true
}

// localFailure classes describe a request the gateway never completed for a
// reason that is not the upstream's. They must not be read as a health signal.
var localFailure = map[string]bool{
	"credential_missing":   true,
	"request_build":        true,
	"protocol_unsupported": true,
	"stream_write":         true,
	"body_write":           true,
}

// outcomeOf maps a request result to "did the upstream pass" and "is this
// attributable to the upstream at all". A client that went away, or a local
// refusal, records nothing: canceling a request must not mark an upstream down.
func outcomeOf(status ledger.Status, errClass string, clientGone bool) (pass, attributable bool) {
	switch status {
	case ledger.StatusOK:
		// A finished answer is the upstream's merit even if the client closes
		// the connection right after reading it.
		return true, true
	case ledger.StatusFailed, ledger.StatusInterrupted:
		if clientGone {
			// The request was abandoned, not answered wrong.
			return false, false
		}
		return false, !localFailure[errClass]
	}
	return false, false
}

// addUsage adds an already-validated non-negative count, saturating instead of
// wrapping: a wrapped total would understate real usage.
func addUsage(current uint64, delta int64) uint64 {
	if delta < 0 {
		return current
	}
	d := uint64(delta)
	// MaxUint64-d, not MaxUint64-current: comparing in unsigned space is what
	// makes the check correct at current == 0, where an int64 cast of
	// MaxUint64 would wrap to -1 and report overflow for every positive delta.
	if current > math.MaxUint64-d {
		return math.MaxUint64
	}
	return current + d
}
