package main

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"agentisland.local/core/sessionprobe"
	"golang.org/x/sys/unix"
)

const (
	antigravityTailBytes = 8 * 1024 * 1024
	antigravityTailLines = 600
)

type antigravityTranscript struct {
	paths []string
	files map[string]*antigravityEntry
}

type antigravityEntry struct {
	file  os.FileInfo
	probe sessionprobe.Probe
}

func antigravityPaths(agentHome string) []string {
	if agentHome == "" {
		return nil
	}
	root := filepath.Join(agentHome, ".gemini", "antigravity", "brain")
	type candidate struct {
		path string
		mod  time.Time
	}
	var found []candidate
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || path == root {
			return nil
		}
		if entry.IsDir() && strings.Contains(path, string(filepath.Separator)+"logs"+string(filepath.Separator)) {
			return filepath.SkipDir
		}
		if !entry.Type().IsRegular() || !strings.EqualFold(filepath.Base(path), "transcript.jsonl") {
			return nil
		}
		info, statErr := entry.Info()
		if statErr == nil {
			found = append(found, candidate{path: path, mod: info.ModTime()})
		}
		return nil
	})
	slices.SortFunc(found, func(a, b candidate) int {
		if order := b.mod.Compare(a.mod); order != 0 {
			return order
		}
		return strings.Compare(a.path, b.path)
	})
	paths := make([]string, 0, len(found))
	for _, item := range found {
		paths = append(paths, item.path)
	}
	return paths
}

func (source *antigravityTranscript) sample(now time.Time) (sessionprobe.Probe, int64) {
	if source.files == nil {
		source.files = map[string]*antigravityEntry{}
	}
	latest := int64(0)
	for _, path := range source.paths {
		entry := source.files[path]
		if entry == nil {
			entry = &antigravityEntry{}
			source.files[path] = entry
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			entry.file, entry.probe = nil, sessionprobe.Probe{}
			continue
		}
		if info.ModTime().UnixMilli() > latest {
			latest = info.ModTime().UnixMilli()
		}
		if entry.file == nil || !os.SameFile(info, entry.file) || info.Size() != entry.file.Size() || !info.ModTime().Equal(entry.file.ModTime()) {
			lines, ok := antigravityTail(path, info)
			if !ok {
				entry.file, entry.probe = nil, sessionprobe.Probe{}
				continue
			}
			// A timestamp ahead of the clock means the wall clock moved backwards,
			// not that the transcript is fresher than it looks. Clamping to zero
			// would report a finished task as running; that age is treated as
			// unknown so no freshness is claimed.
			age := now.Sub(info.ModTime())
			if age < 0 {
				source.files[path] = &antigravityEntry{}
				continue
			}
			entry.file, entry.probe = info, sessionprobe.ProbeAntigravity(lines, path, age)
		}
		probe := entry.probe
		if probe.Signal != nil {
			age := now.Sub(info.ModTime())
			switch probe.Signal.Kind {
			case sessionprobe.SignalActive:
				if age > sessionprobe.AntigravityActiveWindow {
					probe.Signal = nil
				}
			case sessionprobe.SignalCompleted:
				if age > sessionprobe.AntigravityCompletedWindow {
					probe.Signal = nil
				}
			}
		}
		if probe.Signal != nil {
			return probe, info.ModTime().UnixMilli()
		}
	}
	return sessionprobe.Probe{}, latest
}

func antigravityTail(path string, expected os.FileInfo) ([]string, bool) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, false
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, expected) {
		return nil, false
	}
	start := max(0, info.Size()-antigravityTailBytes)
	body, err := io.ReadAll(io.NewSectionReader(file, start, antigravityTailBytes))
	if err != nil {
		return nil, false
	}
	text := string(body)
	if start > 0 {
		_, tail, _ := strings.Cut(text, "\n")
		text = tail
	}
	var lines []string
	for len(text) > 0 && len(lines) < antigravityTailLines {
		index := strings.LastIndexByte(text, '\n')
		if line := strings.TrimSpace(text[index+1:]); line != "" {
			lines = append(lines, line)
		}
		if index < 0 {
			break
		}
		text = text[:index]
	}
	slices.Reverse(lines)
	return lines, true
}
