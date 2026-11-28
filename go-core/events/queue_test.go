package events

import (
	"strconv"
	"sync"
	"testing"
)

func TestQueuePromotesAndBounds(t *testing.T) {
	q := NewQueue()
	for index := 0; index < 70; index++ {
		if err := q.Push(Event{ID: string(rune('a' + index))}); err != nil {
			t.Fatal(err)
		}
	}
	if q.Head() == nil || q.PendingCount() != 63 {
		t.Fatalf("bounded: %+v %d", q.Head(), q.PendingCount())
	}
	if _, ok := q.Find("a"); ok {
		t.Fatal("evicted identity still found")
	}
	q.Ack()
	if q.Head() == nil || q.Head().ID == "g" || q.PendingCount() != 62 {
		t.Fatalf("ack: %+v", q.Head())
	}
}

func TestQueueRejectsDuplicateIdentity(t *testing.T) {
	q := NewQueue()
	if err := q.Push(Event{ID: "same", EventType: "attention"}); err != nil {
		t.Fatal(err)
	}
	if err := q.Push(Event{ID: "same", EventType: "completed"}); err != nil {
		t.Fatal(err)
	}
	if q.Head().EventType != "attention" || q.PendingCount() != 0 {
		t.Fatalf("duplicate: %+v", q.Head())
	}
}

func TestQueueConcurrentReadersAndWriters(t *testing.T) {
	q := NewQueue()
	var group sync.WaitGroup
	for worker := 0; worker < 4; worker++ {
		group.Add(1)
		go func(worker int) {
			defer group.Done()
			for index := 0; index < 100; index++ {
				_ = q.Push(Event{ID: string(rune('a' + worker*20 + index%20))})
				_ = q.Head()
				_, _ = q.Find("a")
				_ = q.PendingCount()
				_ = q.Recent()
			}
		}(worker)
	}
	group.Wait()
}

func TestQueueSnapshotKeepsAnIndependentHead(t *testing.T) {
	q := NewQueue()
	question := "continue?"
	if err := q.Push(Event{ID: "ask", Message: &question}); err != nil {
		t.Fatal(err)
	}
	if err := q.Push(Event{ID: "done"}); err != nil {
		t.Fatal(err)
	}
	question = "changed outside the queue"
	head, pending, _ := q.Snapshot()
	if head == nil || head.ID != "ask" || *head.Message != "continue?" || pending != 1 {
		t.Fatalf("snapshot = %+v, %d", head, pending)
	}
	*head.Message = "changed through snapshot"
	if found, ok := q.Find("ask"); !ok || *found.Message != "continue?" {
		t.Fatalf("lookup = %+v, %v", found, ok)
	}
	recent := q.Recent()
	if len(recent) != 2 || recent[0].ID != "ask" || recent[1].ID != "done" {
		t.Fatalf("recent events out of order: %+v", recent)
	}
	*recent[0].Message = "changed through recent events"
	if found, ok := q.Find("ask"); !ok || *found.Message != "continue?" {
		t.Fatalf("recent events changed the queue: %+v, %v", found, ok)
	}
	q.Ack()
	if head, pending, _ := q.Snapshot(); head == nil || head.ID != "done" || pending != 0 {
		t.Fatalf("snapshot after ack = %+v, %d", head, pending)
	}
}

func TestQueueCountsDuplicatesConflictsAndEvictions(t *testing.T) {
	queue := NewQueue()
	message := "first"
	if err := queue.Push(Event{ID: "same", AgentID: "codex", EventType: "attention", Message: &message}); err != nil {
		t.Fatal(err)
	}
	if err := queue.Push(Event{ID: "same", AgentID: "codex", EventType: "attention", Message: &message}); err != nil {
		t.Fatal(err)
	}
	changed := "changed"
	if err := queue.Push(Event{ID: "same", AgentID: "codex", EventType: "attention", Message: &changed}); err != nil {
		t.Fatal(err)
	}
	if stats := queue.Stats(); stats.Duplicates != 2 || stats.Conflicts != 1 || stats.Evicted != 0 {
		t.Fatalf("duplicate counters: %+v", stats)
	}

	fresh := NewQueue()
	for index := 0; index < 70; index++ {
		if err := fresh.Push(Event{ID: "event-" + strconv.Itoa(index), AgentID: "codex", EventType: "completed"}); err != nil {
			t.Fatal(err)
		}
	}
	if stats := fresh.Stats(); stats.Evicted != 6 || stats.Duplicates != 0 || stats.Conflicts != 0 {
		t.Fatalf("eviction counters: %+v", stats)
	}
}
