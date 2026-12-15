// Package orchestration holds TASK-02's Chief orchestration judgements:
// decomposition with de-duplication, idempotent (topic, worker) watches,
// failure incidents that are never auto-reassigned, budget/stop guards, and
// topic-scoped memory reads. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/chief_orchestration.rs.
//
// Pure judgement only: no IO, no processes, no real dispatch to workers.
package orchestration

import "strings"

// SubTask is one decomposed piece of a goal.
type SubTask struct {
	Topic string
	Title string
}

// DedupKey is topic + normalized title (all whitespace removed; case kept —
// whether case differences are the same task is a human decision).
func DedupKey(task SubTask) string {
	var b strings.Builder
	b.WriteString(task.Topic)
	b.WriteByte(0x1f)
	for _, r := range task.Title {
		if r != ' ' && r != '\t' && r != '\n' && r != '\r' && r != '\u3000' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Decomposition is the outcome of decomposing a goal.
type Decomposition struct {
	AlreadyDone bool
	Tasks       []SubTask
}

// Decompose de-duplicates tasks by key, keeps the first occurrence, and
// preserves input order. An empty result means the goal is already done.
func Decompose(tasks []SubTask) Decomposition {
	seen := map[string]bool{}
	kept := make([]SubTask, 0, len(tasks))
	for _, t := range tasks {
		key := DedupKey(t)
		if seen[key] {
			continue
		}
		seen[key] = true
		kept = append(kept, t)
	}
	if len(kept) == 0 {
		return Decomposition{AlreadyDone: true}
	}
	return Decomposition{Tasks: kept}
}

// BudgetUnit is the unit a budget ledger counts.
type BudgetUnit string

const (
	UnitTokens  BudgetUnit = "tokens"
	UnitTasks   BudgetUnit = "tasks"
	UnitSeconds BudgetUnit = "seconds"
)

// BudgetLedger is a unit-carrying budget.
type BudgetLedger struct {
	Unit  BudgetUnit
	Limit uint64
	Spent uint64
}

func (b *BudgetLedger) Remaining() uint64 {
	if b.Spent >= b.Limit {
		return 0
	}
	return b.Limit - b.Spent
}

func (b *BudgetLedger) Exhausted() bool { return b.Spent >= b.Limit }

func (b *BudgetLedger) RecordSpend(amount uint64) {
	b.Spent += amount
}

// CheckInRecord is a worker's last check-in.
type CheckInRecord struct {
	Worker     string
	LastSeenMS int64
}

// CheckinTimeoutMS: 5 minutes without a check-in marks a worker stale.
const CheckinTimeoutMS int64 = 5 * 60 * 1000

// Refusal is a fixed refusal code.
type Refusal string

const (
	RefusalStopped            Refusal = "stopped"
	RefusalBudgetExhausted    Refusal = "budget_exhausted"
	RefusalAlreadyAssigned    Refusal = "already_assigned"
	RefusalCrossTopicMemory   Refusal = "cross_topic_memory"
	RefusalIncidentNotFound   Refusal = "incident_not_found"
	RefusalAlreadyReassigned  Refusal = "already_reassigned"
	RefusalSameWorkerReassign Refusal = "same_worker_reassign"
)

// FailureIncident records one worker failure waiting for a human decision.
type FailureIncident struct {
	IncidentID string
	TaskKey    string
	Worker     string
	Reason     string
	Reassigned bool
}

// Orchestration is the Chief's in-memory state.
type Orchestration struct {
	Watched         [][2]string
	Assigned        []SubTask
	RemainingBudget *uint64
	BudgetLedger    *BudgetLedger
	Stopped         bool
	Incidents       []FailureIncident
	Checkins        map[string]CheckInRecord
}

// New returns an empty orchestration.
func New() *Orchestration {
	return &Orchestration{Checkins: map[string]CheckInRecord{}}
}

// WithBudget sets a unit-carrying budget ledger and the legacy remaining
// budget to the same limit.
func (o *Orchestration) WithBudget(unit BudgetUnit, limit uint64) *Orchestration {
	o.BudgetLedger = &BudgetLedger{Unit: unit, Limit: limit}
	r := limit
	o.RemainingBudget = &r
	return o
}

// Checkin records a worker's heartbeat.
func (o *Orchestration) Checkin(worker string, nowMS int64) {
	o.Checkins[worker] = CheckInRecord{Worker: worker, LastSeenMS: nowMS}
}

// IsWorkerStale reports whether the worker has not checked in for >= timeoutMS.
// A worker that has never checked in is not stale (it is not yet ready).
func (o *Orchestration) IsWorkerStale(worker string, nowMS, timeoutMS int64) bool {
	rec, ok := o.Checkins[worker]
	if !ok {
		return false
	}
	return nowMS-rec.LastSeenMS >= timeoutMS
}

// AcceptsNewWork: stopped or budget exhausted refuses new work; running workers
// are never interrupted by a stop.
func (o *Orchestration) AcceptsNewWork() bool {
	if o.Stopped {
		return false
	}
	if o.BudgetLedger != nil && o.BudgetLedger.Exhausted() {
		return false
	}
	if o.RemainingBudget != nil && *o.RemainingBudget == 0 {
		return false
	}
	return true
}

// Assign gives a subtask to a worker. Refuses when stopped, when the budget is
// exhausted, or when the same subtask (by dedup key) was already assigned.
func (o *Orchestration) Assign(task SubTask, worker string) Refusal {
	if !o.AcceptsNewWork() {
		if o.Stopped {
			return RefusalStopped
		}
		return RefusalBudgetExhausted
	}
	key := DedupKey(task)
	for _, existing := range o.Assigned {
		if DedupKey(existing) == key {
			return RefusalAlreadyAssigned
		}
	}
	o.Assigned = append(o.Assigned, task)
	return ""
}

// Watch starts watching a (topic, worker) pair. Idempotent: true only when
// newly registered.
func (o *Orchestration) Watch(topic, worker string) bool {
	for _, p := range o.Watched {
		if p[0] == topic && p[1] == worker {
			return false
		}
	}
	o.Watched = append(o.Watched, [2]string{topic, worker})
	return true
}

// Spend consumes budget: the ledger is updated and the legacy remaining budget
// synced with its remainder.
func (o *Orchestration) Spend(amount uint64) {
	if o.BudgetLedger != nil {
		o.BudgetLedger.RecordSpend(amount)
		r := o.BudgetLedger.Remaining()
		o.RemainingBudget = &r
	} else if o.RemainingBudget != nil {
		if *o.RemainingBudget > amount {
			r := *o.RemainingBudget - amount
			o.RemainingBudget = &r
		} else {
			zero := uint64(0)
			o.RemainingBudget = &zero
		}
	}
}

// MemoryScope is one memory entry: its topic and content.
type MemoryScope struct {
	Topic   string
	Content string
}

// ReadMemory returns the contents of memories that belong to topic. A memory
// from another topic refuses the whole read: cross-topic memory is how context
// pollution happens.
func (o *Orchestration) ReadMemory(topic string, memories []MemoryScope) ([]string, Refusal) {
	allowed := make([]string, 0, len(memories))
	for _, m := range memories {
		if m.Topic == topic {
			allowed = append(allowed, m.Content)
		} else {
			return nil, RefusalCrossTopicMemory
		}
	}
	return allowed, ""
}

// RecordFailure records a worker failure and returns the incident id. The task
// stays assigned (so it cannot be concurrently re-dispatched) and is never
// re-assigned automatically: a human decides, by referencing the incident.
func (o *Orchestration) RecordFailure(task SubTask, worker, reason string) string {
	id := "inc-" + itoa(len(o.Incidents)+1)
	o.Incidents = append(o.Incidents, FailureIncident{IncidentID: id, TaskKey: DedupKey(task), Worker: worker, Reason: reason})
	return id
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

// ManualReassign is the human's explicit re-assignment, referencing the
// incident id. Refusals: stopped/budget exhausted, unknown incident, already
// reassigned, or the same worker as the failed one.
func (o *Orchestration) ManualReassign(incidentID, newWorker string) (SubTask, Refusal) {
	if !o.AcceptsNewWork() {
		if o.Stopped {
			return SubTask{}, RefusalStopped
		}
		return SubTask{}, RefusalBudgetExhausted
	}
	idx := -1
	for i := range o.Incidents {
		if o.Incidents[i].IncidentID == incidentID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return SubTask{}, RefusalIncidentNotFound
	}
	inc := &o.Incidents[idx]
	if inc.Reassigned {
		return SubTask{}, RefusalAlreadyReassigned
	}
	if inc.Worker == newWorker {
		return SubTask{}, RefusalSameWorkerReassign
	}
	var task SubTask
	found := false
	for _, t := range o.Assigned {
		if DedupKey(t) == inc.TaskKey {
			task = t
			found = true
			break
		}
	}
	if !found {
		return SubTask{}, RefusalIncidentNotFound
	}
	inc.Reassigned = true
	return task, ""
}
