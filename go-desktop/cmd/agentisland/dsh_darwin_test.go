package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/events"
	"agentisland.local/core/sessionprobe"
	"agentisland.local/core/settings"
	"agentisland.local/desktop/internal/engine"
)

func TestDSHProjectionDatedAheadIsNotTreatedAsActive(t *testing.T) {
	home := t.TempDir()
	cache := filepath.Join(home, ".dsh", "sessions", "fixture.json")
	if err := os.MkdirAll(filepath.Dir(cache), 0o700); err != nil {
		t.Fatal(err)
	}
	payload := `{"record":{"rows":{"approval":{"val":{}},"title":{"val":"fixture"},"sessionStats":{"val":{"openStep":{"step":1,"turn":1},"steps":1,"lastTurn":1}}}}}`
	if err := os.WriteFile(cache, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	// Written, then the wall clock moved back an hour: the timestamp is ahead.
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(cache, future, future); err != nil {
		t.Fatal(err)
	}
	source := &dshTranscript{path: cache}
	probe, _ := source.sample(time.Now())
	if probe.Signal != nil && probe.Signal.Kind == sessionprobe.SignalActive {
		t.Fatalf("a cache dated ahead of the clock was reported as running: %+v", probe.Signal)
	}
}
func TestSamplerPublishesDSHProjection(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".dsh", "storages", "session_projcache", "sessions", "sess-42.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	active := "{\"record\": {\"rows\": {\"title\": {\"val\": \"修复登录崩溃\"}, \"sessionStats\": {\"val\": {\"openStep\": {\"step\": 2, \"turn\": 3}}}}}}"
	write := func(at time.Time, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	write(now, active)
	if latest, _ := latestDSHFile(home); latest != path {
		t.Fatalf("DSH discovery: %q", latest)
	}
	if probe, _ := (&dshTranscript{path: path}).sample(now); probe.Signal == nil {
		t.Fatalf("direct DSH probe: %+v", probe)
	}
	sampler := newProcessSampler("", home)
	for _, profile := range sampler.profiles {
		if profile.ID == "dsh" {
			sampler.profiles = []agents.AgentProfile{profile}
			break
		}
	}
	queue := events.NewQueue()
	sampler.bindEventQueue(queue)
	process := processSample{pid: 903, start: 3, name: "dsh", path: "/tmp/deepseek-harness/dsh"}
	snapshotAt := func(at time.Time) engine.Snapshot {
		return sampler.snapshotSamples([]processSample{process}, at, settings.Default()).Snapshots[0]
	}
	first := snapshotAt(now)
	if first.Level != "working" || first.CurrentAction != "执行中: 修复登录崩溃 (第 2 步)" {
		t.Fatalf("active DSH snapshot: %+v", first)
	}
	completed := "{\"record\":{\"rows\":{\"sessionStats\":{\"val\":{\"steps\":7,\"lastTurn\":3}}}}}"
	write(now.Add(4*time.Second), completed)
	if got := snapshotAt(now.Add(4 * time.Second)); got.Level != "completed" || got.WorkStats.TaskCount != 1 {
		t.Fatalf("completed DSH snapshot: %+v", got)
	}
	if event := queue.Head(); event == nil || event.EventType != "completed" || event.AgentID != "dsh" {
		t.Fatalf("DSH completion event: %+v", event)
	}
	write(now.Add(-36*time.Minute), active)
	if got := snapshotAt(now); got.Level == "working" || got.CurrentAction != "" {
		t.Fatalf("expired DSH projection reported activity: %+v", got)
	}
}
