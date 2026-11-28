package main

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"agentisland.local/core/sessionprobe"
)

func dimDatabasePath(agentHome string) string {
	if agentHome == "" {
		return ""
	}
	return filepath.Join(agentHome, ".dimcode", "v2", "dimcode.sqlite")
}

func sampleDim(now time.Time, agentHome string) (sessionprobe.Probe, int64) {
	path := dimDatabasePath(agentHome)
	return sampleSessionDatabase(now, path, func(age time.Duration) sessionprobe.Probe {
		return sessionprobe.ProbeDim(path, age)
	})
}

func sampleSessionDatabase(now time.Time, path string, read func(time.Duration) sessionprobe.Probe) (sessionprobe.Probe, int64) {
	if path == "" {
		return sessionprobe.Probe{}, 0
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
		return sessionprobe.Probe{}, 0
	}
	if err != nil {
		return sessionprobe.Probe{Health: &sessionprobe.ProbeHealth{
			Failure: "会话库无法读取", Path: path, ObservedAt: now.UnixMilli(),
		}}, 0
	}
	modified := info.ModTime()
	if wal, err := os.Lstat(path + "-wal"); err == nil && wal.Mode().IsRegular() && wal.Size() > 0 && wal.ModTime().After(modified) {
		modified = wal.ModTime()
	}
	// Re-read the latest row on each sample, including when only the WAL changes.
	probe := read(now.Sub(modified))
	if probe.Health != nil {
		probe.Health.ObservedAt = now.UnixMilli()
		return probe, 0
	}
	return probe, modified.UnixMilli()
}
