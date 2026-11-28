package sessionprobe

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	// DimMaxWindow bounds how old the database may be before it is ignored.
	DimMaxWindow = sessionDatabaseMaxAge
	// DimCompletedWindow bounds how long a sealed turn stays a completion.
	DimCompletedWindow = 15 * time.Minute
)

// Only the newest message of the newest session decides the state.
const dimRowsSQL = "SELECT rowid, role, parts FROM messages " +
	"WHERE sessionId = (SELECT sessionId FROM messages ORDER BY rowid DESC LIMIT 1) " +
	"ORDER BY rowid DESC LIMIT 1;"

// ProbeDim reads the DimAgent message store. A sealed assistant turn means the
// task finished; the seal is the last part's endTime.
func ProbeDim(path string, age time.Duration) Probe {
	if age > DimMaxWindow {
		return Probe{}
	}
	connection, err := openSessionDatabase(path)
	if err != nil {
		return databaseQueryFailure(path, dimRowsSQL, err)
	}
	if connection == nil {
		return Probe{}
	}
	defer connection.Close()

	ctx, cancel := context.WithTimeout(context.Background(), sessionDatabaseTimeout)
	defer cancel()
	var id int64
	var role, parts string
	err = connection.QueryRowContext(ctx, dimRowsSQL).Scan(&id, &role, &parts)
	if errors.Is(err, sql.ErrNoRows) {
		return Probe{}
	}
	if err != nil {
		return databaseQueryFailure(path, dimRowsSQL, err)
	}
	if role != "assistant" || !dimSealed(parts) || age > DimCompletedWindow {
		return Probe{}
	}
	return Probe{Signal: &Signal{Kind: SignalCompleted, Fingerprint: fingerprint(path, fmt.Sprintf("dim-%d", id))}}
}

// dimSealed reports whether the last part of the message carries an endTime.
func dimSealed(parts string) bool {
	var list []json.RawMessage
	if json.Unmarshal([]byte(parts), &list) != nil || len(list) == 0 {
		return false
	}
	var last map[string]any
	return json.Unmarshal(list[len(list)-1], &last) == nil && last["endTime"] != nil
}
