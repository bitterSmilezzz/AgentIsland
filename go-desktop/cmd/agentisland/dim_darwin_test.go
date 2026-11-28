package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/events"
	"agentisland.local/core/settings"
	"agentisland.local/desktop/internal/engine"
)

func TestSamplerPublishesDimCompletionFromWAL(t *testing.T) {
	home := t.TempDir()
	path := dimDatabasePath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var journalMode string
	if err := db.QueryRow("PRAGMA journal_mode=WAL").Scan(&journalMode); err != nil || journalMode != "wal" {
		t.Fatalf("journal mode %q: %v", journalMode, err)
	}
	for _, statement := range []string{
		"PRAGMA wal_autocheckpoint=0",
		"CREATE TABLE messages (sessionId TEXT NOT NULL, role TEXT NOT NULL, parts TEXT NOT NULL)",
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	old := now.Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	appendMessage := func(at time.Time, parts string) {
		t.Helper()
		if _, err := db.Exec("INSERT INTO messages VALUES ('same-session', 'assistant', ?)", parts); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path+"-wal", at, at); err != nil {
			t.Fatal(err)
		}
	}
	appendMessage(now, "[{\"type\":\"text\",\"text\":\"working\"}]")
	sampler := newProcessSampler("", home)
	for _, profile := range sampler.profiles {
		if profile.ID == "dim" {
			sampler.profiles = []agents.AgentProfile{profile}
			break
		}
	}
	queue := events.NewQueue()
	sampler.bindEventQueue(queue)
	process := processSample{pid: 905, start: 5, name: "DimAgent", path: "/Applications/DimAgent.app/Contents/MacOS/DimAgent"}
	snapshotAt := func(at time.Time) engine.Snapshot {
		t.Helper()
		state := sampler.snapshotSamples([]processSample{process}, at, settings.Default())
		if len(state.Snapshots) != 1 || state.Snapshots[0].ID != "dim" {
			t.Fatalf("unexpected snapshots: %+v", state.Snapshots)
		}
		return state.Snapshots[0]
	}
	if got := snapshotAt(now); got.Level != "working" || got.SessionProbeHealth != nil || queue.Head() != nil {
		t.Fatalf("unsealed WAL message: %+v", got)
	}
	finished := now.Add(4 * time.Second)
	appendMessage(finished, "[{\"type\":\"text\",\"text\":\"done\",\"endTime\":\"now\"}]")
	if got := snapshotAt(finished); got.Level != "completed" || got.WorkStats.TaskCount != 1 {
		t.Fatalf("sealed WAL message: %+v", got)
	}
	if event := queue.Head(); event == nil || event.AgentID != "dim" || event.EventType != "completed" || event.Duration != 4 {
		t.Fatalf("completion event: %+v", event)
	}
	if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(old) {
		t.Fatalf("main database changed during WAL sampling: %v, %v", info, err)
	}
}
