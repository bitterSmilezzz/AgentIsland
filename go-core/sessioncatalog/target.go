package sessioncatalog

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"agentisland.local/core/agents"
	"agentisland.local/core/tasks"
)

// Target revalidates the observed file and directories before returning a
// server-owned navigation target. Appending to the same session is allowed.
func (s *Store) Target(generation string, source tasks.Source) (agents.Target, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.generation == "" || generation != s.generation {
		return agents.Target{}, errors.New("目录已更新，请重新读取")
	}
	entry, ok := s.entries[source.SessionID]
	if !ok || !sameSource(entry.item.Source, source) {
		return agents.Target{}, errors.New("会话来源不在当前目录")
	}
	changed := errors.New("会话文件已变化，请重新读取目录")
	if !sameDirectories(entry.root, entry.path, entry.directories) {
		return agents.Target{}, changed
	}
	file, err := openNoFollow(entry.path)
	if err != nil {
		return agents.Target{}, errors.New("会话文件已不可读，请重新读取目录")
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil {
		return agents.Target{}, errors.New("会话文件不可读")
	}
	if !os.SameFile(entry.file, actual) {
		return agents.Target{}, changed
	}
	identifier, err := recordHeader(file, source.AgentID)
	if err != nil || identifier != entry.item.Identifier || !sameDirectories(entry.root, entry.path, entry.directories) {
		return agents.Target{}, changed
	}
	return entry.item.Target, nil
}

func sameSource(a, b tasks.Source) bool {
	if a.AgentID != b.AgentID || a.SessionID != b.SessionID {
		return false
	}
	if a.ThreadID == nil || b.ThreadID == nil {
		return a.ThreadID == nil && b.ThreadID == nil
	}
	return *a.ThreadID == *b.ThreadID
}

func directoryChain(root, path string) ([]os.FileInfo, error) {
	relative, err := filepath.Rel(root, filepath.Dir(path))
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return nil, errors.New("会话目录不可读")
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return nil, errors.New("会话目录不可读")
	}
	directories := []os.FileInfo{info}
	if relative == "." {
		return directories, nil
	}
	current := root
	for part := range strings.SplitSeq(relative, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil || !info.IsDir() {
			return nil, errors.New("会话目录不可读")
		}
		directories = append(directories, info)
	}
	return directories, nil
}

func sameDirectories(root, path string, expected []os.FileInfo) bool {
	current, err := directoryChain(root, path)
	if err != nil || len(current) != len(expected) {
		return false
	}
	for index, info := range current {
		if !os.SameFile(info, expected[index]) {
			return false
		}
	}
	return true
}
