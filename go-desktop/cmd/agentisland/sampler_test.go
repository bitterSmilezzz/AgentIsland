//go:build darwin

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/events"
	"agentisland.local/core/sessionprobe"
	"agentisland.local/core/settings"
	"agentisland.local/desktop/internal/engine"
)

func TestProcessSamplerReadsProcesses(t *testing.T) {
	sampler := newProcessSampler("", "")
	samples, _ := readProcessSamples()
	if len(samples) == 0 {
		t.Skip("no processes readable")
	}
	for _, sample := range samples {
		if sample.pid <= 0 || sample.name == "" {
			t.Fatalf("sample: %+v", sample)
		}
	}
	state := sampler.snapshotState(settings.Default())
	if len(state.Snapshots) != len(agents.BuiltinProfiles()) {
		t.Fatalf("snapshot count: %d", len(state.Snapshots))
	}
	offline := 0
	for _, snapshot := range state.Snapshots {
		if snapshot.PID == nil {
			offline++
		}
	}
	if offline == 0 {
		t.Fatal("expected at least one offline profile")
	}
	installedEvidence := 0
	for _, snapshot := range state.Snapshots {
		if snapshot.PID == nil && snapshot.Installed != nil {
			installedEvidence++
		}
	}
	if installedEvidence == 0 {
		t.Fatal("expected installed evidence for offline profiles")
	}
	for _, snapshot := range state.Snapshots {
		if snapshot.PID == nil {
			continue
		}
		if snapshot.CPUPercent < 0 || snapshot.MemoryText == "" {
			t.Fatalf("snapshot: %+v", snapshot)
		}
	}
}

func TestSamplerDoesNotForwardAQueueDuplicate(t *testing.T) {
	queue := events.NewQueue()
	sampler := &processSampler{taskActivity: taskActivity{spans: map[string]workSpan{}}}
	forwarded := map[string]int{}
	sampler.notifyOutbound = func(event events.Event) { forwarded[event.ID]++ }
	sampler.bindEventQueue(queue)
	snapshot := engine.Snapshot{ID: "codex", Name: "Codex"}
	observe := func(fingerprint string) {
		signal := sessionprobe.Signal{Kind: sessionprobe.SignalAttention, Fingerprint: fingerprint}
		sampler.taskActivity.observe(&snapshot, processSample{}, sessionprobe.Probe{Signal: &signal}, false, time.Now(), 5)
	}

	const first = "first-notification"
	observe(first)
	// Fill the narrower sampling history without expiring the queue's identity.
	for i := 0; i < completionHistoryLimit; i++ {
		observe(fmt.Sprintf("intervening-%d", i))
	}
	observe(first)
	if got := queue.Stats().Duplicates; got != 1 {
		t.Fatalf("the event must be recognized as a repeat by the queue: %d", got)
	}
	if got := forwarded[eventIdentity("codex", "attention", first)]; got != 1 {
		t.Fatalf("a queue duplicate was forwarded to the notifier: sends=%d", got)
	}
	if got := len(forwarded); got != completionHistoryLimit+1 {
		t.Fatalf("unique events did not all reach the notifier: %d", got)
	}
}

