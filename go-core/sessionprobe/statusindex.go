package sessionprobe

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
	"unicode"
)

const (
	statusIndexCompletedWindow = 15 * time.Minute
	millisEpochFloor           = 10_000_000_000
)

var statusRequestWords = []string{
	"approvalrequest", "approvalrequested", "permissionrequest", "permissionrequested",
	"confirmationrequest", "requiresconfirmation", "needsconfirmation",
	"pendingapproval", "awaitingapproval", "awaitinguserinput", "waitingforuser",
	"waitingforuserinput", "userinputrequest", "elicitation", "approvalasked",
}

var statusCompletedWords = []string{"completed", "complete", "done", "succeeded", "success"}

// NormalizeStatus keeps only lowercase letters and digits so Awaiting Approval,
// awaiting_approval and AWAITINGAPPROVAL are the same word.
func NormalizeStatus(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, value)
}

func statusWordIn(words []string, value string) bool {
	for _, word := range words {
		if word == value {
			return true
		}
	}
	return false
}

// ProbeStatusIndex reads a profile-declared status query. The query returns
// (id, status, timestamp[, scope]); rows are the latest session first.
func ProbeStatusIndex(path, query string, age time.Duration, nowMS int64) Probe {
	if age > sessionDatabaseMaxAge {
		return Probe{}
	}
	if strings.TrimSpace(query) == "" {
		return Probe{Health: &ProbeHealth{Failure: "档案声明了 statusIndex 方言却没给 status_sql", Path: path}}
	}
	connection, err := openSessionDatabase(path)
	if err != nil {
		return databaseQueryFailure(path, query, err)
	}
	if connection == nil {
		return Probe{}
	}
	defer connection.Close()

	ctx, cancel := context.WithTimeout(context.Background(), sessionDatabaseTimeout)
	defer cancel()
	rows, err := connection.QueryContext(ctx, query)
	if err != nil {
		return databaseQueryFailure(path, query, err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return databaseQueryFailure(path, query, err)
	}
	if len(columns) != 3 && len(columns) != 4 {
		return Probe{Health: &ProbeHealth{Failure: fmt.Sprintf("状态索引查询返回 %d 列，期望 3 或 4 列 · 查询：%s", len(columns), query), Path: path}}
	}
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return databaseQueryFailure(path, query, err)
		}
		return Probe{}
	}
	var id, status, scope sql.NullString
	var raw sql.NullFloat64
	values := []any{&id, &status, &raw}
	if len(columns) == 4 {
		values = append(values, &scope)
	}
	if err := rows.Scan(values...); err != nil {
		return Probe{Health: &ProbeHealth{Failure: "状态索引行解析失败：" + err.Error() + " · 查询：" + query, Path: path}}
	}
	if err := rows.Err(); err != nil {
		return databaseQueryFailure(path, query, err)
	}

	epoch := raw.Float64
	if epoch > millisEpochFloor {
		epoch /= 1000
	}
	ageSeconds := age.Seconds()
	if epoch > 0 {
		ageSeconds = float64(nowMS)/1000 - epoch
		if ageSeconds < 0 {
			ageSeconds = 0
		}
	}
	identity := id.String
	if identity == "" {
		identity = path
	}
	normalized := NormalizeStatus(status.String)
	switch {
	case statusWordIn(statusRequestWords, normalized):
		message := "等待你选择或确认"
		if strings.Contains(normalized, "approval") || strings.Contains(normalized, "permission") || strings.Contains(normalized, "confirm") {
			message = "等待你批准操作"
		}
		return Probe{Signal: &Signal{Kind: SignalAttention, Fingerprint: fingerprint(path, identity), Message: message}}
	case statusWordIn(statusCompletedWords, normalized) && ageSeconds <= statusIndexCompletedWindow.Seconds():
		return Probe{Signal: &Signal{Kind: SignalCompleted, Fingerprint: fingerprint(path, identity)}}
	default:
		return Probe{}
	}
}
