package schedule

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type harness struct {
	now    int64
	limit  int64
	sleeps []int64
	events []Event
}

func (h *harness) clock() int64 { return h.now }

func (h *harness) sleep(d time.Duration) {
	h.sleeps = append(h.sleeps, d.Milliseconds())
	h.now += d.Milliseconds()
}

func (h *harness) stop() bool { return h.now >= h.limit }

func (h *harness) record(e Event) { h.events = append(h.events, e) }

type countingExecutor struct{ calls []string }

func (c *countingExecutor) Execute(id, spec string) Outcome {
	c.calls = append(c.calls, id)
	return Succeeded
}

type failingExecutor struct{ calls []string }

func (f *failingExecutor) Execute(id, spec string) Outcome {
	f.calls = append(f.calls, id)
	return Failed
}

func hourlyTask(id, overlap string) map[string]any {
	spec := map[string]any{"kind": "hourly", "minute": 0}
	task := map[string]any{"id": id, "overlap": overlap, "spec": spec, "is_running": false}
	return task
}

func seedStore(t *testing.T, tasks ...map[string]any) Store {
	t.Helper()
	s := testStore(t)
	doc := map[string]any{"schema": 1, "last_tick_ms": 0, "tasks": tasks}
	data, err := json.Marshal(doc)
	requireOK(t, err)
	requireOK(t, os.WriteFile(s.path, data, 0o600))
	return s
}

func TestLoopFiresAtTheHourAndRespectsCalendarCap(t *testing.T) {
	s := seedStore(t, hourlyTask("job", "skip"))
	h := &harness{limit: 2 * hourMS}
	executor := &countingExecutor{}
	requireOK(t, RunLoop(s, executor, time.UTC, h.clock, h.sleep, h.stop, h.record))
	if len(executor.calls) != 1 || executor.calls[0] != "job" {
		t.Fatalf("executor calls: %v", executor.calls)
	}
	for _, slept := range h.sleeps {
		if slept > 15*60_000 {
			t.Fatalf("sleep %d exceeds the calendar cap", slept)
		}
	}
	if h.sleeps[0] != 15*60_000 || len(h.sleeps) != 8 {
		t.Fatalf("expected eight 15-minute naps to reach the hour, got %v", h.sleeps)
	}
	doc := readStore(t, s)
	task := doc.task("job")
	if task.fireCount != 1 || task.isRunning || task.runID != nil || *doc.lastTick != hourMS {
		t.Fatalf("bad settled state: %+v", task)
	}
}

func TestNoExecutorAbandonsInsteadOfRetrying(t *testing.T) {
	s := seedStore(t, hourlyTask("job", "skip"))
	h := &harness{limit: hourMS + 1}
	requireOK(t, RunLoop(s, NoExecutor{}, time.UTC, h.clock, h.sleep, h.stop, h.record))
	doc := readStore(t, s)
	task := doc.task("job")
	if task.fireCount != 1 || task.isRunning || task.runID != nil || task.retries != 1 {
		t.Fatalf("not-configured must abandon without retrying: %+v", task)
	}
}

func TestFailureRetriesExactlyOnce(t *testing.T) {
	s := seedStore(t, hourlyTask("job", "skip"))
	h := &harness{limit: hourMS + 1}
	executor := &failingExecutor{}
	requireOK(t, RunLoop(s, executor, time.UTC, h.clock, h.sleep, h.stop, h.record))
	doc := readStore(t, s)
	task := doc.task("job")
	if len(executor.calls) != 2 || task.isRunning || task.runID != nil || task.retries != 0 {
		t.Fatalf("calls=%v state=%+v", executor.calls, task)
	}
}

type editingExecutor struct {
	calls int
	onRun func()
}

func (e *editingExecutor) Execute(id, spec string) Outcome {
	e.calls++
	if e.onRun != nil {
		e.onRun()
	}
	return Succeeded
}

func TestEditingDuringExecutionCannotSettleTheRun(t *testing.T) {
	s := seedStore(t, hourlyTask("job", "skip"))
	h := &harness{limit: hourMS + 1}
	executor := &editingExecutor{}
	executor.onRun = func() {
		requireOK(t, s.Remove("job", h.now))
	}
	requireOK(t, RunLoop(s, executor, time.UTC, h.clock, h.sleep, h.stop, h.record))
	doc := readStore(t, s)
	if doc.task("job") != nil || executor.calls != 1 {
		t.Fatalf("edit during execution resurrected the task: %v", doc.tasks)
	}
}

func TestCorruptStoreBacksOffAndRecovers(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "schedule.json"))
	requireOK(t, err)
	requireOK(t, os.WriteFile(store.path, []byte("{"), 0o600))
	h := &harness{limit: 30 * 60_000}
	repaired := false
	onEvent := func(e Event) {
		h.record(e)
		if e.Kind == EventError && !repaired {
			repaired = true
			requireOK(t, os.WriteFile(store.path, []byte("{\"schema\":1,\"tasks\":[]}"), 0o600))
		}
	}
	requireOK(t, RunLoop(store, NoExecutor{}, time.UTC, h.clock, h.sleep, h.stop, onEvent))
	if !repaired || len(h.events) == 0 || h.events[0].Kind != EventError {
		t.Fatalf("first event must report the corrupt store: %+v", h.events)
	}
	if h.sleeps[0] != 60_000 {
		t.Fatalf("corrupt store must back off 60s, got %d", h.sleeps[0])
	}
}

func TestLoopReleaseLetsAnotherRunnerAcquire(t *testing.T) {
	s := seedStore(t, hourlyTask("job", "skip"))
	h := &harness{limit: hourMS}
	requireOK(t, RunLoop(s, NoExecutor{}, time.UTC, h.clock, h.sleep, h.stop, h.record))
	next, recovery, err := s.OpenRunner(hourMS)
	requireOK(t, err)
	if recovery != (Recovery{}) {
		t.Fatalf("unexpected recovery: %+v", recovery)
	}
	requireOK(t, next.Close())
}
