package sessionprobe

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

const statusThreeColumns = "SELECT id, status, updated_at FROM sessions WHERE deleted_at IS NULL ORDER BY updated_at DESC LIMIT 1"

func statusIndexFixture(t *testing.T, query string) (string, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks-index.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE sessions (id TEXT, status TEXT, updated_at REAL, deleted_at REAL, workspace_key TEXT)"); err != nil {
		db.Close()
		t.Fatal(err)
	}
	return path, db
}

func TestStatusIndexReportsRequestsAndRecentCompletion(t *testing.T) {
	const nowMS int64 = 1_800_000_000_000
	nowSeconds := float64(nowMS) / 1000
	for _, tc := range []struct {
		name, status string
		updated      float64
		kind         SignalKind
		message      string
	}{
		{"approval", "Awaiting Approval", nowSeconds, SignalAttention, "等待你批准操作"},
		{"confirmation", "awaiting_user_input", nowSeconds, SignalAttention, "等待你选择或确认"},
		{"fresh completion", "done", nowSeconds - 30, SignalCompleted, ""},
		{"stale completion", "completed", nowSeconds - 1200, "", ""},
		{"unknown status", "running", nowSeconds, "", ""},
		{"millisecond timestamp", "succeeded", float64(nowMS) - 5_000, SignalCompleted, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, db := statusIndexFixture(t, statusThreeColumns)
			defer db.Close()
			if _, err := db.Exec("INSERT INTO sessions VALUES ('session-1', ?, ?, NULL, NULL)", tc.status, tc.updated); err != nil {
				t.Fatal(err)
			}
			got := ProbeStatusIndex(path, statusThreeColumns, 0, nowMS)
			if tc.kind == "" {
				if got.Signal != nil {
					t.Fatalf("unexpected signal: %+v", got.Signal)
				}
				return
			}
			if got.Signal == nil || got.Signal.Kind != tc.kind || got.Signal.Message != tc.message {
				t.Fatalf("signal: %+v, want %s %q", got.Signal, tc.kind, tc.message)
			}
		})
	}
}

func TestStatusIndexAcceptsScopedQueryAndFallsBackToFileAge(t *testing.T) {
	const nowMS int64 = 1_800_000_000_000
	path, db := statusIndexFixture(t, "")
	defer db.Close()
	if _, err := db.Exec("INSERT INTO sessions VALUES ('session-1', 'done', 0, NULL, 'workspace')"); err != nil {
		t.Fatal(err)
	}
	const scoped = "SELECT task_id, task_status, updated_at, workspace_key FROM tasks WHERE deleted = 0 AND archived = 0 ORDER BY updated_at DESC LIMIT 1"
	if got := ProbeStatusIndex(path, scoped, 0, nowMS); got.Signal != nil || got.Health == nil {
		t.Fatalf("missing tasks table: signal=%+v health=%+v", got.Signal, got.Health)
	}
	if got := ProbeStatusIndex(path, statusThreeColumns, 16*time.Minute, nowMS); got.Signal != nil {
		t.Fatalf("file age was ignored: %+v", got.Signal)
	}
	if got := ProbeStatusIndex(path, statusThreeColumns, 25*time.Hour, nowMS); got.Signal != nil {
		t.Fatalf("stale database was read: %+v", got.Signal)
	}
}

func TestStatusIndexMissingDatabaseAndBrokenQuery(t *testing.T) {
	if got := ProbeStatusIndex(filepath.Join(t.TempDir(), "missing.sqlite"), statusThreeColumns, 0, 1); got.Signal != nil || got.Health != nil {
		t.Fatalf("missing database: %+v", got)
	}
	path, db := statusIndexFixture(t, "")
	defer db.Close()
	if got := ProbeStatusIndex(path, "SELECT nope FROM sessions", 0, 1); got.Signal != nil || got.Health == nil {
		t.Fatalf("broken query: %+v", got)
	}
	if got := ProbeStatusIndex(path, "", 0, 1); got.Health == nil {
		t.Fatalf("missing query was silent: %+v", got)
	}
	if got := ProbeStatusIndex(path, "SELECT id, status FROM sessions", 0, 1); got.Health == nil {
		t.Fatalf("two columns were accepted: %+v", got)
	}
}
