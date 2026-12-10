package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentisland.local/core/sessionprobe"
	"golang.org/x/sys/unix"
)

const dshMaxBytes = 2 * 1024 * 1024

type dshTranscript struct {
	path string
	file os.FileInfo
	data []byte
	bad  bool
}

func latestDSHFile(agentHome string) (string, int64) {
	if agentHome == "" {
		return "", 0
	}
	roots := []string{
		filepath.Join(agentHome, ".dsh", "sessions"),
		filepath.Join(agentHome, ".dsh", "storages", "session_projcache", "sessions"),
	}
	var newest string
	var newestMod int64
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil || path == root || entry.IsDir() {
				return nil
			}
			if !entry.Type().IsRegular() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
				return nil
			}
			info, err := entry.Info()
			if err == nil && info.ModTime().UnixMilli() > newestMod {
				newest, newestMod = path, info.ModTime().UnixMilli()
			}
			return nil
		})
	}
	return newest, newestMod
}

func (source *dshTranscript) sample(now time.Time) (sessionprobe.Probe, int64) {
	if source.path == "" {
		return sessionprobe.Probe{}, 0
	}
	info, err := os.Lstat(source.path)
	if err != nil || !info.Mode().IsRegular() {
		source.file, source.data, source.bad = nil, nil, false
		return sessionprobe.Probe{}, 0
	}
	if source.file == nil || !os.SameFile(info, source.file) || info.Size() != source.file.Size() || !info.ModTime().Equal(source.file.ModTime()) {
		fd, err := unix.Open(source.path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err != nil {
			source.file, source.data, source.bad = nil, nil, true
			return sessionprobe.Probe{Health: &sessionprobe.ProbeHealth{Failure: "会话文件无法读取", Path: source.path, ObservedAt: now.UnixMilli()}}, 0
		}
		file := os.NewFile(uintptr(fd), source.path)
		opened, statErr := file.Stat()
		if statErr != nil || !opened.Mode().IsRegular() || !os.SameFile(opened, info) || opened.Size() > dshMaxBytes {
			file.Close()
			source.file, source.data, source.bad = nil, nil, true
			return sessionprobe.Probe{Health: &sessionprobe.ProbeHealth{Failure: "会话文件无法安全读取", Path: source.path, ObservedAt: now.UnixMilli()}}, 0
		}
		body, readErr := io.ReadAll(io.LimitReader(file, dshMaxBytes+1))
		file.Close()
		if readErr != nil || len(body) > dshMaxBytes {
			source.file, source.data, source.bad = nil, nil, true
			return sessionprobe.Probe{Health: &sessionprobe.ProbeHealth{Failure: "会话文件无法读取", Path: source.path, ObservedAt: now.UnixMilli()}}, 0
		}
		source.file, source.data, source.bad = info, body, false
	}
	// A timestamp ahead of the clock means the wall clock moved backwards
	// since this cache was written, not that the session is fresher than it
	// looks. Clamping to zero would report a long-finished run as actively
	// running-and inflating work time; a future stamp is treated as unknown age
	// so the projection cannot claim freshness it never observed.
	age := now.Sub(info.ModTime())
	if age < 0 {
		return sessionprobe.Probe{}, info.ModTime().UnixMilli()
	}
	probe := sessionprobe.ProbeDSH(source.data, source.path, age)
	return probe, info.ModTime().UnixMilli()
}
