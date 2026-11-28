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
)

func TestSamplerPublishesStatusIndexAttentionAndCompletion(t *testing.T) {
	for _, fixture := range []struct {
		agent, path, ddl, insert, processName, processPath, wantLevel, wantAction string
	}{
		{"workbuddy", filepath.Join(".workbuddy", "workbuddy.db"), "CREATE TABLE sessions (id TEXT, status TEXT, updated_at REAL, deleted_at REAL)", "INSERT INTO sessions VALUES ('task-1', 'awaiting_approval', 1800000000, NULL)", "WorkBuddy", "/Applications/WorkBuddy.app/Contents/MacOS/WorkBuddy", "attention", "等待你批准操作"},
		{"zcode", filepath.Join(".zcode", "v2", "tasks-index.sqlite"), "CREATE TABLE tasks (task_id TEXT, task_status TEXT, updated_at REAL, workspace_key TEXT, deleted INTEGER, archived INTEGER)", "INSERT INTO tasks VALUES ('task-2', 'running', 1800000000, 'workspace', 0, 0)", "ZCode", "/Applications/ZCode.app/Contents/MacOS/ZCode", "completed", ""},
	} {
		t.Run(fixture.agent, func(t *testing.T) {
			home := t.TempDir()
			dbPath := filepath.Join(home, fixture.path)
			if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", dbPath)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.Exec(fixture.ddl); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(fixture.insert); err != nil {
				t.Fatal(err)
			}
			now := time.Date(2027, 1, 15, 8, 0, 0, 0, time.UTC)
			if err := os.Chtimes(dbPath, now, now); err != nil {
				t.Fatal(err)
			}
			if fixture.wantLevel == "completed" {
				now = now.Add(4 * time.Second)
			}
			sampler := newProcessSampler("", home)
			for _, profile := range sampler.profiles {
				if profile.ID == fixture.agent {
					sampler.profiles = []agents.AgentProfile{profile}
					break
				}
			}
			queue := events.NewQueue()
			sampler.bindEventQueue(queue)
			process := processSample{pid: 908, start: 8, name: fixture.processName, path: fixture.processPath}
			if fixture.wantLevel == "completed" {
				sampler.snapshotSamples([]processSample{process}, now.Add(-4*time.Second), settings.Default())
				if _, err := db.Exec("UPDATE tasks SET task_status = 'done'"); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(dbPath, now, now); err != nil {
					t.Fatal(err)
				}
			}
			state := sampler.snapshotSamples([]processSample{process}, now, settings.Default())
			if len(state.Snapshots) != 1 || state.Snapshots[0].ID != fixture.agent {
				t.Fatalf("snapshots: %+v", state.Snapshots)
			}
			got := state.Snapshots[0]
			if got.Level != fixture.wantLevel || got.CurrentAction != fixture.wantAction {
				t.Fatalf("snapshot: %+v", got)
			}
			if event := queue.Head(); event == nil || event.AgentID != fixture.agent || event.EventType != fixture.wantLevel {
				t.Fatalf("event: %+v", event)
			}
		})
	}
}
