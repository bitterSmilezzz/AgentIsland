package sessionprobe

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentisland.local/core/internal/sqlitedsn"
)

const dimDDL = "CREATE TABLE messages (" +
	"messageId TEXT PRIMARY KEY," +
	"sessionId TEXT NOT NULL," +
	"role TEXT NOT NULL," +
	"parts TEXT NOT NULL," +
	"attachments TEXT," +
	"toolMetadata TEXT," +
	"metadata TEXT," +
	"orderKey TEXT NOT NULL," +
	"createdAt TEXT NOT NULL," +
	"updatedAt TEXT NOT NULL)"

func dimDatabase(t *testing.T, parts string, role string) string {
	t.Helper()
	// The name must be valid on every platform: Windows rejects '?' in a
	// file name with ERROR_INVALID_NAME, so a fixture that only works on
	// POSIX would mask the very DSN bug these probes exercise. Escaping of
	// '#' and '%' is covered separately in the sqlitedsn package.
	path := filepath.Join(t.TempDir(), "dim #% session.sqlite")
	dsn, err := sqlitedsn.File(path, "")
	if err != nil {
		t.Fatal(err)
	}
	connection, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if _, err := connection.Exec(dimDDL); err != nil {
		t.Fatal(err)
	}
	if _, err := connection.Exec("INSERT INTO messages (messageId, sessionId, role, parts, orderKey, createdAt, updatedAt) VALUES ('m1','s1',?,?,'1','now','now')", role, parts); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDimSealedAssistantTurnCompletes(t *testing.T) {
	path := dimDatabase(t, "[{\"type\":\"text\",\"text\":\"done\",\"endTime\":\"2026-06-15T10:00:00Z\"}]", "assistant")
	probe := ProbeDim(path, time.Minute)
	if probe.Signal == nil || probe.Signal.Kind != SignalCompleted {
		t.Fatalf("sealed turn: signal=%+v health=%+v", probe.Signal, probe.Health)
	}
	again := ProbeDim(path, time.Minute)
	if again.Signal == nil || *again.Signal != *probe.Signal {
		t.Fatalf("completion identity changed: %+v %+v", probe.Signal, again.Signal)
	}
	if stale := ProbeDim(path, 16*time.Minute); stale.Signal != nil {
		t.Fatalf("stale completion: %+v", stale.Signal)
	}
}

func TestDimUnsealedOrUserTurnHasNoSignal(t *testing.T) {
	unsealed := dimDatabase(t, "[{\"endTime\":\"earlier\"},{\"endTime\":null}]", "assistant")
	if probe := ProbeDim(unsealed, time.Minute); probe.Signal != nil {
		t.Fatalf("unsealed turn: %+v", probe.Signal)
	}
	user := dimDatabase(t, "[{\"type\":\"text\",\"text\":\"hi\",\"endTime\":\"now\"}]", "user")
	if probe := ProbeDim(user, time.Minute); probe.Signal != nil {
		t.Fatalf("user turn: %+v", probe.Signal)
	}
}

func TestDimMissingDatabaseIsSilentAndBrokenSchemaCarriesReason(t *testing.T) {
	if probe := ProbeDim(filepath.Join(t.TempDir(), "absent.sqlite"), time.Minute); probe.Signal != nil || probe.Health != nil {
		t.Fatalf("missing database: %+v", probe)
	}
	broken := filepath.Join(t.TempDir(), "broken.sqlite")
	if err := os.WriteFile(broken, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	probe := ProbeDim(broken, time.Minute)
	if probe.Signal != nil || probe.Health == nil || probe.Health.Failure == "" {
		t.Fatalf("broken database: %+v", probe)
	}
}
