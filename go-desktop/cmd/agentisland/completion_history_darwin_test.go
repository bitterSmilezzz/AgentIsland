package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestCompletionHistoryRoundTrip(t *testing.T) {
	const want = "ffd95f6bb3b77dc5bd72b931c4f93ba838e2a8124b51e311f35fccbffe4503ce"
	path := filepath.Join(t.TempDir(), "dedup-state.json")
	history := loadCompletionHistory(t, path)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("opening a new ledger created it: %v", err)
	}
	recordCompletionKey(t, &history, "示例", "turn-1")
	body := readHistoryBytes(t, path)
	if expected := `{"schema_version":2,"events":["` + want + `"]}`; string(body) != expected {
		t.Fatalf("ledger = %s, want %s", body, expected)
	}
	reopened := loadCompletionHistory(t, path)
	if added, err := reopened.remember("示例", "turn-1"); added || err != nil {
		t.Fatalf("restart forgot completion: added=%v err=%v", added, err)
	}
	recordCompletionKey(t, &reopened, "another-agent", "turn-1")
	if len(loadCompletionHistory(t, path).events) != 2 {
		t.Fatal("replacement did not preserve both agent identities")
	}
}

func TestCompletionHistoryRefusesInvalidAndSymlinkLedgers(t *testing.T) {
	for _, body := range []string{
		`{"schema_version":1,"events":[]}`,
		`{"schema_version":99,"events":[]}`,
		`{"schema_version":2,"events":["raw"]}`,
		`{"schema_version":2,"events":null}`,
		`{"schema_version":2,"events":[],"events":[]}`,
		`{"schema_version":2,"events":[],"unknown":0}`,
	} {
		path := filepath.Join(t.TempDir(), "dedup-state.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		history, err := openCompletionHistory(path)
		if !errors.Is(err, errInvalidHistory) {
			t.Fatalf("expected invalid ledger for %s: %v", body, err)
		}
		recordCompletionKey(t, &history, "codex", "new")
		if got := readHistoryBytes(t, path); string(got) != body {
			t.Fatalf("original ledger changed: %s", got)
		}
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "target.json")
	path := filepath.Join(dir, "dedup-state.json")
	if err := os.WriteFile(target, []byte(`{"schema_version":2,"events":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	history, err := openCompletionHistory(path)
	if err == nil {
		t.Fatal("symlink was accepted")
	}
	recordCompletionKey(t, &history, "codex", "new")
	if got := readHistoryBytes(t, target); string(got) != `{"schema_version":2,"events":[]}` {
		t.Fatalf("symlink target changed: %s", got)
	}
}

func TestCompletionHistoryPreservesConcurrentChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dedup-state.json")
	first := loadCompletionHistory(t, path)
	stale := loadCompletionHistory(t, path)
	recordCompletionKey(t, &first, "codex", "first")
	assertStale := func(history *completionHistory, fingerprint string) {
		t.Helper()
		original := readHistoryBytes(t, path)
		if added, err := history.remember("codex", fingerprint); !added || !errors.Is(err, errChangedHistory) {
			t.Fatalf("expected stale disk with a new memory key: added=%v err=%v", added, err)
		}
		if after := readHistoryBytes(t, path); !bytes.Equal(original, after) {
			t.Fatalf("stale writer changed ledger: %s", after)
		}
	}
	assertStale(&stale, "creation-race")
	stale = loadCompletionHistory(t, path)
	data := readHistoryBytes(t, path)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(filepath.Dir(path), "replacement.json")
	if err := os.WriteFile(replacement, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacement, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	assertStale(&stale, "replacement-race")
}

func TestCompletionHistoryRetriesAfterWriterUnlocks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dedup-state.json")
	history := loadCompletionHistory(t, path)
	recordCompletionKey(t, &history, "codex", "first")
	file, err := openCompletionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if added, err := history.remember("codex", "while-locked"); !added || !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("writer lock was bypassed: added=%v err=%v", added, err)
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	recordCompletionKey(t, &history, "codex", "after-unlock")
	reopened := loadCompletionHistory(t, path)
	if added, err := reopened.remember("codex", "while-locked"); added || err != nil {
		t.Fatalf("later write did not publish queued identity: added=%v err=%v", added, err)
	}
}

func TestTaskDurationKeepsCompletionDedupAcrossSamplerRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dedup-state.json")
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	activity := &newProcessSampler("", "").taskActivity
	activity.completed = loadCompletionHistory(t, path)
	activity.recordCompletion("codex", "turn-1", 3, now)
	activity.recordCompletion("codex", "turn-1", 4, now)
	if got := activity.stats("codex", now); got.TaskCount != 1 || got.TotalWorkTime != 4 {
		t.Fatalf("first activity stats: %+v", got)
	}
	activity = &newProcessSampler("", "").taskActivity
	activity.completed = loadCompletionHistory(t, path)
	activity.recordCompletion("codex", "turn-1", 4, now)
	activity.recordCompletion("codex", "turn-2", 5, now)
	if got := activity.stats("codex", now); got.TaskCount != 1 || got.TotalWorkTime != 5 {
		t.Fatalf("after restart stats: %+v", got)
	}
}

func loadCompletionHistory(t *testing.T, path string) completionHistory {
	t.Helper()
	history, err := openCompletionHistory(path)
	if err != nil {
		t.Fatal(err)
	}
	return history
}

func recordCompletionKey(t *testing.T, history *completionHistory, agent, fingerprint string) {
	t.Helper()
	if added, err := history.remember(agent, fingerprint); !added || err != nil {
		t.Fatalf("remember: added=%v err=%v", added, err)
	}
}

func readHistoryBytes(t *testing.T, path string) []byte {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return body
}
