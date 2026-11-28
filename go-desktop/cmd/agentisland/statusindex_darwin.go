package main

import (
	"path/filepath"
	"time"

	"agentisland.local/core/sessionprobe"
)

const (
	zcodeStatusQuery     = "SELECT task_id, task_status, updated_at, workspace_key FROM tasks WHERE deleted = 0 AND archived = 0 ORDER BY updated_at DESC LIMIT 1"
	workBuddyStatusQuery = "SELECT id, status, updated_at FROM sessions WHERE deleted_at IS NULL ORDER BY updated_at DESC LIMIT 1"
)

func statusIndexQuery(agentID string) string {
	switch agentID {
	case "zcode":
		return zcodeStatusQuery
	case "workbuddy", "workbuddy-ai":
		return workBuddyStatusQuery
	}
	return ""
}

func statusIndexPath(agentHome, agentID string) string {
	if agentHome == "" {
		return ""
	}
	switch agentID {
	case "zcode":
		return filepath.Join(agentHome, ".zcode", "v2", "tasks-index.sqlite")
	case "workbuddy":
		return filepath.Join(agentHome, ".workbuddy", "workbuddy.db")
	case "workbuddy-ai":
		return filepath.Join(agentHome, ".workbuddy-ai", "workbuddy.db")
	}
	return ""
}

func sampleStatusIndex(now time.Time, agentHome, agentID string) (sessionprobe.Probe, int64) {
	path := statusIndexPath(agentHome, agentID)
	query := statusIndexQuery(agentID)
	if path == "" || query == "" {
		return sessionprobe.Probe{}, 0
	}
	return sampleSessionDatabase(now, path, func(age time.Duration) sessionprobe.Probe {
		return sessionprobe.ProbeStatusIndex(path, query, age, now.UnixMilli())
	})
}
