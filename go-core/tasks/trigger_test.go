package tasks

import (
	"fmt"
	"strings"
	"testing"
)

func TestATriggerFiresOncePerEvent(t *testing.T) {
	dedup := NewTriggerDedup()
	first := FireTrigger(dedup, "task-1", TriggerWebhook, "evt-1", true)
	if first == nil || first.Outcome != TriggerFired {
		t.Fatalf("first delivery: %#v", first)
	}
	second := FireTrigger(dedup, "task-1", TriggerWebhook, "evt-1", true)
	if second == nil || second.Outcome != TriggerDuplicate {
		t.Fatalf("repeat delivery must not fire again: %#v", second)
	}
}

func TestIdenticalContentFromTwoSourcesIsTwoEvents(t *testing.T) {
	// The key contains the source, because the id spaces of two upstreams are
	// disjoint even when the ids happen to be spelled the same.
	dedup := NewTriggerDedup()
	repo := FireTrigger(dedup, "task-1", TriggerRepository, "42", true)
	hook := FireTrigger(dedup, "task-1", TriggerWebhook, "42", true)
	if repo == nil || repo.Outcome != TriggerFired {
		t.Fatalf("repository event: %#v", repo)
	}
	if hook == nil || hook.Outcome != TriggerFired {
		t.Fatalf("a webhook id that collides with a repository id must still fire: %#v", hook)
	}
}

func TestTheSameEventTargetingTwoTasksFiresBoth(t *testing.T) {
	// The task id is part of the key: one event wired to two tasks has to run
	// both, so deduplication must not collapse them into one.
	dedup := NewTriggerDedup()
	first := FireTrigger(dedup, "task-1", TriggerWebhook, "evt-1", true)
	second := FireTrigger(dedup, "task-2", TriggerWebhook, "evt-1", true)
	if first == nil || first.Outcome != TriggerFired {
		t.Fatalf("first task: %#v", first)
	}
	if second == nil || second.Outcome != TriggerFired {
		t.Fatalf("the second task was swallowed by the first task's key: %#v", second)
	}
	key1, _ := TriggerKey("task-1", TriggerWebhook, "evt-1")
	key2, _ := TriggerKey("task-2", TriggerWebhook, "evt-1")
	if key1 == key2 {
		t.Fatalf("two tasks produced the same dedup key: %q", key1)
	}
}

func TestAnIneligibleEventDoesNotConsumeTheTriggerSlot(t *testing.T) {
	// An event misdelivered while the task is paused must still be able to fire
	// once the task resumes.
	dedup := NewTriggerDedup()
	if report := FireTrigger(dedup, "task-1", TriggerWebhook, "evt-1", false); report != nil {
		t.Fatalf("an ineligible event reported: %#v", report)
	}
	if dedup.Len() != 0 {
		t.Fatalf("an ineligible event occupied a dedup slot: %d", dedup.Len())
	}
	key, _ := TriggerKey("task-1", TriggerWebhook, "evt-1")
	if dedup.Contains(key) {
		t.Fatal("an ineligible event was remembered")
	}
	later := FireTrigger(dedup, "task-1", TriggerWebhook, "evt-1", true)
	if later == nil || later.Outcome != TriggerFired {
		t.Fatalf("the same event after resuming: %#v", later)
	}
}

func TestAnUnusableAnchorIsRefused(t *testing.T) {
	cases := []struct {
		name       string
		taskID     string
		upstreamID string
	}{
		{"empty upstream id", "task-1", ""},
		{"overlong upstream id", "task-1", strings.Repeat("x", maxUpstreamIDLength+1)},
		{"nul in upstream id", "task-1", "evt\x001"},
		{"newline in upstream id", "task-1", "evt\n1"},
		{"empty task id", "", "ok"},
		{"overlong task id", strings.Repeat("t", maxTaskIDLength+1), "ok"},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			if key, ok := TriggerKey(item.taskID, TriggerWebhook, item.upstreamID); ok {
				t.Fatalf("refused to refuse: %q", key)
			}
			if report := FireTrigger(NewTriggerDedup(), item.taskID, TriggerWebhook, item.upstreamID, true); report != nil {
				t.Fatalf("an unusable key still fired: %#v", report)
			}
		})
	}
	// A tool call named "delete_everything" is unusual but not a control
	// character, so it must be accepted: the upstream decides its own id format.
	if _, ok := TriggerKey("task-1", TriggerWebhook, "evt-1/app.v2:build#7 delete_everything"); !ok {
		t.Fatal("a visible-character id was refused")
	}
	if key, ok := TriggerKey("task-1", TriggerWebhook, "ok"); !ok || key != "task-1|webhook:ok" {
		t.Fatalf("key shape: %q %v", key, ok)
	}
}

