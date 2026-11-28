package schedule

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

const hourMS = 3_600_000

func TestReplaceAndRetryOwnDistinctRuns(t *testing.T) {
	s := testStore(t)
	requireOK(t, s.Add("job", hourly, "replace", 0))
	r, recovery, err := s.OpenRunner(0)
	requireOK(t, err)
	t.Cleanup(func() { r.Close() })
	if recovery != (Recovery{}) {
		t.Fatalf("unexpected recovery: %+v", recovery)
	}
	if _, _, err := s.OpenRunner(0); !errors.Is(err, ErrRunnerOwned) {
		t.Fatalf("second runner acquired the store: %v", err)
	}
	tick := func(now int64, action Action) RunID {
		t.Helper()
		reports, err := r.Tick(now, time.UTC)
		requireOK(t, err)
		if len(reports) != 1 || reports[0].Action != action || reports[0].RunID == nil {
			t.Fatalf("unexpected tick report: %+v", reports)
		}
		id := *reports[0].RunID
		current := readStore(t, s).tasks[0].runID
		if current == nil || *current != id {
			t.Fatal("run ID was returned before being persisted")
		}
		return id
	}
	first := tick(hourMS, Fire)
	replacement := tick(2*hourMS, ReplaceRunning)
	if first == replacement {
		t.Fatal("replacement reused the previous ID")
	}
	before := storeBytes(t, s)
	old, err := r.Settle("job", first, Fail, 2*hourMS)
	requireOK(t, err)
	if old.Applied || !bytes.Equal(before, storeBytes(t, s)) {
		t.Fatal("superseded result mutated the task")
	}
	retry, err := r.Settle("job", replacement, Fail, 2*hourMS)
	requireOK(t, err)
	current := readStore(t, s).tasks[0]
	if !retry.Applied || retry.Next == nil || *retry.Next == replacement || current.runID == nil ||
		*current.runID != *retry.Next || current.retries != 0 || current.fireCount != 2 {
		t.Fatalf("retry has invalid persisted state: %+v", current)
	}
	settled, err := r.Settle("job", *retry.Next, Fail, 2*hourMS)
	requireOK(t, err)
	current = readStore(t, s).tasks[0]
	if !settled.Applied || settled.Next != nil || current.isRunning || current.runID != nil {
		t.Fatal("second failure restarted an exhausted retry")
	}
	running := tick(3*hourMS, Fire)
	requireOK(t, s.Remove("job", 3*hourMS))
	requireOK(t, s.Add("job", hourly, "replace", 3*hourMS))
	latest := tick(4*hourMS, Fire)
	if latest == running {
		t.Fatal("recreated task reused deleted run ID")
	}
	removed, err := r.Settle("job", running, Finish, 4*hourMS)
	requireOK(t, err)
	if removed.Applied {
		t.Fatal("deleted attempt settled a task that reused its name")
	}
}

