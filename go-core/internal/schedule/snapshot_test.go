package schedule

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeScheduleStore writes a version 1 store and returns its path.
func writeScheduleStore(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "schedule.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Only states the scheduler actually drives may set next_wake_ms. A paused or
// cancelled task still gets a next_occurrence preview, but waking for it would
// fire a task nobody asked to run.
func TestSnapshotOnlyDrivesStatesThatCanWake(t *testing.T) {
	// Two tasks with the same spec: one active (earliest wake), one paused.
	// The paused task must keep its preview but lose the wake selection.
	path := writeScheduleStore(t, `{"schema":1,"tasks":[
		{"id":"live","spec":{"kind":"hourly","minute":0},"overlap":"queue","is_running":false,"fire_count":0,"missed_count":0,"budget_spent":0},
		{"id":"halted","spec":{"kind":"hourly","minute":30},"overlap":"queue","is_running":false,"fire_count":0,"missed_count":0,"budget_spent":0}
	]}`)
	loc := time.UTC
	// 2026-01-01T00:10:00Z -> "live" next occurrence 01:00, "halted" 00:30.
	now := time.Date(2026, 1, 1, 0, 10, 0, 0, time.UTC).UnixMilli()

	view, err := ReadSnapshot(path, now, loc)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	for _, task := range view.Tasks {
		if task.NextOccurrenceMS == nil {
			t.Fatalf("%s: every task keeps its next-occurrence preview: %+v", task.ID, task)
		}
	}

	// Pause the earlier task: the wake time must move to the later one.
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetPaused("halted", true, 1); err != nil {
		t.Fatal(err)
	}
	paused, err := ReadSnapshot(path, now, loc)
	if err != nil {
		t.Fatalf("snapshot after pause: %v", err)
	}
	hourlyAt := func(hour, minute int) int64 {
		return time.Date(2026, 1, 1, hour, minute, 0, 0, time.UTC).UnixMilli()
	}
	if paused.NextWakeMS != hourlyAt(1, 0) {
		t.Fatalf("a paused task must not drive the wake time: got %d want %d",
			paused.NextWakeMS, hourlyAt(1, 0))
	}
	for _, task := range paused.Tasks {
		if task.ID == "halted" && task.State != statePaused {
			t.Fatalf("halted state not reported: %+v", task)
		}
	}
}

// With nothing to drive, the scheduler still wakes on its idle interval so a
// store edited from outside is noticed.
func TestSnapshotFallsBackToTheIdleInterval(t *testing.T) {
	path := writeScheduleStore(t, `{"schema":1,"tasks":[]}`)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	view, err := ReadSnapshot(path, now, time.UTC)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	// The interval is a product decision (a store edited from outside must be
	// noticed within a minute), so the assertion states the number instead of
	// recomputing it from the constant under test: comparing against the same
	// constant is true for any value and pins nothing.
	const wantIdleMS = int64(60_000)
	if view.NextWakeMS != now+wantIdleMS {
		t.Fatalf("idle fallback: got %d want %d", view.NextWakeMS, now+wantIdleMS)
	}
	if len(view.Tasks) != 0 {
		t.Fatalf("an empty store reports no tasks: %+v", view.Tasks)
	}
}

// Several waking tasks: the scheduler must pick the earliest, not the first or
// the last one it happened to iterate over.
func TestSnapshotPicksTheEarliestWakingTask(t *testing.T) {
	path := writeScheduleStore(t, `{"schema":1,"tasks":[
		{"id":"later","spec":{"kind":"daily","hour":23,"minute":0},"overlap":"queue","is_running":false,"fire_count":0,"missed_count":0,"budget_spent":0},
		{"id":"soonest","spec":{"kind":"hourly","minute":15},"overlap":"queue","is_running":false,"fire_count":0,"missed_count":0,"budget_spent":0},
		{"id":"middle","spec":{"kind":"daily","hour":3,"minute":0},"overlap":"queue","is_running":false,"fire_count":0,"missed_count":0,"budget_spent":0}
	]}`)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	view, err := ReadSnapshot(path, now, time.UTC)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	want := time.Date(2026, 1, 1, 0, 15, 0, 0, time.UTC).UnixMilli()
	if view.NextWakeMS != want {
		t.Fatalf("the earliest waking task must win: got %d want %d", view.NextWakeMS, want)
	}
}
