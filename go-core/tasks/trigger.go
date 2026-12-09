package tasks

import "strings"

// A trigger is the other half of TASK-08 ("scheduled and triggered"): besides a
// clock, an incoming event may start one run. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/task_trigger.rs, pure
// judgement: no IO, no process, no executor.
//
// The three questions this layer answers are all about identity, not timing:
//
//  1. Deduplication. The same event delivered twice — at-least-once redelivery,
//     a network retry, an upstream that sends the same event again — must fire
//     one run. Two events that happen to carry identical content are two events.
//  2. Where the identity comes from. The dedup key is built from the stable id
//     the upstream gave us, never from a content hash: identical content is not
//     identity.
//  3. Bounded. The table cannot grow forever. When it fills, the oldest key is
//     evicted and the count is reported back, because "deduplication always
//     works" is otherwise a claim nobody can check.

// MaxTriggerKeys is the production capacity of the dedup table.
const MaxTriggerKeys = 1024

const (
	maxUpstreamIDLength = 256
	maxTaskIDLength     = 128
)

// TriggerOutcome is what happened to one delivery.
type TriggerOutcome string

const (
	// TriggerFired means a new event started one run.
	TriggerFired TriggerOutcome = "fired"
	// TriggerDuplicate means this event was already seen for this task.
	TriggerDuplicate TriggerOutcome = "duplicate"
	// TriggerNotEligible means the task is cancelled or paused, so the event
	// starts nothing. It is a distinct value because the caller must not treat
	// it as a duplicate: nothing was recorded, and a later delivery may fire.
	TriggerNotEligible TriggerOutcome = "not_eligible"
)

// TriggerSource is where the event came from. The id spaces of different
// sources are disjoint: without the source in the key, an event id from source
// A that happens to equal an id from source B would be read as a duplicate.
type TriggerSource string

const (
	TriggerRepository   TriggerSource = "repository"
	TriggerFileSystem   TriggerSource = "file_system"
	TriggerWebhook      TriggerSource = "webhook"
	TriggerNotification TriggerSource = "notification"
)

// TriggerKey builds the dedup key: (task, source, upstream id).
//
// The task id belongs in the key because deduplication answers "has this
// delivery been handled for THIS task". One webhook event may be wired to
// several tasks; each of them has to run, so without the task id the second
// task would be read as a duplicate and never run.
//
// The upstream id accepts any visible characters — upstream formats differ
// wildly — but never emptiness: an empty id cannot distinguish "no id given"
// from "every event without an id is the same event".
func TriggerKey(taskID string, source TriggerSource, upstreamID string) (key string, ok bool) {
	if upstreamID == "" || len(upstreamID) > maxUpstreamIDLength {
		return "", false
	}
	if strings.ContainsFunc(upstreamID, isControl) {
		return "", false
	}
	if taskID == "" || len(taskID) > maxTaskIDLength {
		return "", false
	}
	return taskID + "|" + string(source) + ":" + upstreamID, true
}

// isControl reports whether r is a C0 or C1 control character. Deliberately not
// unicode.IsControl alone: it also covers the format characters, and refusing
// those would reject upstream ids that are perfectly valid while still letting
// nothing dangerous through, since the key never leaves memory.
func isControl(r rune) bool {
	return r == 0x7f || (r >= 0x00 && r <= 0x1f) || (r >= 0x80 && r <= 0x9f)
}

// TriggerReport is the result of one delivery.
type TriggerReport struct {
	TaskID  string
	Outcome TriggerOutcome
	// Evicted is how many old keys the table dropped to make room. Zero means
	// nothing was dropped. It is reported rather than hidden because the
	// eviction is exactly the moment deduplication stops being complete.
	Evicted uint32
}

// TriggerDedup remembers the (task, source, upstream id) keys already handled.
type TriggerDedup struct {
	seen  []string
	limit int
}

// NewTriggerDedup returns the production table.
func NewTriggerDedup() *TriggerDedup {
	return newTriggerDedup(MaxTriggerKeys)
}

// NewTriggerDedupWithLimit is for callers that need a smaller table. A limit
// below 1 is raised to 1: a zero-capacity table would forget every key it was
// just told, which reads as "deduplication happens" while doing nothing.
func NewTriggerDedupWithLimit(limit int) *TriggerDedup {
	if limit < 1 {
		limit = 1
	}
	return newTriggerDedup(limit)
}

func newTriggerDedup(limit int) *TriggerDedup {
	return &TriggerDedup{limit: limit}
}

// Len is how many keys the table holds.
func (d *TriggerDedup) Len() int { return len(d.seen) }

// Contains reports whether the key is already remembered.
func (d *TriggerDedup) Contains(key string) bool {
	for _, item := range d.seen {
		if item == key {
			return true
		}
	}
	return false
}

// remember records a key and reports whether it was the first sighting, plus
// how many keys were evicted to make room. When the table is full the oldest
// key goes first, and the count is returned to the caller: the moment
// deduplication stops covering everything has to be observable.
func (d *TriggerDedup) remember(key string) (first bool, evicted uint32) {
	if d.Contains(key) {
		return false, 0
	}
	for len(d.seen) >= d.limit {
		d.seen = d.seen[1:]
		evicted++
	}
	d.seen = append(d.seen, key)
	return true, evicted
}

// FireTrigger handles one delivery.
//
// eligible is the caller's judgement about the task's state (a cancelled or
// paused task does not fire). This layer deliberately does not judge state: it
// deduplicates and reports, while the state semantics live with the task
// store. Two places deciding state separately would drift apart.
//
// It returns nil when nothing could be decided: an unusable key, or a task that
// is not eligible. A not-eligible event does NOT consume a dedup slot — once the
// task is resumed, the same event must still be able to fire. Otherwise one
// misdelivery would permanently eat that event's chance to trigger.
func FireTrigger(dedup *TriggerDedup, taskID string, source TriggerSource, upstreamID string, eligible bool) *TriggerReport {
	key, ok := TriggerKey(taskID, source, upstreamID)
	if !ok {
		return nil
	}
	if !eligible {
		return nil
	}
	first, evicted := dedup.remember(key)
	outcome := TriggerDuplicate
	if first {
		outcome = TriggerFired
	}
	return &TriggerReport{TaskID: taskID, Outcome: outcome, Evicted: evicted}
}
