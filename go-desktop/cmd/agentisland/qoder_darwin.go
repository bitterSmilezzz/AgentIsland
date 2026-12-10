package main

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"agentisland.local/core/sessionprobe"
	"golang.org/x/sys/unix"
)

const (
	qoderTailBytes    = 8 * 1024 * 1024
	qoderTailLines    = 600
	qoderCandidateCap = 16
	qoderProjectDepth = 4
	qoderHealthWindow = 5 * time.Minute
)

type qoderTranscript struct {
	paths []string
	files map[string]qoderEntry
}

type qoderEntry struct {
	file  os.FileInfo
	probe sessionprobe.Probe
}

type qoderCandidate struct {
	path string
	file os.FileInfo
}

func compareQoderCandidates(a, b qoderCandidate) int {
	if order := b.file.ModTime().Compare(a.file.ModTime()); order != 0 {
		return order
	}
	return strings.Compare(a.path, b.path)
}

func qoderPaths(agentHome string) []string {
	if agentHome == "" {
		return nil
	}
	root := filepath.Join(agentHome, ".qoder", "projects")
	found := make([]qoderCandidate, 0, qoderCandidateCap+1)
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || path == root {
			return nil
		}
		if entry.IsDir() && strings.Count(path[len(root):], string(filepath.Separator)) >= qoderProjectDepth {
			return filepath.SkipDir
		}
		if !entry.Type().IsRegular() || !strings.EqualFold(filepath.Ext(entry.Name()), ".jsonl") {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		item := qoderCandidate{path: path, file: info}
		index, _ := slices.BinarySearchFunc(found, item, compareQoderCandidates)
		if index < qoderCandidateCap {
			found = slices.Insert(found, index, item)
			if len(found) > qoderCandidateCap {
				found[qoderCandidateCap] = qoderCandidate{}
				found = found[:qoderCandidateCap]
			}
		}
		return nil
	})
	paths := make([]string, 0, len(found))
	for _, item := range found {
		paths = append(paths, item.path)
	}
	return paths
}

func (source *qoderTranscript) sample(now time.Time) (sessionprobe.Probe, int64) {
	if source.files == nil {
		source.files = map[string]qoderEntry{}
	}
	var candidates [qoderCandidateCap]qoderCandidate
	current := candidates[:0]
	var failure *sessionprobe.ProbeHealth
	for _, path := range source.paths {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			delete(source.files, path)
			if failure == nil {
				failure = &sessionprobe.ProbeHealth{Failure: "会话文件无法读取", Path: path, ObservedAt: now.UnixMilli()}
			}
			continue
		}
		current = append(current, qoderCandidate{path: path, file: info})
	}
	slices.SortFunc(current, compareQoderCandidates)
	for _, candidate := range current {
		path, info := candidate.path, candidate.file
		entry, cached := source.files[path]
		if !cached || !sameQoderFile(info, entry.file) {
			lines, ok := qoderTail(path, info)
			if !ok {
				delete(source.files, path)
				if failure == nil {
					failure = &sessionprobe.ProbeHealth{Failure: "会话文件无法读取", Path: path, ObservedAt: now.UnixMilli()}
				}
				continue
			}
			entry = qoderEntry{file: info, probe: sessionprobe.ProbeQoder(lines, path)}
			source.files[path] = entry
		}
		probe := entry.probe
		age := now.Sub(info.ModTime())
		if age < 0 {
			// A timestamp ahead of the clock means the wall clock moved
			// backwards: no freshness can be claimed from it.
			continue
		}
		if probe.Signal != nil && probe.Signal.Kind == sessionprobe.SignalCompleted && age > sessionprobe.QoderCompletionWindow {
			probe.Signal = nil
		}
		if probe.Signal != nil {
			return probe, info.ModTime().UnixMilli()
		}
	}
	probe := sessionprobe.Probe{Health: failure}
	if failure != nil {
		return probe, 0
	}
	if len(current) > 0 {
		return probe, current[0].file.ModTime().UnixMilli()
	}
	return probe, 0
}

func qoderHealthActive(now time.Time, health *sessionprobe.ProbeHealth) bool {
	return health != nil && now.UnixMilli()-health.ObservedAt <= qoderHealthWindow.Milliseconds()
}

func sameQoderFile(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func qoderTail(path string, expected os.FileInfo) ([]string, bool) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, false
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !sameQoderFile(info, expected) {
		return nil, false
	}
	start := max(0, info.Size()-qoderTailBytes)
	body, err := io.ReadAll(io.NewSectionReader(file, start, qoderTailBytes))
	if err != nil {
		return nil, false
	}
	named, err := os.Lstat(path)
	if err != nil || !sameQoderFile(info, named) {
		return nil, false
	}
	text := string(body)
	if start > 0 {
		_, tail, _ := strings.Cut(text, "\n")
		text = tail
	}
	if !utf8.ValidString(text) {
		return nil, false
	}
	var lines []string
	for len(text) > 0 && len(lines) < qoderTailLines {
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
