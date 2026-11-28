package schedule

import (
	"time"
)

// A week-long sleep would freeze the absolute instant computed from today's
// civil calendar. A zone change, tzdata update or DST rule change moves it,
// so wake at least this often and recompute.
const calendarRecheckMS int64 = 15 * 60_000

// A corrupt store must not inherit the calendar cap: retrying 60 seconds later
// is the point of the backoff, and 15 minutes would make it fifteen times slower.
const errorBackoffMS int64 = 60_000

type EventKind uint8

const (
	EventRecovered EventKind = iota
	EventTick
	EventError
)

type Event struct {
	Kind     EventKind
	Recovery Recovery
	Fired    []FiredTick
	Err      error
}

type FiredTick struct {
	ID          string
	Due         int
	MissedByGap uint64
	Action      Action
	Attempts    int
	Outcome     Outcome
}

// ActiveRun reports the persisted attempt that still owns the task.
func (r *Runner) ActiveRun(taskID string) (RunID, spec, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.owner == nil {
		return RunID{}, spec{}, false, ErrRunnerClosed
	}
	store, err := load(r.store.path)
	if err != nil {
		return RunID{}, spec{}, false, err
	}
	task := store.task(taskID)
	if task == nil || !task.isRunning || task.runID == nil {
		return RunID{}, spec{}, false, nil
	}
	return *task.runID, task.spec, true, nil
}

// Advance runs the state machine for due tasks and drives the executor.
// The write lock is released during Execute; each settlement re-reads the
// store and only applies to the attempt that was dispatched.
func (r *Runner) Advance(nowMS int64, loc *time.Location, executor Executor) ([]FiredTick, error) {
	reports, err := r.Tick(nowMS, loc)
	if err != nil {
		return nil, err
	}
	fired := make([]FiredTick, 0, len(reports))
	for _, report := range reports {
		current := report.RunID
		attempts := 0
		var outcome Outcome
		for current != nil && attempts < 8 {
			id, spec, ok, err := r.ActiveRun(report.ID)
			if err != nil {
				return fired, err
			}
			// The task may have been deleted or recreated while the previous
			// attempt was still running; that is not this attempt's business.
			if !ok || id != *current {
				break
			}
			outcome = executor.Execute(report.ID, spec.display())
			attempts++
			settled, err := r.Settle(report.ID, *current, followUp(outcome), nowMS)
			if err != nil {
				return fired, err
			}
			if !settled.Applied {
				break
			}
			current = settled.Next
		}
		fired = append(fired, FiredTick{ID: report.ID, Due: report.Due,
			MissedByGap: report.MissedByGap, Action: report.Action,
			Attempts: attempts, Outcome: outcome})
	}
	return fired, nil
}

// NextWakeMS returns the sleep budget, capped by the calendar recheck.
func (r *Runner) NextWakeMS(nowMS int64, loc *time.Location) int64 {
	wake := nowMS + errorBackoffMS
	if store, err := load(r.store.path); err == nil {
		earliest, found := int64(0), false
		for _, task := range store.tasks {
			if !task.canWake() {
				continue
			}
			next := task.spec.nextOccurrence(nowMS, loc)
			if next == nil || *next <= nowMS {
				continue
			}
			if !found || *next < earliest {
				earliest, found = *next, true
			}
		}
		if found {
			wake = earliest
		} else {
			wake = nowMS + idleWakeMS
		}
	}
	if capped := nowMS + calendarRecheckMS; capped < wake {
		return capped
	}
	return wake
}

type Clock func() int64
type Sleeper func(time.Duration)

// RunLoop prepares the runner, advances, then sleeps to the next beat. All
// side effects are injected so a test can run a week of schedule instantly.
func RunLoop(store Store, executor Executor, loc *time.Location, clock Clock, sleeper Sleeper,
	shouldStop func() bool, onEvent func(Event)) error {
	var runner *Runner
	defer func() {
		if runner != nil {
			runner.Close()
		}
	}()
	for !shouldStop() {
		now := clock()
		if runner == nil {
			opened, recovery, err := store.OpenRunner(now)
			if err != nil {
				onEvent(Event{Kind: EventError, Err: err})
				sleeper(time.Duration(errorBackoffMS) * time.Millisecond)
				continue
			}
			runner = opened
			if recovery != (Recovery{}) {
				onEvent(Event{Kind: EventRecovered, Recovery: recovery})
			}
		}
		fired, err := runner.Advance(now, loc, executor)
		if err != nil {
			onEvent(Event{Kind: EventError, Err: err})
		} else if len(fired) > 0 {
			onEvent(Event{Kind: EventTick, Fired: fired})
		}
		if shouldStop() {
			break
		}
		wake := runner.NextWakeMS(now, loc)
		delay := wake - clock()
		if delay < 0 {
			delay = 0
		}
		sleeper(time.Duration(delay) * time.Millisecond)
	}
	return nil
}
