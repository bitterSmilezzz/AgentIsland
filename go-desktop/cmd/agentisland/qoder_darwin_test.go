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

func TestSamplerPublishesQoderCompletionFromAnchoredProcess(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".qoder", "projects", "project", "session.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	const prompt = `{"promptId":"first","humanInput":true,"message":{"role":"user"}}`
	const running = `{"message":{"role":"assistant","id":"active","stop_reason":"tool_use","content":[{"type":"tool_use","name":"Read","id":"call","input":{"file_path":"main.go"}}]}}`
	const finished = `{"message":{"role":"assistant","id":"completed","stop_reason":"end_turn"}}`
	write := func(at time.Time, records string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(records+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	write(now, prompt+"\n"+running)
	sampler := newProcessSampler("", home)
	for _, profile := range sampler.profiles {
		if profile.ID == "qoder" {
			sampler.profiles = []agents.AgentProfile{profile}
			break
		}
	}
	queue := events.NewQueue()
	sampler.bindEventQueue(queue)
	fake := processSample{pid: 901, start: 1, name: "qoder", path: "/tmp/qoder"}
	real := processSample{pid: 902, start: 2, name: "qoder", path: "/Applications/Qoder.app/Contents/MacOS/Qoder"}
	observe := func(at time.Time, samples ...processSample) engine.Snapshot {
		t.Helper()
		state := sampler.snapshotSamples(samples, at, settings.Default())
		if len(state.Snapshots) != 1 || state.Snapshots[0].ID != "qoder" {
			t.Fatalf("unexpected snapshots: %+v", state.Snapshots)
		}
		return state.Snapshots[0]
	}
	if got := observe(now, fake); got.Level != "offline" {
		t.Fatalf("unrelated Qoder-named process matched: %+v", got)
	}
	if got := observe(now, fake, real); got.Level != "working" || got.CurrentAction != "读取: main.go" || got.PID == nil || *got.PID != real.pid {
		t.Fatalf("running Qoder: %+v", got)
	}
	end := now.Add(4 * time.Second)
	write(end, prompt+"\n"+running+"\n"+finished)
	if got := observe(end, real); got.Level != "completed" || got.WorkStats.TaskCount != 1 || got.WorkStats.TotalWorkTime != 4 {
		t.Fatalf("Qoder completion after transcript append: %+v", got)
	}
	if event := queue.Head(); event == nil || event.EventType != "completed" || event.AgentID != "qoder" || event.Duration != 4 {
		t.Fatalf("Qoder completion event: %+v", event)
	}
	if probe, _ := sampler.qoder.sample(end.Add(15 * time.Minute)); probe.Signal == nil {
		t.Fatal("completion expired at the inclusive boundary")
	}
	if probe, _ := sampler.qoder.sample(end.Add(15*time.Minute + time.Second)); probe.Signal != nil {
		t.Fatal("unchanged transcript retained an expired completion")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if probe, mod := sampler.qoder.sample(end); probe.Signal != nil || mod != 0 {
		t.Fatal("removed transcript retained its cached status")
	}
	write(end, prompt+"\n"+running)
	if probe, _ := sampler.qoder.sample(end); probe.Signal == nil || probe.Signal.Kind != sessionprobe.SignalActive {
		t.Fatal("transcript replacement did not recover")
	}
}

func TestQoderDatedAheadIsNotReportedAsCompleted(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".qoder", "projects", "project", "session.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	const prompt = `{"promptId":"first","humanInput":true,"message":{"role":"user"}}`
	const finished = `{"message":{"role":"assistant","id":"completed","stop_reason":"end_turn"}}`
	if err := os.WriteFile(path, []byte(prompt+"\n"+finished+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	sampler := newProcessSampler("", home)
	for _, profile := range sampler.profiles {
		if profile.ID == "qoder" {
			sampler.profiles = []agents.AgentProfile{profile}
			break
		}
	}
	process := processSample{pid: 77, start: 3, name: "Qoder", path: "/Applications/Qoder.app/Contents/MacOS/Qoder"}
	snapshot := sampler.snapshotSamples([]processSample{process}, time.Now(), settings.Default()).Snapshots[0]
	if snapshot.Level == "completed" {
		t.Fatalf("a transcript dated ahead of the clock was reported as completed: %+v", snapshot)
	}
}
func TestQoderFallsBackAcrossCandidates(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".qoder", "projects")
	if err := os.MkdirAll(filepath.Join(root, "one"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "two"), 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	newer := filepath.Join(root, "one", "newer.jsonl")
	older := filepath.Join(root, "two", "older.jsonl")
	if err := os.WriteFile(newer, []byte("{\"promptId\":\"old\",\"message\":{\"role\":\"assistant\",\"stop_reason\":\"end_turn\"}}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(newer, now, now); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(older, []byte("{\"promptId\":\"pending\",\"message\":{\"role\":\"assistant\",\"content\":[{\"type\":\"tool_use\",\"id\":\"ask\",\"name\":\"AskUserQuestion\"}]}}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(older, now.Add(-time.Minute), now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	paths := qoderPaths(home)
	if len(paths) != 2 || paths[0] != newer {
		t.Fatalf("candidate order: %v", paths)
	}
	source := qoderTranscript{paths: paths}
	probe, mod := source.sample(now.Add(16 * time.Minute))
	if probe.Signal == nil || probe.Signal.Kind != sessionprobe.SignalAttention || mod != now.Add(-time.Minute).UnixMilli() {
		t.Fatalf("fallback probe: %+v mod=%d", probe, mod)
	}

	// Both probes are fresh. The older path now has the newest write, even
	// though the discovery order has not been refreshed.
	updated := now.Add(time.Minute)
	if err := os.Chtimes(older, updated, updated); err != nil {
		t.Fatal(err)
	}
	probe, mod = source.sample(updated)
	if probe.Signal == nil || probe.Signal.Kind != sessionprobe.SignalAttention || mod != updated.UnixMilli() {
		t.Fatalf("candidate order did not follow the new write: %+v mod=%d", probe, mod)
	}

	if err := os.WriteFile(older, []byte{0xff}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(older, updated, updated); err != nil {
		t.Fatal(err)
	}
	probe, mod = source.sample(updated)
	if probe.Signal == nil || probe.Signal.Kind != sessionprobe.SignalCompleted || mod != now.UnixMilli() {
		t.Fatalf("unreadable candidate blocked valid completion: %+v mod=%d", probe, mod)
	}
}

func TestQoderUnreadableTranscriptExposesHealth(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".qoder", "projects", "project")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "bad.jsonl")
	if err := os.WriteFile(path, []byte{0xff}, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, now, now); err != nil {
		t.Fatal(err)
	}
	probe, mod := (&qoderTranscript{paths: []string{path}}).sample(now)
	if probe.Signal != nil || mod != 0 || probe.Health == nil || probe.Health.Path != path || probe.Health.Failure != "会话文件无法读取" {
		t.Fatalf("unreadable transcript health: %+v mod=%d", probe, mod)
	}
}

func TestSamplerExposesQoderHealthWithoutActivity(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".qoder", "projects", "project")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "bad.jsonl")
	if err := os.WriteFile(path, []byte{0xff}, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	if err := os.Chtimes(path, now, now); err != nil {
		t.Fatal(err)
	}
	sampler := newProcessSampler("", home)
	for _, profile := range sampler.profiles {
		if profile.ID == "qoder" {
			sampler.profiles = []agents.AgentProfile{profile}
			break
		}
	}
	sampler.qoder = qoderTranscript{paths: qoderPaths(home)}
	real := processSample{pid: 902, start: 2, name: "qoder", path: "/Applications/Qoder.app/Contents/MacOS/Qoder"}
	state := sampler.snapshotSamples([]processSample{real}, now, settings.Default())
	if len(state.Snapshots) != 1 || state.Snapshots[0].ID != "qoder" {
		t.Fatalf("snapshots: %+v", state.Snapshots)
	}
	snapshot := state.Snapshots[0]
	health, ok := snapshot.SessionProbeHealth.(map[string]any)
	if !ok || health["failure"] != "会话文件无法读取" || health["path"] != path {
		t.Fatalf("probe health: %#v", snapshot.SessionProbeHealth)
	}
	if snapshot.Level == "working" || snapshot.LastActivityText != "—" {
		t.Fatalf("unreadable source was reported as activity: %+v", snapshot)
	}
}

func TestQoderHealthExpiresAtFiveMinutes(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	health := &sessionprobe.ProbeHealth{ObservedAt: now.Add(-5 * time.Minute).UnixMilli()}
	if !qoderHealthActive(now, health) {
		t.Fatal("health at the inclusive boundary should remain visible")
	}
	health.ObservedAt = now.Add(-5*time.Minute - time.Millisecond).UnixMilli()
	if qoderHealthActive(now, health) || qoderHealthActive(now, nil) {
		t.Fatal("expired or missing health was reported")
	}
}
