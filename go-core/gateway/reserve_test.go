package gateway

import "testing"

// TestTwoInFlightRequestsCannotBothCrossTheBudget is the bug this exists to
// prevent: with only the recorded spend consulted, both requests see room and
// both pass.
func TestTwoInFlightRequestsCannotBothCrossTheBudget(t *testing.T) {
	ledger := NewReservationLedger()
	// Budget 100, nothing recorded, two requests estimated at 60 each.
	first, ok := ledger.Reserve("t", 60, 0, 100)
	if !ok {
		t.Fatal("the first claim must fit")
	}
	if ledger.Held("t") != 60 {
		t.Fatalf("the first claim must be held: %d", ledger.Held("t"))
	}
	// The second one would take the total to 120, past the budget.
	if _, ok := ledger.Reserve("t", 60, 0, 100); ok {
		t.Fatal("the second claim must be refused, not admitted on the recorded spend alone")
	}
	// After the first settles, the second fits again.
	ledger.Settle("t", first)
	if _, ok := ledger.Reserve("t", 60, 0, 100); !ok {
		t.Fatal("after settlement the claim must fit")
	}
}

// TestRecordedAndInFlightAreAddedTogether pins the arithmetic: a decision that
// reads only one of the two halves admits an overspend.
func TestRecordedAndInFlightAreAddedTogether(t *testing.T) {
	ledger := NewReservationLedger()
	// recorded 20 of 100: the claim itself (90) is what crosses the budget.
	// The numbers are chosen so only the recorded+estimate test can refuse:
	// recorded alone (20) is far below the budget, and in-flight alone is zero,
	// so a check that forgets either half admits this claim. The previous
	// fixture used 30 against 80 recorded, where BOTH halves refused for the
	// same reason and the case could not tell them apart — an ablation that
	// dropped `estimate > budget-recorded` still passed it.
	if _, ok := ledger.Reserve("t", 90, 20, 100); ok {
		t.Fatal("recorded and estimate must be combined before deciding")
	}
	if ReserveInFlight(80, 30) != 110 {
		t.Fatalf("in-flight total: %d", ReserveInFlight(80, 30))
	}
	// The other half: nothing recorded, a claim already held. Only the in-flight
	// test refuses this one, so dropping the held check is caught here.
	if first, ok := ledger.Reserve("t", 60, 0, 100); !ok {
		t.Fatal("the first claim must fit")
	} else {
		_ = first
	}
	if _, ok := ledger.Reserve("t", 50, 0, 100); ok {
		t.Fatal("in-flight plus the new claim must cross the budget")
	}
	// A claim that fits both halves is admitted.
	if _, ok := ledger.Reserve("t", 20, 20, 100); !ok {
		t.Fatal("a claim that fits must be admitted")
	}
}

// TestUndeclaredBudgetNeverRefuses keeps the "0 means not declared" rule.
func TestUndeclaredBudgetNeverRefuses(t *testing.T) {
	ledger := NewReservationLedger()
	for i := 0; i < 5; i++ {
		if _, ok := ledger.Reserve("t", 1_000_000, 5_000_000, 0); !ok {
			t.Fatal("an undeclared budget must never refuse")
		}
	}
	if ledger.Held("t") != 0 {
		t.Fatalf("an undeclared budget holds nothing: %d", ledger.Held("t"))
	}
}

// TestSettlementReleasesTheClaim pins that a claim never outlives its request:
// a leftover hold would shrink the budget for everyone after it.
func TestSettlementReleasesTheClaim(t *testing.T) {
	ledger := NewReservationLedger()
	first, ok := ledger.Reserve("t", 40, 0, 100)
	if !ok {
		t.Fatal("first claim")
	}
	second, ok := ledger.Reserve("t", 40, 0, 100)
	if !ok {
		t.Fatal("second claim")
	}
	if held := ledger.Held("t"); held != 80 {
		t.Fatalf("both claims held: %d", held)
	}
	ledger.Settle("t", first)
	ledger.Settle("t", second)
	if held := ledger.Held("t"); held != 0 {
		t.Fatalf("all claims must be released: %d", held)
	}
	// Settling twice must not release someone else's claim.
	third, _ := ledger.Reserve("t", 50, 0, 100)
	ledger.Settle("t", first)
	if ledger.Held("t") != 50 {
		t.Fatalf("an extra settle must not release another request's claim: %d", ledger.Held("t"))
	}
	ledger.Settle("t", third)
}

// TestZeroEstimateIsClampedToOne keeps a zero estimate from opening a hole: an
// unbounded number of "zero-cost" requests would all pass.
func TestZeroEstimateIsClampedToOne(t *testing.T) {
	ledger := NewReservationLedger()
	// Budget 2, so exactly two one-token claims fit.
	if _, ok := ledger.Reserve("t", 0, 0, 2); !ok {
		t.Fatal("the first clamped claim must fit")
	}
	if _, ok := ledger.Reserve("t", 0, 0, 2); !ok {
		t.Fatal("the second clamped claim must fit")
	}
	if _, ok := ledger.Reserve("t", 0, 0, 2); ok {
		t.Fatal("a zero estimate must still consume one unit of budget")
	}
}

// TestTokensAreIndependent keeps one token's claims from blocking another.
func TestTokensAreIndependent(t *testing.T) {
	ledger := NewReservationLedger()
	if _, ok := ledger.Reserve("a", 90, 0, 100); !ok {
		t.Fatal("token a")
	}
	if _, ok := ledger.Reserve("b", 90, 0, 100); !ok {
		t.Fatal("token b must not see token a's claim")
	}
	if ledger.Held("a") != 90 || ledger.Held("b") != 90 {
		t.Fatalf("claims are per token: a=%d b=%d", ledger.Held("a"), ledger.Held("b"))
	}
}
