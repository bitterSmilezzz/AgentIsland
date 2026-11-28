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

func TestSamplerPublishesAntigravityState(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".gemini", "antigravity", "brain", "sess-1", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	askLine := "{\"step_index\": 7, \"type\": \"ASSISTANT\", \"tool_calls\": [{\"name\": \"ask_question\", \"args\": {\"questions\": \"[{\\\"question\\\": \\\"\u8981\u4e0d\u8981\u7ee7\u7eed\uff1f\\\"}]\"}}]}"
	toolLine := "{\"step_index\": 7, \"type\": \"ASSISTANT\", \"tool_calls\": [{\"name\": \"run_terminal\", \"args\": {\"toolAction\": \"npm test\"}}]}"
	write := func(at time.Time, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	write(now, askLine)
	sampler := newProcessSampler("", home)
	for _, profile := range sampler.profiles {
		if profile.ID == "antigravity" {
			sampler.profiles = []agents.AgentProfile{profile}
			break
		}
	}
	queue := events.NewQueue()
	sampler.bindEventQueue(queue)
	process := processSample{pid: 904, start: 4, name: "Antigravity", path: "/Applications/Antigravity.app/Contents/MacOS/Antigravity"}
	snapshotAt := func(at time.Time) engine.Snapshot {
		return sampler.snapshotSamples([]processSample{process}, at, settings.Default()).Snapshots[0]
	}
	first := snapshotAt(now)
	if first.CurrentAction != "要不要继续？" || first.Level != "attention" {
		t.Fatalf("attention snapshot: %+v", first)
	}
	write(now.Add(4*time.Second), askLine+"\n"+toolLine)
	if got := snapshotAt(now.Add(4 * time.Second)); got.CurrentAction != "npm test" || got.Level != "working" {
		t.Fatalf("tool snapshot: %+v", got)
	}
	write(now, askLine+"\n"+toolLine)
	if got := snapshotAt(now.Add(9 * time.Minute)); got.Level == "working" || got.CurrentAction != "" {
		t.Fatalf("stale transcript reported activity: %+v", got)
	}
}
