package sessionprobe

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const openCodeTableQuery = "SELECT name FROM sqlite_master WHERE type = 'table' AND name IN ('session_message', 'message', 'session_v2', 'session')"

// ProbeOpenCode reads the newest message in the latest updated session. OpenCode
// and Xiaomi MiMo share this database format.
func ProbeOpenCode(path string, age time.Duration, nowMS int64) Probe {
	if age > sessionDatabaseMaxAge {
		return Probe{}
	}
	connection, err := openSessionDatabase(path)
	if err != nil {
		return databaseQueryFailure(path, "", err)
	}
	if connection == nil {
		return Probe{}
	}
	defer connection.Close()

	ctx, cancel := context.WithTimeout(context.Background(), sessionDatabaseTimeout)
	defer cancel()
	messageTable, sessionTable, err := openCodeTables(ctx, connection)
	if err != nil {
		return databaseQueryFailure(path, openCodeTableQuery, err)
	}
	if messageTable == "" || sessionTable == "" {
		return databaseQueryFailure(path, "", errors.New("缺少 OpenCode 消息表或会话表"))
	}

	// Match the Rust reader's eight-row search for a nonempty text id and body.
	// Table names are selected only from known literals in openCodeTables.
	query := fmt.Sprintf(`SELECT id, data FROM (
		SELECT rowid, id, data FROM %s
		WHERE session_id = (SELECT id FROM %s ORDER BY time_updated DESC LIMIT 1)
		ORDER BY rowid DESC LIMIT 8
	) WHERE typeof(id) = 'text' AND id <> '' AND typeof(data) = 'text' AND data <> ''
	ORDER BY rowid DESC LIMIT 1`, messageTable, sessionTable)
	var id, body string
	err = connection.QueryRowContext(ctx, query).Scan(&id, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return Probe{}
	}
	if err != nil {
		return databaseQueryFailure(path, query, err)
	}
	return Probe{Signal: openCodeSignal(path+"-msg-"+id, body, nowMS)}
}

func openCodeTables(ctx context.Context, connection *sql.DB) (string, string, error) {
	rows, err := connection.QueryContext(ctx, openCodeTableQuery)
	if err != nil {
		return "", "", err
	}
	defer rows.Close()
	var message, session string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return "", "", err
		}
		switch name {
		case "session_message":
			message = "session_message"
		case "message":
			if message == "" {
				message = "message"
			}
		case "session_v2":
			session = "session_v2"
		case "session":
			if session == "" {
				session = "session"
			}
		}
	}
	return message, session, rows.Err()
}

func openCodeSignal(identity, body string, nowMS int64) *Signal {
	var row struct {
		Role string                     `json:"role"`
		Time map[string]json.RawMessage `json:"time"`
	}
	if json.Unmarshal([]byte(body), &row) != nil {
		return nil
	}
	fresh := func(stamp int64, window time.Duration) bool {
		return stamp <= nowMS && uint64(nowMS)-uint64(stamp) <= uint64(window.Milliseconds())
	}
	var message string
	switch row.Role {
	case "assistant":
		var completed *int64
		if err := json.Unmarshal(row.Time["completed"], &completed); err == nil && completed != nil {
			if fresh(*completed, 15*time.Minute) {
				return &Signal{Kind: SignalCompleted, Fingerprint: identity}
			}
			return nil
		}
		message = "正在生成回复"
	case "user":
		message = "思考规划中"
	default:
		return nil
	}
	var created *int64
	if err := json.Unmarshal(row.Time["created"], &created); err == nil && created != nil && fresh(*created, 5*time.Minute) {
		return &Signal{Kind: SignalActive, Fingerprint: identity, Message: message}
	}
	return nil
}
