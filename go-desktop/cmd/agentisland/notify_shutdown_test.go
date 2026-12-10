package main

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/events"
	"agentisland.local/desktop/internal/uiassets"
)

func TestDesktopOptionsCloseTheLedgerOnExit(t *testing.T) {
	api := &uiassets.API{}
	// Match main: Wails receives its options before the queue is initialized.
	options := desktopApplicationOptions(api)
	if options.OnShutdown == nil {
		t.Fatal("desktop options did not register a shutdown hook")
	}
	queue := events.NewQueue()
	api.TaskEvents = queue
	path := filepath.Join(t.TempDir(), "notify-ledger.json")
	if err := queue.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { queue.ClosePersistence(time.Second) })
	if err := queue.Push(events.Event{ID: "before-exit", AgentID: "codex", EventType: "completed"}); err != nil {
		t.Fatal(err)
	}
	generation := queue.PersistenceStatus().Generation

	options.OnShutdown()

	if err := queue.Push(events.Event{ID: "after-exit", AgentID: "codex", EventType: "completed"}); err != nil {
		t.Fatal(err)
	}
	status := queue.PersistenceStatus()
	if status.Generation != generation {
		t.Fatalf("the shutdown hook left the production queue accepting ledger snapshots: generation %d, want %d", status.Generation, generation)
	}
	if status.Pending || status.SavedGeneration != generation {
		t.Fatalf("the pre-shutdown snapshot did not finish saving: %+v", status)
	}

	reopened := events.NewQueue()
	if err := reopened.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.ClosePersistence(time.Second) })
	event, pending, _ := reopened.Snapshot()
	if event == nil || event.ID != "before-exit" || event.EventType != "completed" || pending != 0 {
		t.Fatalf("reopened ledger must contain only the event received before shutdown: event=%+v pending=%d", event, pending)
	}
}

func TestDesktopOptionsShutdownReportsLedgerPublishFailure(t *testing.T) {
	api := &uiassets.API{}
	options := desktopApplicationOptions(api)
	if options.OnShutdown == nil {
		t.Fatal("desktop options did not register a shutdown hook")
	}
	queue := events.NewQueue()
	api.TaskEvents = queue
	path := filepath.Join(t.TempDir(), "notify-ledger.json")
	if err := queue.EnablePersistence(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { queue.ClosePersistence(time.Second) })

	// Occupy the destination after enabling persistence so the worker fails
	// at publication rather than rejecting the ledger during startup.
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := queue.Push(events.Event{ID: "before-exit", AgentID: "codex", EventType: "completed"}); err != nil {
		t.Fatal(err)
	}

	var shutdownLog bytes.Buffer
	previousOutput := log.Writer()
	log.SetOutput(&shutdownLog)
	t.Cleanup(func() { log.SetOutput(previousOutput) })
	options.OnShutdown()

	status := queue.PersistenceStatus()
	if status.Generation != 1 || status.AttemptedGeneration != 1 || status.SavedGeneration != 0 || status.Pending || status.Failures != 1 || status.Blocked {
		t.Fatalf("shutdown did not finish the failed publication: %+v", status)
	}
	if !strings.Contains(shutdownLog.String(), "notification ledger did not finish saving before shutdown") {
		t.Fatal("shutdown returned without reporting the ledger publication failure")
	}
}

func TestDesktopOptionsShutdownWithoutPersistence(t *testing.T) {
	for _, test := range []struct {
		name  string
		queue *events.Queue
	}{
		{name: "no queue"},
		{name: "memory only", queue: events.NewQueue()},
	} {
		t.Run(test.name, func(t *testing.T) {
			api := &uiassets.API{TaskEvents: test.queue}
			desktopApplicationOptions(api).OnShutdown()
		})
	}
}
