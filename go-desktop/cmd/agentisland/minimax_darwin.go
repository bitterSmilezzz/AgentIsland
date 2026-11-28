package main

import (
	"os"
	"path/filepath"
	"time"

	"agentisland.local/core/sessionprobe"
)

func miniMaxDatabasePath(agentHome string) string {
	if agentHome == "" {
		return ""
	}
	return filepath.Join(agentHome, ".minimax", "v2", "sqlite", "runtime-state.sqlite")
}

func sampleMiniMax(now time.Time, agentHome string) (sessionprobe.Probe, int64) {
	path := miniMaxDatabasePath(agentHome)
	if path == "" {
		return sessionprobe.Probe{}, 0
	}
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return sessionprobe.Probe{}, 0
		}
		return sessionprobe.Probe{Health: &sessionprobe.ProbeHealth{
			Failure: "MiniMax 会话库无法读取", Path: path, ObservedAt: now.UnixMilli(),
		}}, 0
	}
	if !info.Mode().IsRegular() {
		return sessionprobe.Probe{}, 0
	}
	modified := info.ModTime()
	if wal, err := os.Lstat(path + "-wal"); err == nil && wal.Mode().IsRegular() && wal.Size() > 0 && wal.ModTime().After(modified) {
		modified = wal.ModTime()
	}
	probe := sessionprobe.ProbeMiniMax(path, now.UnixMilli())
	if probe.Health != nil {
		probe.Health.ObservedAt = now.UnixMilli()
		return probe, 0
	}
	return probe, modified.UnixMilli()
}
