package sessionprobe

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

const miniMaxRowsSQL = "SELECT s.session_id, s.status, s.updated_at_ms, (SELECT MAX(ts) FROM local_runtime_token_usage u WHERE u.session_id=s.session_id) FROM local_runtime_sessions s WHERE archived=0 ORDER BY CASE WHEN status='started' AND updated_at_ms >= ?1 THEN 0 ELSE 1 END, updated_at_ms DESC LIMIT 1"

// ProbeMiniMax reads MiniMax Code's runtime projection. Idle sessions without
// any usage row are not completions; a completion needs a usage timestamp at
// or before the session's update, both within one minute.
func ProbeMiniMax(path string, nowMS int64) Probe {
	connection, err := openSessionDatabase(path)
	if err != nil {
		return databaseQueryFailure(path, "", errors.New("MiniMax 会话库无法读取"))
	}
	if connection == nil {
		return Probe{}
	}
	defer connection.Close()

	ctx, cancel := context.WithTimeout(context.Background(), sessionDatabaseTimeout)
	defer cancel()
	var id, status string
	var updated int64
	var usage sql.NullInt64
	err = connection.QueryRowContext(ctx, miniMaxRowsSQL, nowMS-300_000).Scan(&id, &status, &updated, &usage)
	if errors.Is(err, sql.ErrNoRows) {
		return Probe{}
	}
	if err != nil {
		return Probe{Health: &ProbeHealth{Failure: "MiniMax 会话库结构与解析器不匹配", Path: path}}
	}
	age := nowMS - updated
	if age < 0 {
		return Probe{}
	}
	identity := fmt.Sprintf("minimax-%s-%d", id, updated)
	switch {
	case status == "started" && age <= 300_000:
		return Probe{Signal: &Signal{Kind: SignalActive, Fingerprint: fingerprint(path, identity)}}
	case status == "idle" && age <= 60_000 && usage.Valid && usage.Int64 <= updated && updated-usage.Int64 <= 60_000:
		return Probe{Signal: &Signal{Kind: SignalCompleted, Fingerprint: fingerprint(path, identity)}}
	default:
		return Probe{}
	}
}
