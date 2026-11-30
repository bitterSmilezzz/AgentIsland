package gitworktree

import (
	"errors"
	"strings"
	"testing"
)

// TestQuotaRefusesBeyondTheCeiling pins the ceiling itself: with two slots, the
// third live claim is refused and the refusal carries the numbers an operator
// needs to act.
func TestQuotaRefusesBeyondTheCeiling(t *testing.T) {
	m := NewManagerWithLimit(2)
	if err := m.Allocate("a", "task/a", "c0", true); err != nil {
		t.Fatal(err)
	}
	if err := m.Allocate("b", "task/b", "c0", true); err != nil {
		t.Fatal(err)
	}
	err := m.Allocate("c", "task/c", "c0", true)
	if err == nil {
		t.Fatal("the third claim must be refused")
	}
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("wrong refusal: %v", err)
	}
	var refusal *QuotaRefusal
	if !errors.As(err, &refusal) {
		t.Fatalf("the refusal must carry the numbers: %v", err)
	}
	if refusal.Limit != 2 || refusal.Active != 2 {
		t.Fatalf("limit and active: %+v", refusal)
	}
	// A refused allocation leaves no claim: the ceiling must not be consumed
	// by requests that were never admitted.
	if m.Active() != 2 {
		t.Fatalf("a refused claim must not be recorded: %d", m.Active())
	}
	if _, ok := m.Branch("c"); ok {
		t.Fatal("a refused task must own no branch")
	}
}

// TestQuotaFreesOnRelease pins that the ceiling counts live claims rather than
// allocations. A ceiling on how many were ever made would fill up after the
// first few long tasks and then refuse work forever.
func TestQuotaFreesOnRelease(t *testing.T) {
	m := NewManagerWithLimit(1)
	if err := m.Allocate("a", "task/a", "c0", true); err != nil {
		t.Fatal(err)
	}
	if err := m.Allocate("b", "task/b", "c0", true); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("the second claim must be refused: %v", err)
	}
	if !m.Release("a") {
		t.Fatal("release must report the claim it dropped")
	}
	if err := m.Allocate("b", "task/b", "c0", true); err != nil {
		t.Fatalf("a freed slot must be reusable: %v", err)
	}
}

// TestQuotaAllowsRefreshingAnOwnClaim pins the case that a naive counter gets
// wrong: re-allocating a task that already holds a claim does not raise the
// live count, so it must not be refused. Refusing it would leave a task unable
// to refresh its own claim once others filled the ceiling.
func TestQuotaAllowsRefreshingAnOwnClaim(t *testing.T) {
	m := NewManagerWithLimit(1)
	if err := m.Allocate("a", "task/a", "c0", true); err != nil {
		t.Fatal(err)
	}
	if err := m.Allocate("a", "task/a2", "c1", true); err != nil {
		t.Fatalf("refreshing an own claim must pass: %v", err)
	}
	if branch, ok := m.Branch("a"); !ok || branch != "task/a2" {
		t.Fatalf("the refresh must take effect: %q %v", branch, ok)
	}
	if m.Active() != 1 {
		t.Fatalf("a refresh is still one claim: %d", m.Active())
	}
}

// TestNoQuotaNeverRefuses pins the compatibility rule: an undeclared ceiling
// must not start refusing work. Every caller that existed before quotas did
// uses NewManager, and their behaviour cannot change.
func TestNoQuotaNeverRefuses(t *testing.T) {
	m := NewManager()
	if m.Limit() != 0 {
		t.Fatalf("no quota must report none: %d", m.Limit())
	}
	for _, id := range []string{"a", "b", "c", "d"} {
		if err := m.Allocate(id, "task/"+id, "c0", true); err != nil {
			t.Fatalf("%s must be admitted without a quota: %v", id, err)
		}
	}
	if m.Active() != 4 {
		t.Fatalf("all claims are live: %d", m.Active())
	}
	// A negative limit is "not declared" rather than "refuse everything": the
	// alternative would turn a typo into a gateway that admits nothing.
	if NewManagerWithLimit(-1).Limit() != 0 {
		t.Fatal("a negative limit must read as undeclared")
	}
}

// TestQuotaRefusalNamesTheNumbers pins the message: a bare boolean would send
// the operator to the logs to find out how many tasks hold the slots.
func TestQuotaRefusalNamesTheNumbers(t *testing.T) {
	err := &QuotaRefusal{Limit: 3, Active: 3, Task: "d"}
	message := err.Error()
	for _, want := range []string{"3", "quota"} {
		if !strings.Contains(message, want) {
			t.Fatalf("the refusal must mention %q: %s", want, message)
		}
	}
}
