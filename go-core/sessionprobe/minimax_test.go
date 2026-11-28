package sessionprobe

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func miniMaxFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "runtime-state.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, query := range []string{
		"CREATE TABLE local_runtime_sessions(session_id TEXT, status TEXT, updated_at_ms INTEGER, archived INTEGER)",
		"CREATE TABLE local_runtime_token_usage(session_id TEXT, ts INTEGER)",
		"INSERT INTO local_runtime_sessions VALUES ('fixture', 'idle', 1000000, 0)",
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestMiniMaxDistinguishesIdleStartedAndCompletion(t *testing.T) {
	path := miniMaxFixture(t)
	if got := ProbeMiniMax(path, 1_000_000); got.Signal != nil {
		t.Fatalf("unused idle was treated as completion: %+v", got.Signal)
	}
	edit := func(query string) {
		t.Helper()
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	edit("UPDATE local_runtime_sessions SET status='started'")
	if got := ProbeMiniMax(path, 1_000_001); got.Signal == nil || got.Signal.Kind != SignalActive {
		t.Fatalf("started session: %+v", got.Signal)
	}
	if got := ProbeMiniMax(path, 999_999); got.Signal != nil {
		t.Fatalf("future event was treated as activity: %+v", got.Signal)
	}
	if got := ProbeMiniMax(path, 1_400_001); got.Signal != nil {
		t.Fatalf("stale started session was treated as activity: %+v", got.Signal)
	}
	edit("UPDATE local_runtime_sessions SET status='idle'")
	edit("INSERT INTO local_runtime_token_usage VALUES ('fixture', 999999)")
	got := ProbeMiniMax(path, 1_000_001)
	if got.Signal == nil || got.Signal.Kind != SignalCompleted || got.Signal.Fingerprint == "" {
		t.Fatalf("completion: %+v", got.Signal)
	}
	edit("UPDATE local_runtime_sessions SET archived=1")
	if got := ProbeMiniMax(path, 1_000_001); got.Signal != nil {
		t.Fatalf("archived session was reported: %+v", got.Signal)
	}
}

func TestMiniMaxRequiresUsageWithinOneMinuteOfIdle(t *testing.T) {
	path := miniMaxFixture(t)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("UPDATE local_runtime_sessions SET status='idle'"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO local_runtime_token_usage VALUES ('fixture', 999999)"); err != nil {
		t.Fatal(err)
	}
	if got := ProbeMiniMax(path, 1_000_001); got.Signal == nil {
		t.Fatalf("recent usage did not complete: %+v", got)
	}
	if got := ProbeMiniMax(path, 1_061_000); got.Signal != nil {
		t.Fatalf("one-minute-old completion still active: %+v", got.Signal)
	}
}

func TestMiniMaxMissingAndBrokenDatabase(t *testing.T) {
	if got := ProbeMiniMax(filepath.Join(t.TempDir(), "missing.sqlite"), 1); got.Signal != nil || got.Health != nil {
		t.Fatalf("missing database: %+v", got)
	}
	path := filepath.Join(t.TempDir(), "broken.sqlite")
	if err := os.WriteFile(path, []byte("not sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ProbeMiniMax(path, 1); got.Signal != nil || got.Health == nil {
		t.Fatalf("broken database: %+v", got)
	}
}
