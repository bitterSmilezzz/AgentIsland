package main

import (
	"strings"
	"testing"
)

// TestServeLockAdmitsOneInstance pins the single-instance rule at the entry
// point, not only inside the lock package.
//
// The rule is load-bearing for two design decisions that are easy to mistake
// for omissions: a budget check cannot race another process's recorded spend,
// and the in-memory reservation ledger is the only reservation there is. Both
// conclusions are only true while one serve owns a state directory, so this
// test is what keeps them true.
func TestServeLockAdmitsOneInstance(t *testing.T) {
	dir := t.TempDir()
	first, err := acquireServeLock(dir)
	if err != nil {
		t.Fatalf("the first instance must acquire: %v", err)
	}
	defer first.Release()
	second, err := acquireServeLock(dir)
	if err == nil {
		second.Release()
		t.Fatal("a second serve on the same state directory must be refused")
	}
	// The refusal has to name the state directory: two state directories are
	// two independent gateways, and an operator running both needs to know
	// which one is already taken.
	if !strings.Contains(err.Error(), "gateway.lock") {
		t.Fatalf("the refusal must name the lock file: %v", err)
	}
}

// TestServeLockIsReleasedForTheNextInstance pins the other half: a stopped
// serve must not leave the state directory locked, or a restart after a crash
// would need a manual file removal.
func TestServeLockIsReleasedForTheNextInstance(t *testing.T) {
	dir := t.TempDir()
	first, err := acquireServeLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	again, err := acquireServeLock(dir)
	if err != nil {
		t.Fatalf("a released state directory must be acquirable: %v", err)
	}
	if err := again.Release(); err != nil {
		t.Fatal(err)
	}
}

// TestAnotherInstanceHasItsOwnExitCode pins the code, because the operator's
// next action depends on telling the three failures apart: 2 means the command
// or the config is wrong, 3 means another serve already owns this directory.
func TestAnotherInstanceHasItsOwnExitCode(t *testing.T) {
	if exitAnotherInstance == 2 {
		t.Fatal("a busy state directory must not look like a usage error")
	}
	if exitAnotherInstance == 0 {
		t.Fatal("a refused start must not report success")
	}
}