func TestTheTableEvictsTheOldestAndReportsHowMany(t *testing.T) {
	dedup := NewTriggerDedupWithLimit(2)
	first := FireTrigger(dedup, "task-1", TriggerWebhook, "a", true)
	if first == nil || first.Evicted != 0 {
		t.Fatalf("first entry evicted something: %#v", first)
	}
	FireTrigger(dedup, "task-1", TriggerWebhook, "b", true)
	third := FireTrigger(dedup, "task-1", TriggerWebhook, "c", true)
	if third == nil || third.Evicted != 1 {
		t.Fatalf("the eviction was not reported: %#v", third)
	}
	if dedup.Len() != 2 {
		t.Fatalf("table grew past its limit: %d", dedup.Len())
	}
	// The oldest key is gone, so it counts as new again. That is the visible
	// cost of a bounded table, and the reason the count is reported.
	again := FireTrigger(dedup, "task-1", TriggerWebhook, "a", true)
	if again == nil || again.Outcome != TriggerFired {
		t.Fatalf("an evicted key must be treated as new: %#v", again)
	}
}

func TestTheProductionLimitIsBounded(t *testing.T) {
	dedup := NewTriggerDedup()
	for index := 0; index < MaxTriggerKeys+10; index++ {
		FireTrigger(dedup, "task-1", TriggerWebhook, fmt.Sprintf("evt-%d", index), true)
	}
	if dedup.Len() > MaxTriggerKeys {
		t.Fatalf("the table grew past its production limit: %d", dedup.Len())
	}
}

func TestASmallerLimitIsRaisedToOne(t *testing.T) {
	// A zero-capacity table would forget every key it was just given: that reads
	// as "deduplication is on" while deduplicating nothing.
	for _, limit := range []int{0, -3} {
		dedup := NewTriggerDedupWithLimit(limit)
		FireTrigger(dedup, "task-1", TriggerWebhook, "evt-1", true)
		if dedup.Len() != 1 {
			t.Fatalf("limit %d left %d keys", limit, dedup.Len())
		}
		repeat := FireTrigger(dedup, "task-1", TriggerWebhook, "evt-1", true)
		if repeat == nil || repeat.Outcome != TriggerDuplicate {
			t.Fatalf("limit %d: the repeat was not recognised: %#v", limit, repeat)
		}
	}
}

func TestACancelledTaskIsNotRevivedByALaterEvent(t *testing.T) {
	// The state semantics are the caller's; this layer only refuses to fire.
	dedup := NewTriggerDedup()
	if report := FireTrigger(dedup, "task-1", TriggerWebhook, "evt-1", false); report != nil {
		t.Fatalf("a cancelled task fired: %#v", report)
	}
	if report := FireTrigger(dedup, "task-1", TriggerWebhook, "evt-2", false); report != nil {
		t.Fatalf("a cancelled task fired on a second event: %#v", report)
	}
	if dedup.Len() != 0 {
		t.Fatalf("a cancelled task's events occupied the table: %d", dedup.Len())
	}
}

func TestTriggerOutcomesHaveDistinctNames(t *testing.T) {
	names := map[TriggerOutcome]bool{
		TriggerFired:       true,
		TriggerDuplicate:   true,
		TriggerNotEligible: true,
	}
	if len(names) != 3 {
		t.Fatal("two outcomes share a value")
	}
	sources := map[TriggerSource]bool{
		TriggerRepository:   true,
		TriggerFileSystem:   true,
		TriggerWebhook:      true,
		TriggerNotification: true,
	}
	if len(sources) != 4 {
		t.Fatal("two sources share a value")
	}
	if TriggerFired != "fired" || TriggerDuplicate != "duplicate" || TriggerNotEligible != "not_eligible" {
		t.Fatalf("outcome names drifted: %q %q %q", TriggerFired, TriggerDuplicate, TriggerNotEligible)
	}
}
