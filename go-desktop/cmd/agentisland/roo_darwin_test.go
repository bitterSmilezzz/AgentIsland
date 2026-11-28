package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/events"
	"agentisland.local/core/settings"
	"agentisland.local/desktop/internal/engine"
)

func TestSamplerPublishesRooCodeTaskState(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "Library", "Application Support", "Code", "User", "globalStorage", "rooveterinaryinc.roo-cline", "tasks", "task-1")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "ui_messages.json")
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	body := "[{\"type\":\"ask\",\"ask\":\"followup\",\"text\":\"要继续吗？\"}]"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, now, now); err != nil {
		t.Fatal(err)
	}
	if latest, _ := latestRooMessages(home); latest != path {
		t.Fatalf("Roo discovery: %q", latest)
	}
	sampler := newProcessSampler("", home)
	for _, profile := range sampler.profiles {
		if profile.ID == "roo-code" {
			sampler.profiles = []agents.AgentProfile{profile}
			break
		}
	}
	queue := events.NewQueue()
	sampler.bindEventQueue(queue)
	state := sampler.snapshotSamples(nil, now, settings.Default())
	if len(state.Snapshots) != 1 || state.Snapshots[0].ID != "roo-code" {
		t.Fatalf("snapshots: %+v", state.Snapshots)
	}
	snapshot := state.Snapshots[0]
	if snapshot.Level != "attention" || snapshot.CurrentAction != "要继续吗？" {
		t.Fatalf("Roo snapshot: %+v", snapshot)
	}
	if snapshot.ProcessRunning {
		t.Fatal("Roo Code should not report a process")
	}
	if event := queue.Head(); event == nil || event.AgentID != "roo-code" || event.EventType != "attention" {
		t.Fatalf("Roo event: %+v", event)
	}
	_ = engine.Snapshot{}
}
