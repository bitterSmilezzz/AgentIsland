package sessionprobe

import (
	"database/sql"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOpenCodeMessageWindows(t *testing.T) {
	const now int64 = 1_800_000_000_000
	const minute = 60_000
	for _, tc := range []struct {
		name, role, times string
		want              SignalKind
		message           string
	}{
		{"assistant generating", "assistant", fmt.Sprintf(`{"created":%d,"completed":null}`, now-5*minute), SignalActive, "正在生成回复"},
		{"user thinking", "user", fmt.Sprintf(`{"created":%d}`, now), SignalActive, "思考规划中"},
		{"completed", "assistant", fmt.Sprintf(`{"completed":%d}`, now-15*minute), SignalCompleted, ""},
		{"stale generation", "assistant", fmt.Sprintf(`{"created":%d}`, now-5*minute-1), "", ""},
		{"stale completion", "assistant", fmt.Sprintf(`{"created":%d,"completed":%d}`, now, now-15*minute-1), "", ""},
		{"future completion", "assistant", fmt.Sprintf(`{"created":%d,"completed":%d}`, now, now+1), "", ""},
		{"extreme past", "user", fmt.Sprintf(`{"created":%d}`, int64(math.MinInt64)), "", ""},
		{"extreme future", "assistant", fmt.Sprintf(`{"completed":%d}`, int64(math.MaxInt64)), "", ""},
		{"fractional date", "user", `{"created":1800000000000.5}`, "", ""},
		{"tool role", "tool", fmt.Sprintf(`{"created":%d}`, now), "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"role":%q,"time":%s}`, tc.role, tc.times)
			got := openCodeSignal("fixture-msg-1", body, now)
			if tc.want == "" {
				if got != nil {
					t.Fatalf("unexpected signal: %+v", got)
				}
				return
			}
			if got == nil || got.Kind != tc.want || got.Message != tc.message || got.Fingerprint != "fixture-msg-1" {
				t.Fatalf("signal: %+v, want %s %q", got, tc.want, tc.message)
			}
		})
	}
}

func TestOpenCodeReadsLatestSessionAcrossSchemas(t *testing.T) {
	const now int64 = 1_800_000_000_000
	for _, modern := range []bool{false, true} {
		name, messages, sessions := "legacy", "message", "session"
		if modern {
			name, messages, sessions = "modern preferred", "session_message", "session_v2"
		}
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "fixture.db")
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			execute := func(query string, args ...any) {
				t.Helper()
				if _, err := db.Exec(query, args...); err != nil {
					t.Fatal(err)
				}
			}
			execute("CREATE TABLE session (id TEXT, time_updated INTEGER)")
			execute("CREATE TABLE message (id TEXT, session_id TEXT, data TEXT)")
			if modern {
				execute("CREATE TABLE session_v2 (id TEXT, time_updated INTEGER)")
				execute("CREATE TABLE session_message (id TEXT, session_id TEXT, data TEXT)")
			}
			execute("INSERT INTO " + sessions + " VALUES ('latest', 20), ('older', 10)")
			insert := "INSERT INTO " + messages + " VALUES (?, ?, ?)"
			finished := fmt.Sprintf(`{"role":"assistant","time":{"completed":%d}}`, now)
			execute(insert, "expected", "latest", finished)
			execute(insert, "skip-empty", "latest", "")
			execute(insert, "wrong-session", "older", finished)
			got := ProbeOpenCode(path, time.Minute, now)
			if got.Health != nil || got.Signal == nil || got.Signal.Kind != SignalCompleted || got.Signal.Fingerprint != path+"-msg-expected" {
				t.Fatalf("latest session: signal=%+v health=%+v", got.Signal, got.Health)
			}
			execute(insert, "malformed", "latest", "not JSON")
			if got := ProbeOpenCode(path, time.Minute, now); got.Signal != nil || got.Health != nil {
				t.Fatalf("an invalid newest message selected old activity: %+v", got)
			}
		})
	}
}

func TestOpenCodeDistinguishesMissingDatabaseFromSchemaFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unrecognized.db")
	if got := ProbeOpenCode(path, 0, 1); got.Signal != nil || got.Health != nil {
		t.Fatalf("missing database: %+v", got)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE message (id TEXT, session_id TEXT, data TEXT)"); err != nil {
		t.Fatal(err)
	}
	got := ProbeOpenCode(path, 0, 1)
	if got.Signal != nil || got.Health == nil || got.Health.Path != path || !strings.Contains(got.Health.Failure, "消息表或会话表") {
		t.Fatalf("unsupported schema: signal=%+v health=%+v", got.Signal, got.Health)
	}
	if _, err := db.Exec("CREATE TABLE session (id TEXT)"); err != nil {
		t.Fatal(err)
	}
	got = ProbeOpenCode(path, 0, 1)
	if got.Signal != nil || got.Health == nil || !strings.Contains(got.Health.Failure, "time_updated") {
		t.Fatalf("missing column: signal=%+v health=%+v", got.Signal, got.Health)
	}
}
