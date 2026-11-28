package main

import (
	"path/filepath"
	"time"

	"agentisland.local/core/sessionprobe"
)

func sampleOpenCode(now time.Time, agentHome, agentID string) (sessionprobe.Probe, int64) {
	if agentHome == "" {
		return sessionprobe.Probe{}, 0
	}
	path := filepath.Join(agentHome, ".local", "share", agentID, agentID+".db")
	return sampleSessionDatabase(now, path, func(age time.Duration) sessionprobe.Probe {
		return sessionprobe.ProbeOpenCode(path, age, now.UnixMilli())
	})
}
