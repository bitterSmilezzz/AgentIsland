package alertstate

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestSaveAndLoadRoundTrip pins that a handled window survives a new process:
// that is the whole reason this file exists.
func TestSaveAndLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	state, err := Load(dir)
	if err != nil || len(state.Handled) != 0 {
		t.Fatalf("a missing file is an empty state, not an error: %+v, %v", state, err)
	}
	state.Add("error_rate:above:0.4", 180000, 180500)
	if err := state.Save(dir, time.UnixMilli(180500)); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir)
	if err != nil || !loaded.Has("error_rate:above:0.4", 180000) {
		t.Fatalf("the window must survive: %+v, %v", loaded, err)
	}
	// A different window of the same rule is new, and a different rule is new.
	if loaded.Has("error_rate:above:0.4", 240000) || loaded.Has("error_rate:above:0.5", 180000) {
		t.Fatalf("only the exact rule and window count as handled: %+v", loaded)
	}
}

// TestFutureVersionIsRefusedWithoutChangingIt keeps an older reader from
// rewriting a file it does not understand.
func TestFutureVersionIsRefusedWithoutChangingIt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	const body = "{\"version\": 99, \"handled\": [{\"rule\": \"x\"}]}\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(dir)
	if !errors.Is(err, ErrUnknownVersion) {
		t.Fatalf("a future file must be refused as a version error: %v", err)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil || string(data) != body {
		t.Fatalf("a refused file must keep its bytes: %s, %v", data, readErr)
	}
}

// TestRemoveReleasesTheWindow is what a failed send relies on: the window must
// stay open so the next run can still get the alert out.
func TestRemoveReleasesTheWindow(t *testing.T) {
	state, _ := Load(t.TempDir())
	state.Add("p95_ms:above:1200", 180000, 180500)
	if !state.Has("p95_ms:above:1200", 180000) {
		t.Fatal("add must record the window")
	}
	state.Remove("p95_ms:above:1200", 180000)
	if state.Has("p95_ms:above:1200", 180000) {
		t.Fatal("remove must release the window")
	}
	// A repeat add is a no-op, not a second entry.
	state.Add("p95_ms:above:1200", 180000, 180500)
	state.Add("p95_ms:above:1200", 180000, 180500)
	if len(state.Handled) != 1 {
		t.Fatalf("a repeated add must not duplicate: %+v", state.Handled)
	}
}

// TestSaveIsAtomicAndBounded pins two properties a state file needs: no
// half-written file (a torn file reads as "nothing was reported") and a bound.
func TestSaveIsAtomicAndBounded(t *testing.T) {
	dir := t.TempDir()
	state, _ := Load(dir)
	for i := 0; i < MaxHandled+5; i++ {
		state.Add("error_rate:above:0.4", int64(i)*1000, int64(i)*1000)
	}
	if err := state.Save(dir, time.UnixMilli(0)); err != nil {
		t.Fatal(err)
	}
	temporary, err := filepath.Glob(filepath.Join(dir, "."+FileName+".*"))
	if err != nil || len(temporary) != 0 {
		t.Fatalf("staging files must not survive: %v, %v", temporary, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Version int      `json:"version"`
		Handled []Handle `json:"handled"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("the written file must be whole: %v", err)
	}
	if len(parsed.Handled) != MaxHandled {
		t.Fatalf("the record must stay bounded: %d", len(parsed.Handled))
	}
	// The kept entries are the newest ones: dropping the newest would forget
	// what just happened.
	if parsed.Handled[len(parsed.Handled)-1].WindowStartMS != int64(MaxHandled+4)*1000 {
		t.Fatalf("the newest window must be kept: %+v", parsed.Handled[len(parsed.Handled)-1])
	}
}

// TestLockExcludesASecondRun pins the exclusion: two runs in the same window
// must not both send.
func TestLockExcludesASecondRun(t *testing.T) {
	dir := t.TempDir()
	now := time.UnixMilli(180500)
	first, held, err := Acquire(dir, now)
	if err != nil || held || first == nil {
		t.Fatalf("the first run must get the lock: %v, %v", held, err)
	}
	if _, held, err := Acquire(dir, now); err != nil || !held {
		t.Fatalf("a second run must be told the lock is held: %v, %v", held, err)
	}
	first.Release()
	if _, held, err := Acquire(dir, now); err != nil || held {
		t.Fatalf("release must free it: %v, %v", held, err)
	}
}

// TestStaleLockIsRecovered pins the ceiling on a lock left by a killed run:
// otherwise alerting would stop for ever after one crash.
func TestStaleLockRecoversAfterClockMovesBackwards(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, LockName)
	// The killed run wrote its lock, then the system clock was moved back: the
	// lock's timestamp is now ahead of the clock that reads it, so its age is
	// negative. Without an explicit rule that case never looks stale, and every
	// later alert run would skip its window forever.
	future := time.Now().Add(time.Hour)
	if err := os.WriteFile(path, []byte("999 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	lock, held, err := Acquire(dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if held || lock == nil {
		t.Fatalf("a lock dated ahead of the clock must be reclaimed: held=%v", held)
	}
	lock.Release()
}

func TestStaleLockIsRecovered(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, LockName)
	if err := os.WriteFile(path, []byte("12345 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-StaleLock - time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	lock, held, err := Acquire(dir, time.Now())
	if err != nil || held || lock == nil {
		t.Fatalf("a stale lock must be cleared: %v, %v", held, err)
	}
	lock.Release()
	// A fresh lock from another run is respected.
	path2 := filepath.Join(dir, LockName)
	if err := os.WriteFile(path2, []byte("12345 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, held, err := Acquire(dir, time.Now()); err != nil || !held {
		t.Fatalf("a fresh lock must be respected: %v, %v", held, err)
	}
}
