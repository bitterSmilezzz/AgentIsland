package tokens

import (
	"database/sql"
	"os"
	"time"

	"agentisland.local/core/internal/sqlitedsn"

	_ "modernc.org/sqlite"
)

// ScanDatabaseRows returns the recorded usage rows of a SQLite ledger so the
// collector can apply the same window rules as the JSONL sources. A failed
// query contributes no rows, even if it produced a prefix before failing.
func ScanDatabaseRows(path, schema string) []UsageLine {
	rows, _ := readDatabaseRows(path, schema)
	return rows
}

// A complete query can return zero rows. Keep that distinct from a failed
// query so a valid empty ZCode ledger still takes precedence over its mirror.
func readDatabaseRows(path, schema string) ([]UsageLine, bool) {
	if path == "" {
		return nil, false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	dsn, err := sqlitedsn.File(path, "mode=ro&_pragma=busy_timeout(1000)")
	if err != nil {
		return nil, false
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, false
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetConnMaxLifetime(time.Second)

	var query string
	switch schema {
	case "dim":
		net := "MAX(COALESCE(json_extract(usage,'$.promptTokens'),0)-COALESCE(json_extract(usage,'$.cacheReadTokens'),0),0)+COALESCE(json_extract(usage,'$.completionTokens'),0)"
		query = "SELECT CAST((julianday(createdAt)-2440587.5)*86400000+0.5 AS INTEGER),COALESCE(modelId,'unknown')," + net + ",COALESCE(cost,0) FROM usage_ledger"
	case "minimax":
		net := "MAX(COALESCE(input_tokens,0),0)+MAX(COALESCE(cache_write_tokens,0),0)+MAX(COALESCE(output_tokens,0),0)+MAX(COALESCE(reasoning_tokens,0),0)"
		query = "SELECT ts,COALESCE(model,'unknown')," + net + ",MAX(COALESCE(cost_usd,0),0) FROM local_runtime_token_usage"
	case "opencode":
		table, err := openCodeMessageTable(db)
		if err != nil {
			return nil, false
		}
		net := "COALESCE(json_extract(data,'$.tokens.input'),0)+COALESCE(json_extract(data,'$.tokens.output'),0)+COALESCE(json_extract(data,'$.tokens.reasoning'),0)+COALESCE(json_extract(data,'$.tokens.cache.write'),0)"
		query = "SELECT time_created,COALESCE(json_extract(data,'$.modelID'),'unknown')," + net + ",COALESCE(json_extract(data,'$.cost'),0) FROM " + table + " WHERE json_extract(data,'$.role')='assistant'"
	case "zcode":
		net := "MAX(COALESCE(json_extract(data,'$.tokens.input'),0)-MAX(COALESCE(json_extract(data,'$.tokens.cache.read'),0),0),0)+MAX(COALESCE(json_extract(data,'$.tokens.output'),0),0)"
		query = "SELECT time_created,COALESCE(json_extract(data,'$.modelID'),json_extract(data,'$.modelId'),'unknown')," + net + ",MAX(COALESCE(json_extract(data,'$.cost'),0),0) FROM message WHERE json_valid(data) AND json_extract(data,'$.role')='assistant'"
	default:
		return nil, false
	}
	rows, err := db.Query(query)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	var result []UsageLine
	for rows.Next() {
		var stamp sql.NullInt64
		var model sql.NullString
		var tokens sql.NullFloat64
		var cost sql.NullFloat64
		if err := rows.Scan(&stamp, &model, &tokens, &cost); err != nil {
			return nil, false
		}
		name := model.String
		if name == "" {
			name = "unknown"
		}
		result = append(result, UsageLine{
			Tokens:        int64(tokens.Float64),
			Cost:          cost.Float64,
			CostEstimated: false,
			Model:         name,
			TSMS:          stamp.Int64,
		})
	}
	if rows.Err() != nil {
		return nil, false
	}
	return result, true
}
