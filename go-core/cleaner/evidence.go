package cleaner

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"time"
)

// SessionActivity is the result of checking a profile's session files. The
// zero value covers missing sources, incomplete reads and future timestamps.
type SessionActivity uint8

const (
	ActivityUnknown SessionActivity = iota
	ActivityInactive
	ActivityRecent
)

const evidenceMaxDepth = 4 // Codex sessions/<year>/<month>/<day>/<rollout>.

// ObserveSessionActivity reads only file metadata from platform-provided roots.
// A readable directory is required to make an inactivity observation. Optional
// roots that do not exist are skipped. A read error or a future session stamp
// leaves the observation incomplete unless another file establishes activity.
func ObserveSessionActivity(roots []string, now time.Time) SessionActivity {
	return observeSessionActivity(roots, now, nil)
}

// observeSessionActivity is the scan with an optional counter, so a test can prove
// the walk stops at the first fresh file instead of merely producing the right
// answer. Without that, an implementation that walked the whole tree and then
// returned "recent" would pass every other case while making a read-only command
// expensive on exactly the machines this rule cares about: one agent's brain
// directory can hold tens of thousands of files.
func observeSessionActivity(roots []string, now time.Time, visited *int) SessionActivity {
	seen, complete := false, true
	for _, root := range roots {
		if root == "" {
			continue
		}
		root = filepath.Clean(root)
		recent := false
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				if path != root || !errors.Is(err, fs.ErrNotExist) {
					complete = false
				}
				return nil
			}
			if path == root {
				if !entry.IsDir() {
					complete = false
					return fs.SkipAll
				}
				seen = true
				return nil
			}
			if entry.IsDir() {
				switch entry.Name() {
				case "node_modules", ".git", "Cache", "CachedData", "GPUCache", "logs", "Code Cache":
					return fs.SkipDir
				}
				rel, err := filepath.Rel(root, path)
				if err != nil {
					complete = false
					return fs.SkipDir
				}
				if strings.Count(rel, string(filepath.Separator))+1 >= evidenceMaxDepth {
					return fs.SkipDir
				}
				return nil
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			if visited != nil {
				*visited++
			}
			switch strings.ToLower(filepath.Ext(entry.Name())) {
			case ".jsonl", ".json", ".db", ".sqlite", ".log":
			default:
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				complete = false
				return nil
			}
			age := now.Sub(info.ModTime())
			if age < 0 {
				complete = false
				return nil
			}
			if age <= time.Duration(OrphanEvidenceWindowMS)*time.Millisecond {
				recent = true
				return fs.SkipAll
			}
			return nil
		})
		if recent {
			return ActivityRecent
		}
		if err != nil {
			complete = false
		}
	}
	if seen && complete {
		return ActivityInactive
	}
	return ActivityUnknown
}
