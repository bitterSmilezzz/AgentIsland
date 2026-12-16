package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// runDaemonWithin calls runDaemon and fails instead of hanging. Every case here
// is about the decisions taken *before* the resident loop starts, so a case
// that reaches the loop means the startup wiring is wrong (for example, the
// recovery directory was derived from the wrong base).
func runDaemonWithin(t *testing.T, path string, nowMS int64, within time.Duration) int {
	t.Helper()
	done := make(chan int, 1)
	go func() { done <- runDaemon(path, nowMS, "") }()
	select {
	case code := <-done:
		return code
	case <-time.After(within):
		t.Fatal("runDaemon entered the resident loop; the startup decision never returned")
		return -1
	}
}

// TestRunDaemonRefusesAnEmptyScheduleStore pins the first refusal: without a
// store path there is nothing to schedule, and the answer is a usage failure
// rather than a running daemon with no state.
func TestRunDaemonRefusesAnEmptyScheduleStore(t *testing.T) {
	if code := runDaemonWithin(t, "", 1000, 5*time.Second); code != 2 {
		t.Fatalf("an empty store path must be a usage failure, got %d", code)
	}
}

// TestRunDaemonStopsWhenManagedRunLeasesAreUnreadable pins that startup
// recovery runs on the state directory next to the schedule store, and that a
// recovery that cannot read that state refuses to start. The leases path is a
// regular file, so the lease store cannot be opened.
func TestRunDaemonStopsWhenManagedRunLeasesAreUnreadable(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "managed-run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "managed-run", "leases"), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := runDaemonWithin(t, filepath.Join(dir, "schedule.json"), 1000, 5*time.Second); code != 1 {
		t.Fatalf("a recovery that cannot read managed-run state must refuse to start, got %d", code)
	}
}

// TestRunDaemonStopsWhenManagedRunRecordsAreUnreadable is the same refusal for
// the record half: leases may be fine while the records directory is not, and
// that must still stop the daemon rather than start it with half the state.
func TestRunDaemonStopsWhenManagedRunRecordsAreUnreadable(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "managed-run", "leases"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "managed-run", "records"), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := runDaemonWithin(t, filepath.Join(dir, "schedule.json"), 1000, 5*time.Second); code != 1 {
		t.Fatalf("a recovery that cannot read managed-run records must refuse to start, got %d", code)
	}
}
