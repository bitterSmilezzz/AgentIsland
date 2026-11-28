package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/events"
	"agentisland.local/core/settings"
	"agentisland.local/desktop/internal/engine"
)

func TestSamplerPublishesOpenCodeFamilyCompletionFromWAL(t *testing.T) {
	for _, fixture := range []struct {
		agent, messageTable, sessionTable string
	}{
		{"opencode", "session_message", "session_v2"},
		{"mimocode", "message", "session"},
	} {
		t.Run(fixture.agent, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, ".local", "share", fixture.agent, fixture.agent+".db")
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
			execute := func(query string, args ...any) {
				t.Helper()
				if _, err := db.Exec(query, args...); err != nil {
					t.Fatal(err)
				}
			}
			execute("PRAGMA wal_autocheckpoint=0")
			execute("CREATE TABLE " + fixture.sessionTable + " (id TEXT, time_updated INTEGER)")
			execute("CREATE TABLE " + fixture.messageTable + " (id TEXT, session_id TEXT, data TEXT)")
			execute("INSERT INTO " + fixture.sessionTable + " VALUES ('session-1', 1)")

			now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
			old := now.Add(-25 * time.Hour)
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatal(err)
			}
			stampWAL := func(at time.Time) {
				t.Helper()
				if err := os.Chtimes(path+"-wal", at, at); err != nil {
					t.Fatal(err)
				}
			}
			execute("INSERT INTO "+fixture.messageTable+" VALUES ('reply-1', 'session-1', ?)",
				fmt.Sprintf(`{"role":"assistant","time":{"created":%d}}`, now.UnixMilli()))
			stampWAL(now)
			sampler := newProcessSampler("", home)
			for _, profile := range sampler.profiles {
				if profile.ID == fixture.agent {
					sampler.profiles = []agents.AgentProfile{profile}
					break
				}
			}
			queue := events.NewQueue()
			sampler.bindEventQueue(queue)
			process := processSample{pid: 906, start: 6, name: fixture.agent, path: filepath.Join(home, fixture.agent)}
			snapshotAt := func(at time.Time) engine.Snapshot {
				t.Helper()
				state := sampler.snapshotSamples([]processSample{process}, at, settings.Default())
				if len(state.Snapshots) != 1 || state.Snapshots[0].ID != fixture.agent {
					t.Fatalf("unexpected snapshots: %+v", state.Snapshots)
				}
				return state.Snapshots[0]
			}
			if got := snapshotAt(now); got.Level != "working" || got.CurrentAction != "正在生成回复" || got.SessionProbeHealth != nil || queue.Head() != nil {
				t.Fatalf("active reply: %+v", got)
			}
			finished := now.Add(4 * time.Second)
			execute("UPDATE "+fixture.messageTable+" SET data = ? WHERE id = 'reply-1'",
				fmt.Sprintf(`{"role":"assistant","time":{"created":%d,"completed":%d}}`, now.UnixMilli(), finished.UnixMilli()))
			stampWAL(finished)
			if got := snapshotAt(finished); got.Level != "completed" || got.WorkStats.TaskCount != 1 {
				t.Fatalf("finished reply: %+v", got)
			}
			if event := queue.Head(); event == nil || event.AgentID != fixture.agent || event.EventType != "completed" || event.Duration != 4 {
				t.Fatalf("completion event: %+v", event)
			}
			if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(old) {
				t.Fatalf("main database changed during WAL sampling: %v, %v", info, err)
			}
		})
	}
}