func TestSamplerReadsCodexTokenUsage(t *testing.T) {
	home := t.TempDir()
	sessions := filepath.Join(home, "sessions", "2026", "06", "15")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"token_usage_record","timestamp":"2026-06-15T02:01:00.000Z","payload":{"response_id":"resp_1","usage":{"input_tokens":1200,"cached_input_tokens":500,"output_tokens":100}}}`
	if err := os.WriteFile(filepath.Join(sessions, "rollout-test.jsonl"), []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sampler := newProcessSampler(home, "")
	// The grand total is unknown while any other running tool has no usage
	// reading, and which tools run depends on the host. Restrict the profile set
	// so this case measures the Codex total and nothing else.
	for _, profile := range sampler.profiles {
		if profile.ID == "codex" {
			sampler.profiles = []agents.AgentProfile{profile}
			break
		}
	}
	state := sampler.snapshotState(settings.Default())
	for _, snapshot := range state.Snapshots {
		if snapshot.ID != "codex" {
			continue
		}
		if snapshot.TokenUsage == nil || snapshot.TokenUsage.TokensTotal != 800 {
			t.Fatalf("codex usage: %+v", snapshot.TokenUsage)
		}
		if state.GrandTotal == nil || state.GrandTotal.TokensTotal != 800 {
			t.Fatalf("grand total: %+v", state.GrandTotal)
		}
		return
	}
	t.Fatal("codex snapshot missing")
}

func TestSamplerPublishesOnlyFreshLiveCodexArtifactChoice(t *testing.T) {
	const thread = "11111111-2222-4333-8444-555555555555"
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "2026", "12", "03")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-"+thread+".jsonl")
	transcript := `{"type":"session_meta","payload":{"id":"` + thread + `"}}` + "\n" +
		`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"turn-1","last_agent_message":"合成完成结果"}}` + "\n"
	if err := os.WriteFile(path, []byte(transcript), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	if err := os.Chtimes(path, now, now); err != nil {
		t.Fatal(err)
	}
	sampler := newProcessSampler(home, "")
	current := settings.Default()
	process := processSample{pid: 902, start: 3, name: "codex", path: "/fixture/codex", memory: 1}
	state := sampler.snapshotSamples([]processSample{process}, now, current)
	choice := sampler.taskChoice("codex", state, current, now)
	if choice == nil || choice.Source.ThreadID == nil || *choice.Source.ThreadID != thread || choice.Observation.Artifact == nil || choice.Observation.Status != "ready" {
		t.Fatal("sampler did not offer the fresh identified Codex result")
	}
	if sampler.taskChoice("codex", state, current, now.Add(time.Hour)) != nil {
		t.Fatal("expired source remained selectable")
	}
	current.DisabledAgents = []string{"codex"}
	if sampler.taskChoice("codex", state, current, now) != nil {
		t.Fatal("disabled Codex remained selectable")
	}
	current.DisabledAgents = nil
	if sampler.taskChoice("codex", sampler.snapshotSamples(nil, now, current), current, now) != nil {
		t.Fatal("exited Codex remained selectable")
	}
}

func TestSamplerOffersClaudeOnlyFromConfiguredLiveProjects(t *testing.T) {
	const session = "11111111-2222-4333-8444-555555555555"
	home := t.TempDir()
	projects := filepath.Join(home, "projects", "fixture")
	if err := os.MkdirAll(projects, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(projects, session+".jsonl")
	transcript := `{"type":"assistant","isSidechain":false,"uuid":"123e4567-e89b-12d3-a456-426614174000","sessionId":"` + session + `","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"合成结束"}]}}`
	if err := os.WriteFile(path, []byte(transcript+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	if err := os.Chtimes(path, now, now); err != nil {
		t.Fatal(err)
	}
	sampler := newProcessSampler("", t.TempDir())
	sampler.claudeHome = home
	current := settings.Default()
	process := processSample{pid: 903, start: 4, name: "claude", path: "/fixture/claude", memory: 1}
	state := sampler.snapshotSamples([]processSample{process}, now, current)
	choice := sampler.taskChoice("claude", state, current, now)
	if choice == nil || choice.Source.AgentID != "claude" || choice.Observation.Artifact == nil || choice.Observation.Status != "ready" {
		t.Fatal("configured Claude projects produced no live result")
	}
	if sampler.taskChoice("claude", state, current, now.Add(time.Hour)) != nil {
		t.Fatal("stale Claude transcript remained eligible")
	}
	current.DisabledAgents = []string{"claude"}
	if sampler.taskChoice("claude", state, current, now) != nil {
		t.Fatal("disabled Claude remained selectable")
	}
	current.DisabledAgents = nil
	if sampler.taskChoice("claude", sampler.snapshotSamples(nil, now, current), current, now) != nil {
		t.Fatal("exited Claude remained selectable")
	}
}

func TestReadProcessArgsSeesThisProcess(t *testing.T) {
	args := readProcessArgs(os.Getpid())
	if len(args) == 0 {
		t.Skip("argv not readable for this process")
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "agentisland") && !strings.Contains(joined, "go") && !strings.Contains(joined, "test") {
		t.Fatalf("unexpected argv: %v", args)
	}
}

func TestLatestClaudeSessionAndTail(t *testing.T) {
	home := t.TempDir()
	projects := filepath.Join(home, ".claude", "projects", "p1")
	if err := os.MkdirAll(projects, 0o700); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(projects, "old.jsonl")
	newPath := filepath.Join(projects, "new.jsonl")
	if err := os.WriteFile(oldPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, []byte("{}\n{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-time.Hour)
	newTime := time.Now()
	if err := os.Chtimes(oldPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(newPath, newTime, newTime); err != nil {
		t.Fatal(err)
	}
	path, mod := latestClaudeSession(filepath.Join(home, ".claude"))
	if path != newPath || mod == 0 {
		t.Fatalf("latest: %s %d", path, mod)
	}
	lines := readSessionTail(path, 1024)
	if len(lines) < 2 || lines[len(lines)-1] != "{}" {
		t.Fatalf("tail: %v", lines)
	}
}

func TestReadSessionTailBounds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	var content strings.Builder
	for index := 0; index < 500; index++ {
		content.WriteString("{\"type\":\"assistant\"}\n")
	}
	if err := os.WriteFile(path, []byte(content.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	lines := readSessionTail(path, 64)
	if len(lines) > 400 {
		t.Fatalf("too many lines: %d", len(lines))
	}
	if len(lines) == 0 || !strings.Contains(lines[len(lines)-1], "assistant") {
		t.Fatalf("tail tail: %v", lines)
	}
}
func TestClineSessionOnlySnapshot(t *testing.T) {
	home := t.TempDir()
	tasks := filepath.Join(home, "Library", "Application Support", "Code", "User", "globalStorage", "saoudrizwan.claude-dev", "tasks", "t1")
	if err := os.MkdirAll(tasks, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(tasks, "ui_messages.json")
	body := "[{\"ask\":\"followup\",\"text\":\"要继续吗？\"}]"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	sampler := newProcessSampler("", home)
	state := sampler.snapshotState(settings.Default())
	for _, snapshot := range state.Snapshots {
		if snapshot.ID == "cline" {
			if snapshot.Level != "attention" || snapshot.LevelLabel != "待确认" {
				t.Fatalf("cline snapshot: %+v", snapshot)
			}
			if snapshot.CurrentAction != "要继续吗？" {
				t.Fatalf("action: %s", snapshot.CurrentAction)
			}
			return
		}
	}
	t.Fatal("cline snapshot missing")
}

func TestSamplerPublishesTaskDuration(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	home := t.TempDir()
	root := filepath.Join(home, "sessions")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "rollout-fixture.jsonl")
	sampler := newProcessSampler(home, "")
	sampler.profiles = []agents.AgentProfile{{ID: "codex", ProcessNames: []string{"codex"}}}
	process := processSample{pid: 901, start: 1, name: "codex"}
	current := settings.Default()

	write := func(body string, modified time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
		// Force discovery on fixture writes, leaving normal polling unchanged.
		sampler.catalogAt = time.Time{}
	}
	observe := func(at time.Time, samples ...processSample) engine.Snapshot {
		t.Helper()
		state := sampler.snapshotSamples(samples, at, current)
		if len(state.Snapshots) != 1 {
			t.Fatalf("snapshots = %d, want 1", len(state.Snapshots))
		}
		return state.Snapshots[0]
	}
	call := func(name, id string) string {
		return fmt.Sprintf("{\"type\":\"response_item\",\"payload\":{\"type\":\"function_call\",\"name\":%q,\"call_id\":%q}}", name, id)
	}
	completed := func(turn string) string {
		return fmt.Sprintf("{\"type\":\"event_msg\",\"payload\":{\"type\":\"task_complete\",\"turn_id\":%q}}", turn)
	}
	assert := func(snapshot engine.Snapshot, level string, count int64, seconds float64) {
		t.Helper()
		stats := snapshot.WorkStats
		if snapshot.Level != level || stats.TaskCount != count || stats.TotalWorkTime != seconds {
			t.Fatalf("level=%s stats=%+v, want level=%s count=%d seconds=%g", snapshot.Level, stats, level, count, seconds)
		}
	}

	write(completed("old"), now.Add(-time.Hour))
	assert(observe(now, process), "idle", 0, 0)
	write(call("Read", "first"), now)
	assert(observe(now, process), "working", 0, 0)
	end := now.Add(3500 * time.Millisecond)
	write(completed("first"), end)
	first := observe(end, process)
	assert(first, "completed", 1, 3.5)
	if first.WorkStats.FormattedTotalTime != "4秒" || first.WorkStats.FormattedAverage != "4秒/次" {
		t.Fatalf("formatted stats: %+v", first.WorkStats)
	}
	assert(observe(end.Add(time.Second), process), "completed", 1, 3.5)

	started := end.Add(2 * time.Second)
	write(call("Read", "second"), started)
	assert(observe(started, process), "working", 1, 3.5)
	end = started.Add(5 * time.Second)
	write(completed("second"), end)
	assert(observe(end, process), "completed", 2, 8.5)

	started = end.Add(time.Second)
	write(call("Read", "replay"), started)
	assert(observe(started, process), "working", 2, 8.5)
	end = started.Add(4 * time.Second)
	write(completed("first"), end)
	assert(observe(end, process), "completed", 2, 8.5)

	started = end.Add(time.Second)
	write(call("Read", "replaced"), started)
	assert(observe(started, process), "working", 2, 8.5)
	process.start++
	end = started.Add(4 * time.Second)
	write(completed("replaced"), end)
	assert(observe(end, process), "completed", 2, 8.5)
	assert(observe(end.Add(time.Second)), "offline", 2, 8.5)
	assert(observe(end.Add(25*time.Hour)), "offline", 0, 0)
}

func TestSamplerClearsWorkOnAttentionAndHoldsTransientIdle(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	sampler := newProcessSampler("", "")
	activity := &sampler.taskActivity
	process := processSample{pid: 901, start: 1}
	observe := func(seconds int, level string, kind sessionprobe.SignalKind) string {
		snapshot := engine.Snapshot{ID: "codex", Level: level}
		var probe sessionprobe.Probe
		if kind != "" {
			probe.Signal = &sessionprobe.Signal{Kind: kind, Fingerprint: "turn"}
		}
		activity.observe(&snapshot, process, probe, true, now.Add(time.Duration(seconds)*time.Second), 10)
		return snapshot.Level
	}
	if got := observe(0, "working", ""); got != "working" {
		t.Fatalf("initial level = %s", got)
	}
	if got := observe(9, "idle", ""); got != "working" {
		t.Fatalf("hold before expiry = %s", got)
	}
	if got := observe(10, "idle", ""); got != "idle" {
		t.Fatalf("hold at expiry = %s", got)
	}
	observe(11, "working", "")
	if got := observe(16, "idle", sessionprobe.SignalAttention); got != "attention" {
		t.Fatalf("attention = %s", got)
	}
	observe(17, "working", "")
	if got := observe(20, "idle", sessionprobe.SignalCompleted); got != "completed" {
		t.Fatalf("completion = %s", got)
	}
	if got := activity.stats("codex", now.Add(20*time.Second)); got.TaskCount != 0 {
		t.Fatalf("attention and short work span counted: %+v", got)
	}
}

func TestSamplerClineSnapshotCarriesWorkStats(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	home := t.TempDir()
	path := filepath.Join(home, "Library", "Application Support", "Code", "User", "globalStorage", "saoudrizwan.claude-dev", "tasks", "t1", "ui_messages.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	sampler := newProcessSampler("", home)
	sampler.profiles = []agents.AgentProfile{{ID: "cline", Name: "Cline"}}
	current := settings.Default()
	write := func(body string, modified time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
		sampler.catalogAt = time.Time{}
	}
	observe := func(at time.Time) engine.Snapshot {
		t.Helper()
		state := sampler.snapshotSamples(nil, at, current)
		for _, snapshot := range state.Snapshots {
			if snapshot.ID == "cline" {
				return snapshot
			}
		}
		t.Fatal("cline snapshot missing")
		return engine.Snapshot{}
	}
	write("[{\"ask\":\"followup\",\"text\":\"继续？\"}]", now)
	assert := func(snapshot engine.Snapshot, level string, count int64) {
		t.Helper()
		if snapshot.Level != level || snapshot.WorkStats.TaskCount != count {
			t.Fatalf("level=%s stats=%+v, want level=%s count=%d", snapshot.Level, snapshot.WorkStats, level, count)
		}
	}
	assert(observe(now), "attention", 0)
	write("[{\"say\":\"command\",\"text\":\"go test\"}]", now.Add(time.Second))
	assert(observe(now.Add(time.Second)), "working", 0)
	write("[{\"say\":\"completion_result\",\"text\":\"done\"}]", now.Add(5*time.Second))
	done := observe(now.Add(5 * time.Second))
	assert(done, "completed", 1)
	if done.WorkStats.TotalWorkTime != 4 || done.WorkStats.FormattedTotalTime != "4秒" || done.WorkStats.FormattedAverage != "4秒/次" {
		t.Fatalf("stats=%+v", done.WorkStats)
	}
	assert(observe(now.Add(2*time.Minute)), "offline", 1)
}

func TestTaskActivityEmitsDeduplicatedEvents(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	queue := events.NewQueue()
	ledger := filepath.Join(t.TempDir(), "dedup-state.json")
	activity := &newProcessSampler("", "").taskActivity
	activity.completed = loadCompletionHistory(t, ledger)
	activity.emit = func(event events.Event) {
		if err := queue.Push(event); err != nil {
			t.Fatal(err)
		}
	}
	process := processSample{pid: 901, start: 1}
	attention := sessionprobe.Probe{Signal: &sessionprobe.Signal{Kind: sessionprobe.SignalAttention, Fingerprint: "ask-1", Message: "需要确认"}}
	snapshot := engine.Snapshot{ID: "codex", Name: "Codex"}
	activity.observe(&snapshot, process, attention, true, now, 10)
	head := queue.Head()
	if head == nil || head.EventType != "attention" || head.Message == nil || *head.Message != "需要确认" {
		t.Fatalf("attention event: %+v", head)
	}
	activity.observe(&snapshot, process, attention, true, now.Add(time.Second), 10)
	if queue.PendingCount() != 0 || queue.Head().ID != head.ID {
		t.Fatalf("attention was emitted twice: queue=%+v", queue)
	}

	working := engine.Snapshot{ID: "codex", Name: "Codex", Level: "working"}
	activity.observe(&working, process, sessionprobe.Probe{Signal: &sessionprobe.Signal{Kind: sessionprobe.SignalActive, Fingerprint: "run-1", Message: "运行中"}}, true, now.Add(2*time.Second), 10)
	done := sessionprobe.Probe{Signal: &sessionprobe.Signal{Kind: sessionprobe.SignalCompleted, Fingerprint: "ask-1"}}
	snapshot = engine.Snapshot{ID: "codex", Name: "Codex"}
	activity.observe(&snapshot, process, done, true, now.Add(6*time.Second), 10)
	if queue.PendingCount() != 1 {
		t.Fatalf("completion was not queued: %+v", queue)
	}
	queue.Ack()
	head = queue.Head()
	if head == nil || head.EventType != "completed" || head.Duration != 4 {
		t.Fatalf("completion event: %+v", head)
	}
	activity.observe(&snapshot, process, done, true, now.Add(7*time.Second), 10)
	if queue.PendingCount() != 0 || queue.Head().ID != head.ID {
		t.Fatalf("completion was emitted twice: queue=%+v", queue)
	}
	queue.Ack()
	restarted := &newProcessSampler("", "").taskActivity
	restarted.completed = loadCompletionHistory(t, ledger)
	restarted.emit = activity.emit
	restarted.observe(&snapshot, process, attention, true, now.Add(8*time.Second), 10)
	if head := queue.Head(); head != nil {
		t.Fatalf("restart re-emitted attention: %+v", head)
	}
}

func TestSamplerBindsEventsToTheirRollouts(t *testing.T) {
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	home := t.TempDir()
	root := filepath.Join(home, "sessions")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	sampler := newProcessSampler(home, "")
	sampler.profiles = []agents.AgentProfile{{ID: "codex", Name: "Codex", ProcessNames: []string{"codex"}}}
	queue := events.NewQueue()
	sampler.bindEventQueue(queue)
	process := processSample{pid: 901, start: 1, name: "codex"}
	observe := func(id string, modified time.Time) {
		t.Helper()
		path := filepath.Join(root, "rollout-"+id+".jsonl")
		body := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q}}`, id) + "\n" +
			`{"type":"response_item","payload":{"type":"function_call","name":"request_user_input","call_id":"ask"}}` + "\n"
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
		sampler.catalogAt = time.Time{}
		sampler.snapshotSamples([]processSample{process}, modified, settings.Default())
	}
	first := "11111111-1111-1111-1111-111111111111"
	second := "22222222-2222-2222-2222-222222222222"
	observe(first, now)
	observe(second, now.Add(time.Second))
	head, pending, targets := queue.Snapshot()
	if head == nil || pending != 1 || len(targets["codex"]) != 2 {
		t.Fatalf("snapshot: head=%+v pending=%d targets=%+v", head, pending, targets)
	}
	firstID := head.ID
	if target := targets["codex"][firstID]; !target.ExactSession || target.URL == nil || *target.URL != "codex://threads/"+first {
		t.Fatalf("head moved to newer rollout: %+v", target)
	}
	queue.Ack()
	head, pending, targets = queue.Snapshot()
	if head == nil || pending != 0 || len(targets["codex"]) != 1 {
		t.Fatalf("snapshot after acknowledgement: head=%+v pending=%d targets=%+v", head, pending, targets)
	}
	if target := targets["codex"][head.ID]; !target.ExactSession || target.URL == nil || *target.URL != "codex://threads/"+second {
		t.Fatalf("wrong promoted target: %+v", target)
	}
	if _, exists := targets["codex"][firstID]; exists {
		t.Fatal("acknowledged event still exposes a route")
	}
}

// The relocation question GW-07 asks is: after the user renames the project folder,
// does the old session still show up? Discovery answers it without a real Claude
// session, because latestClaudeSession walks .claude/projects and picks by mtime --
// it never matches a directory name against the current project path. A fixture that
// puts a session under a now-stale project directory is therefore the whole test:
// the stale directory is exactly what a rename leaves behind.
func TestClaudeSessionSurvivesAProjectRename(t *testing.T) {
	home := t.TempDir()
	claude := filepath.Join(home, ".claude")
	staleProject := filepath.Join(claude, "projects", "-Users-someone-old-project-name")
	if err := os.MkdirAll(staleProject, 0o700); err != nil {
		t.Fatal(err)
	}
	body := "{}\n"
	session := filepath.Join(staleProject, "session.jsonl")
	if err := os.WriteFile(session, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	path, mod := latestClaudeSession(claude)
	if path != session {
		t.Fatalf("a session under a renamed project must still be found: got %q, want %q", path, session)
	}
	if mod == 0 {
		t.Fatal("the modification time has to come back with the path")
	}
	lines := readSessionTail(path, 1024)
	if len(lines) != 1 || lines[0] != "{}" {
		t.Fatalf("tail of a relocated session: %v", lines)
	}
}
