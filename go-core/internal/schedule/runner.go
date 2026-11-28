package schedule

import (
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"sync"
	"time"
)

const (
	stateActive          = "Active"
	statePaused          = "Paused"
	stateBudgetExhausted = "BudgetExhausted"
	stateCancelled       = "Cancelled"
	stateFinished        = "Finished"
	maxDue               = 512
)

var stateWireNames = map[string]string{
	stateActive: "active", statePaused: "paused", stateBudgetExhausted: "budget_exhausted",
	stateCancelled: "cancelled", stateFinished: "finished",
}

var (
	ErrRunnerOwned  = errors.New("schedule runner already owns the task store")
	ErrRunnerClosed = errors.New("schedule runner is closed")
)

// Runner holds the same lifetime lock as the Rust runner. Edits take the
// separate write lock. An executor can run between Tick and Settle.
type Runner struct {
	store Store
	owner *os.File
	mu    sync.Mutex
}

type Recovery struct {
	Interrupted     int
	DiscardedQueued uint64
}

func (s Store) OpenRunner(nowMS int64) (*Runner, Recovery, error) {
	owner, err := s.lock(".runner.lock", false)
	if errors.Is(err, errLockBusy) {
		return nil, Recovery{}, ErrRunnerOwned
	}
	if err != nil {
		return nil, Recovery{}, fmt.Errorf("task store io error: schedule runner lock: %w", err)
	}
	var recovery Recovery
	err = s.modify(nowMS, func(store *storedSchedule, _ bool) (bool, error) {
		for i := range store.tasks {
			task := &store.tasks[i]
			if task.isRunning {
				recovery.Interrupted++
				task.isRunning = false
				task.runID = nil
				task.retries = 0
			}
			task.noteMissed(task.queued)
			recovery.DiscardedQueued += task.queued
			task.queued = 0
		}
		return recovery.Interrupted > 0 || recovery.DiscardedQueued > 0, nil
	})
	if err != nil {
		owner.Close()
		return nil, Recovery{}, err
	}
	return &Runner{store: s, owner: owner}, recovery, nil
}

func (r *Runner) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.owner == nil {
		return nil
	}
	err := r.owner.Close()
	r.owner = nil
	return err
}

type Action string

const (
	Fire           Action = "Fire"
	SkipOverlap    Action = "SkipOverlap"
	QueueOverlap   Action = "QueueOverlap"
	ReplaceRunning Action = "ReplaceRunning"
	BudgetBlocked  Action = "BudgetBlocked"
)

type TickReport struct {
	ID          string
	Due         int
	MissedByGap uint64
	Truncated   bool
	Action      Action
	RunID       *RunID
}

// Tick reports dispatchable runs only after their identities are on disk.
func (r *Runner) Tick(nowMS int64, loc *time.Location) ([]TickReport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.owner == nil {
		return nil, ErrRunnerClosed
	}
	if loc == nil {
		return nil, errors.New("schedule tick requires a time zone")
	}
	reports := make([]TickReport, 0)
	err := r.store.modify(nowMS, func(store *storedSchedule, missingBaseline bool) (bool, error) {
		from := *store.lastTick
		if nowMS <= from {
			return missingBaseline, nil
		}
		store.lastTick = &nowMS
		for i := range store.tasks {
			task := &store.tasks[i]
			if !task.canWake() {
				continue
			}
			due, truncated := countDue(task.spec, from, nowMS, loc)
			if due == 0 {
				continue
			}
			missed := uint64(due - 1)
			task.noteMissed(missed)
			action := task.onTick()
			report := TickReport{ID: task.id, Due: due, MissedByGap: missed, Truncated: truncated, Action: action}
			if action == Fire || action == ReplaceRunning {
				task.runID = newRunID()
				report.RunID = task.runID
			}
			reports = append(reports, report)
		}
		return len(reports) != 0, nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(reports, func(i, j int) bool { return reports[i].ID < reports[j].ID })
	return reports, nil
}

func countDue(s spec, from, until int64, loc *time.Location) (int, bool) {
	for count := 0; ; count++ {
		next := s.nextOccurrence(from, loc)
		if next == nil || *next > until {
			return count, false
		}
		if count == maxDue {
			return count, true
		}
		from = *next
	}
}

func (t *storedTask) canWake() bool {
	return t.state == stateActive || t.state == stateBudgetExhausted
}

func (t *storedTask) budgetExhausted() bool {
	return t.limit != nil && t.spent >= *t.limit
}

func (t *storedTask) noteMissed(count uint64) {
	t.missedCount += min(count, math.MaxUint64-t.missedCount)
}

func (t *storedTask) onTick() Action {
	if t.state == stateBudgetExhausted || t.budgetExhausted() {
		t.state = stateBudgetExhausted
		return BudgetBlocked
	}
	if !t.isRunning {
		t.isRunning = true
		t.fireCount++
		t.retries = 1
		if t.spec.kind == "once" {
			t.state = stateFinished
		}
		return Fire
	}
	switch t.overlap {
	case "replace":
		t.fireCount++
		t.retries = 1
		return ReplaceRunning
	case "queue":
		if t.queued < maxQueuedOverlaps {
			t.queued++
			return QueueOverlap
		}
	}
	t.missedCount++
	return SkipOverlap
}

type FollowUp uint8

const (
	Finish FollowUp = iota
	Fail
	Abandon
)

type Settlement struct {
	Applied bool
	Next    *RunID
}

// Settle commits only if runID still owns the task. A deleted or replaced
// attempt cannot release a newer run or claim its retry budget.
func (r *Runner) Settle(taskID string, runID RunID, followUp FollowUp, nowMS int64) (Settlement, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.owner == nil {
		return Settlement{}, ErrRunnerClosed
	}
	if followUp > Abandon {
		return Settlement{}, errors.New("unknown schedule run result")
	}
	var result Settlement
	err := r.store.modify(nowMS, func(store *storedSchedule, _ bool) (bool, error) {
		task := store.task(taskID)
		if task == nil || !task.isRunning || task.runID == nil || *task.runID != runID {
			return false, nil
		}
		task.isRunning = false
		task.runID = nil
		switch {
		case followUp == Abandon:
		case followUp == Fail && task.retries > 0:
			task.retries = 0
			task.isRunning = true
		case task.queued > 0:
			task.queued--
			task.fireCount++
			task.retries = 1
			task.isRunning = true
		}
		if task.isRunning {
			task.runID = newRunID()
		}
		result = Settlement{Applied: true, Next: task.runID}
		return true, nil
	})
	if err != nil {
		return Settlement{}, err
	}
	return result, nil
}