func TestRestartClearsInterruptedAndDiscardsQueue(t *testing.T) {
	s := testStore(t)
	requireOK(t, s.Add("job", hourly, "queue", 0))
	r, _, err := s.OpenRunner(0)
	requireOK(t, err)
	t.Cleanup(func() { r.Close() })
	reports, err := r.Tick(hourMS, time.UTC)
	requireOK(t, err)
	if len(reports) != 1 || reports[0].Action != Fire || reports[0].RunID == nil {
		t.Fatalf("missing initial run: %+v", reports)
	}
	first := *reports[0].RunID
	reports, err = r.Tick(2*hourMS, time.UTC)
	requireOK(t, err)
	if len(reports) != 1 || reports[0].Action != QueueOverlap || reports[0].RunID != nil {
		t.Fatalf("did not queue while running: %+v", reports)
	}
	queued, err := r.Settle("job", first, Finish, 2*hourMS)
	requireOK(t, err)
	if !queued.Applied || queued.Next == nil || *queued.Next == first || readStore(t, s).tasks[0].fireCount != 2 {
		t.Fatal("settlement did not promote queued work with a new ID")
	}
	for i := 3; i <= 8; i++ {
		reports, err = r.Tick(int64(i)*hourMS, time.UTC)
		requireOK(t, err)
		want := QueueOverlap
		if i == 8 {
			want = SkipOverlap
		}
		if len(reports) != 1 || reports[0].Action != want || reports[0].RunID != nil {
			t.Fatalf("tick %d should report %s: %+v", i, want, reports)
		}
	}
	requireOK(t, r.Close())
	if _, err := r.Tick(9*hourMS, time.UTC); !errors.Is(err, ErrRunnerClosed) {
		t.Fatalf("closed runner accepted tick: %v", err)
	}
	restarted, recovery, err := s.OpenRunner(8 * hourMS)
	requireOK(t, err)
	t.Cleanup(func() { restarted.Close() })
	if recovery != (Recovery{Interrupted: 1, DiscardedQueued: 5}) {
		t.Fatalf("bad recovery: %+v", recovery)
	}
	doc := readStore(t, s)
	task := doc.tasks[0]
	if task.isRunning || task.runID != nil || task.queued != 0 || task.retries != 0 ||
		task.fireCount != 2 || task.missedCount != 6 || *doc.lastTick != 8*hourMS {
		t.Fatalf("bad recovered state: %+v", task)
	}
	for _, at := range []int64{7 * hourMS, 8 * hourMS} {
		reports, err := restarted.Tick(at, time.UTC)
		requireOK(t, err)
		if len(reports) != 0 {
			t.Fatalf("replayed a previous tick at %d: %+v", at, reports)
		}
	}
	reports, err = restarted.Tick(9*hourMS, time.UTC)
	requireOK(t, err)
	if len(reports) != 1 || reports[0].Action != Fire || reports[0].RunID == nil {
		t.Fatalf("next tick did not resume normally: %+v", reports)
	}
}

func TestTickAppliesGapBudgetAndPauseRules(t *testing.T) {
	s := testStore(t)
	seed := []byte(`{"schema":1,"last_tick_ms":0,"tasks":[{"id":"z","spec":{"kind":"hourly","minute":0},"overlap":"skip"},{"id":"a","spec":{"kind":"hourly","minute":0},"overlap":"skip","state":"paused","budget_limit":0}]}`)
	requireOK(t, os.WriteFile(s.path, seed, 0o600))
	r, _, err := s.OpenRunner(0)
	requireOK(t, err)
	t.Cleanup(func() { r.Close() })
	requireOK(t, s.Add("once", json.RawMessage(`{"kind":"once","target_ms":3600000}`), "", 0))
	before := storeBytes(t, s)
	reports, err := r.Tick(1, time.UTC)
	requireOK(t, err)
	if len(reports) != 0 || !bytes.Equal(before, storeBytes(t, s)) {
		t.Fatal("idle tick rewrote the baseline")
	}
	requireOK(t, s.SetPaused("a", false, 0))
	reports, err = r.Tick(513*hourMS, time.UTC)
	requireOK(t, err)
	if len(reports) != 3 || reports[0].ID != "a" || reports[1].ID != "once" || reports[2].ID != "z" ||
		reports[0].Action != BudgetBlocked || reports[0].RunID != nil ||
		reports[2].Due != 512 || reports[2].MissedByGap != 511 || !reports[2].Truncated {
		t.Fatalf("unexpected reports: %+v", reports)
	}
	doc := readStore(t, s)
	once := doc.task("once")
	if once.state != stateFinished || once.runID == nil {
		t.Fatalf("once did not finish scheduling: %+v", once)
	}
	requireOK(t, s.SetPaused("once", false, 513*hourMS))
	doc = readStore(t, s)
	if doc.task("once").state != stateFinished {
		t.Fatal("manual resume reopened a completed one-shot")
	}
}
