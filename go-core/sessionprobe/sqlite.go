package sessionprobe

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

const (
	sessionDatabaseTimeout = time.Second
	sessionDatabaseMaxAge  = 24 * time.Hour
)

func openSessionDatabase(path string) (*sql.DB, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// Live read-only connections can see committed WAL frames.
	uri := url.URL{Scheme: "file", Path: absolute, RawQuery: "mode=ro&_pragma=busy_timeout(1000)"}
	return sql.Open("sqlite", uri.String())
}

func databaseQueryFailure(path, query string, err error) Probe {
	detail := "会话库查询失败：" + err.Error()
	if query != "" {
		detail += " · 查询：" + query
	}
	return Probe{Health: &ProbeHealth{Failure: detail, Path: path}}
}
