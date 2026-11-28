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

func TestSamplerPublishesMiniMaxRuntimeStates(t *testing.T) {
	home := t.TempDir()
	path := miniMaxDatabasePath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, query := range []string{
		"CREATE TABLE local_runtime_sessions(session_id TEXT, status TEXT, updated_at_ms INTEGER, archived INTEGER)",
		"CREATE TABLE local_runtime_token_usage(session_id TEXT, ts INTEGER)",
		"INSERT INTO local_runtime_sessions VALUES ('live', 'idle', 1000000, 0)",
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	edit := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	now := time.UnixMilli(1_000_001)
	sampler := newProcessSampler("", home)
	for _, profile := range sampler.profiles {
		if profile.ID == "minimaxcode" {
			sampler.profiles = []agents.AgentProfile{profile}
			break
		}
	}
	queue := events.NewQueue()
	sampler.bindEventQueue(queue)
	process := processSample{pid: 907, start: 7, name: "MiniMax Code", path: "/Applications/MiniMax Code.app/Contents/MacOS/MiniMax Code"}
	snapshotAt := func(at time.Time) engine.Snapshot {
		t.Helper()
		state := sampler.snapshotSamples([]processSample{process}, at, settings.Default())
		if len(state.Snapshots) != 1 || state.Snapshots[0].ID != "minimaxcode" {
			t.Fatalf("unexpected snapshots: %+v", state.Snapshots)
		}
		return state.Snapshots[0]
	}
	if got := snapshotAt(now); got.Level == "completed" {
		t.Fatalf("unused idle was treated as a completion: %+v", got)
	}
	edit("UPDATE local_runtime_sessions SET status='started'")
	if got := snapshotAt(now); got.Level != "working" {
		t.Fatalf("started session: %+v", got)
	}
	finish := time.UnixMilli(1_004_001)
	edit("UPDATE local_runtime_sessions SET status='idle', updated_at_ms=1004001")
	edit("INSERT INTO local_runtime_token_usage VALUES ('live', 1000000)")
	if got := snapshotAt(finish); got.Level != "completed" || got.WorkStats.TaskCount != 1 {
		t.Fatalf("finished session: %+v", got)
	}
	if event := queue.Head(); event == nil || event.AgentID != "minimaxcode" || event.EventType != "completed" || event.Duration != 4 {
		t.Fatalf("completion event: %+v", event)
	}
	edit("UPDATE local_runtime_sessions SET archived=1")
	if got := snapshotAt(finish); got.Level == "completed" {
		t.Fatalf("archived session was completed: %+v", got)
	}
}
