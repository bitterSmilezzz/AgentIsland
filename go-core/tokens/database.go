package tokens

import (
	"database/sql"
	"errors"
	"os"
	"time"

	"agentisland.local/core/internal/sqlitedsn"

	_ "modernc.org/sqlite"
)

// ScanDatabase reads recorded usage from an agent's SQLite ledger. Unknown or
// unreadable schemas yield an empty report so a missing database is not mistaken
// for zero usage; callers merge it only when the report has data.
func ScanDatabase(path, schema string, nowMS int64) Report {
	return ScanDatabaseWindow(path, schema, nowMS, 24*3600*1000)
}

// ScanDatabaseWindow reads recorded usage inside the requested window.
func ScanDatabaseWindow(path, schema string, nowMS, windowMS int64) Report {
	report, _ := ReadDatabaseWindow(path, schema, nowMS, windowMS)
	return report
}

// ReadDatabaseWindow reports whether the usage totals could be read. A readable
// ledger with no usage in the window returns true and zero totals.
func ReadDatabaseWindow(path, schema string, nowMS, windowMS int64) (Report, bool) {
	report := Report{Models: map[string]ModelUsage{}}
	if path == "" {
		return report, false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return report, false
	}
	dsn, err := sqlitedsn.File(path, "mode=ro&_pragma=busy_timeout(1000)")
	if err != nil {
		return report, false
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return report, false
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetConnMaxLifetime(time.Second)

	cutoff := nowMS - windowMS
	var aggregate, models string
	switch schema {
	case "dim":
		net := "MAX(COALESCE(json_extract(usage,'$.promptTokens'),0)-COALESCE(json_extract(usage,'$.cacheReadTokens'),0),0)+COALESCE(json_extract(usage,'$.completionTokens'),0)"
		aggregate = "SELECT COALESCE(SUM(t),0),COALESCE(SUM(c),0),COALESCE(SUM(CASE WHEN createdAt>=?1 THEN t ELSE 0 END),0),COALESCE(SUM(CASE WHEN createdAt>=?1 THEN c ELSE 0 END),0) FROM (SELECT createdAt,COALESCE(cost,0) AS c," + net + " AS t FROM usage_ledger)"
		models = "SELECT modelId,COALESCE(SUM(" + net + "),0),COALESCE(SUM(cost),0) FROM usage_ledger GROUP BY modelId ORDER BY 2 DESC"
	case "minimax":
		net := "MAX(COALESCE(input_tokens,0),0)+MAX(COALESCE(cache_write_tokens,0),0)+MAX(COALESCE(output_tokens,0),0)+MAX(COALESCE(reasoning_tokens,0),0)"
		aggregate = "SELECT COALESCE(SUM(" + net + "),0),COALESCE(SUM(MAX(COALESCE(cost_usd,0),0)),0),COALESCE(SUM(CASE WHEN ts>=?1 THEN " + net + " ELSE 0 END),0),COALESCE(SUM(CASE WHEN ts>=?1 THEN MAX(COALESCE(cost_usd,0),0) ELSE 0 END),0) FROM local_runtime_token_usage"
		models = "SELECT COALESCE(model,'unknown'),COALESCE(SUM(" + net + "),0),COALESCE(SUM(MAX(COALESCE(cost_usd,0),0)),0) FROM local_runtime_token_usage GROUP BY 1 ORDER BY 2 DESC"
	case "opencode":
		table, err := openCodeMessageTable(db)
		if err != nil {
			return report, false
		}
		net := "COALESCE(json_extract(data,'$.tokens.input'),0)+COALESCE(json_extract(data,'$.tokens.output'),0)+COALESCE(json_extract(data,'$.tokens.reasoning'),0)+COALESCE(json_extract(data,'$.tokens.cache.write'),0)"
		aggregate = "SELECT COALESCE(SUM(t),0),COALESCE(SUM(c),0),COALESCE(SUM(CASE WHEN time_created>=?1 THEN t ELSE 0 END),0),COALESCE(SUM(CASE WHEN time_created>=?1 THEN c ELSE 0 END),0) FROM (SELECT time_created,COALESCE(json_extract(data,'$.cost'),0) AS c," + net + " AS t FROM " + table + " WHERE json_extract(data,'$.role')='assistant')"
		models = "SELECT json_extract(data,'$.modelID'),COALESCE(SUM(" + net + "),0),COALESCE(SUM(json_extract(data,'$.cost')),0) FROM " + table + " WHERE json_extract(data,'$.role')='assistant' GROUP BY 1 ORDER BY 2 DESC"
	case "zcode":
		net := "MAX(COALESCE(json_extract(data,'$.tokens.input'),0)-MAX(COALESCE(json_extract(data,'$.tokens.cache.read'),0),0),0)+MAX(COALESCE(json_extract(data,'$.tokens.output'),0),0)"
		aggregate = "SELECT COALESCE(SUM(t),0),COALESCE(SUM(c),0),COALESCE(SUM(CASE WHEN time_created>=?1 THEN t ELSE 0 END),0),COALESCE(SUM(CASE WHEN time_created>=?1 THEN c ELSE 0 END),0) FROM (SELECT time_created,MAX(COALESCE(json_extract(data,'$.cost'),0),0) AS c," + net + " AS t FROM message WHERE json_valid(data) AND json_extract(data,'$.role')='assistant')"
		models = "SELECT COALESCE(json_extract(data,'$.modelID'),json_extract(data,'$.modelId'),'unknown'),COALESCE(SUM(" + net + "),0),COALESCE(SUM(MAX(COALESCE(json_extract(data,'$.cost'),0),0)),0) FROM message WHERE json_valid(data) AND json_extract(data,'$.role')='assistant' GROUP BY 1 ORDER BY 2 DESC"
	default:
		return report, false
	}

	cutoffArg := any(cutoff)
	if schema == "dim" {
		cutoffArg = time.UnixMilli(cutoff).UTC().Format("2006-01-02T15:04:05.000Z")
	}
	var tokensTotal, tokens24, cost24, costTotal sql.NullFloat64
	if err := db.QueryRow(aggregate, cutoffArg).Scan(&tokensTotal, &costTotal, &tokens24, &cost24); err != nil {
		return report, false
	}
	report.TokensTotal = int64(tokensTotal.Float64)
	report.Tokens24h = int64(tokens24.Float64)
	report.CostTotal = costTotal.Float64
	report.Cost24h = cost24.Float64

	rows, err := db.Query(models)
	if err != nil {
		return report, true
	}
	defer rows.Close()
	for rows.Next() {
		var model sql.NullString
		var tokensValue, cost sql.NullFloat64
		if err := rows.Scan(&model, &tokensValue, &cost); err != nil {
			return report, true
		}
		name := model.String
		if name == "" {
			name = "unknown"
		}
		entry := report.Models[name]
		entry.Model = name
		entry.Tokens += int64(tokensValue.Float64)
		entry.Cost += cost.Float64
		report.Models[name] = entry
	}
	return report, true
}

func openCodeMessageTable(db *sql.DB) (string, error) {
	rows, err := db.Query("SELECT name FROM sqlite_master WHERE type='table' AND name IN ('session_message','message')")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	table := ""
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return "", err
		}
		if name == "session_message" {
			return "session_message", nil
		}
		if name == "message" {
			table = "message"
		}
	}
	if table == "" {
		return "", errors.New("no OpenCode message table")
	}
	return table, rows.Err()
}

// MergeReports adds two usage sources without duplicating model entries.
func MergeReports(left, right Report) Report {
	result := Report{Models: map[string]ModelUsage{}}
	for name, model := range left.Models {
		result.Models[name] = model
	}
	for name, model := range right.Models {
		entry := result.Models[name]
		entry.Model = name
		entry.Tokens += model.Tokens
		entry.Cost += model.Cost
		result.Models[name] = entry
	}
	result.Tokens24h = left.Tokens24h + right.Tokens24h
	result.TokensTotal = left.TokensTotal + right.TokensTotal
	result.Cost24h = left.Cost24h + right.Cost24h
	result.CostTotal = left.CostTotal + right.CostTotal
	result.CostEstimated = left.CostEstimated || right.CostEstimated
	return result
}
