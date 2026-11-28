package sessioncatalog

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"agentisland.local/core/agents"
	"agentisland.local/core/tasks"
)

const maxDepth = 4
const maxHeader = 2 * 1024 * 1024

// Item is one discoverable session file.
type Item struct {
	Source     tasks.Source  `json:"source"`
	Identifier string        `json:"identifier"`
	Name       string        `json:"name"`
	ModifiedMS *int64        `json:"modified_ms"`
	Archived   bool          `json:"archived"`
	Target     agents.Target `json:"target"`
}

// Gaps counts what could not be classified; unknown and zero stay distinct.
type Gaps struct {
	Unreadable      int `json:"unreadable"`
	Invalid         int `json:"invalid"`
	Compressed      int `json:"compressed"`
	DeepDirectories int `json:"deep_directories"`
	MissingRoots    int `json:"missing_roots"`
}

// Catalog is one bounded read of every configured session root.
type Catalog struct {
	Generation string `json:"generation"`
	Items      []Item `json:"items"`
	Gaps       Gaps   `json:"gaps"`
}

type entry struct {
	item        Item
	root        string
	path        string
	file        os.FileInfo
	directories []os.FileInfo
}

// Store retains the file identities behind the most recent catalog generation.
// It keeps paths private and replaces the previous generation on every read.
type Store struct {
	mu         sync.Mutex
	generation string
	entries    map[string]entry
}

type root struct {
	profile  agents.Profile
	path     string
	archived bool
}

// Roots derives the default session roots the Rust registry uses: Codex
// sessions plus its archive, and the Claude projects directory.
func Roots(codexHome, agentHome string) []root {
	var result []root
	if codexHome != "" {
		sessions := filepath.Join(codexHome, "sessions")
		result = append(result, root{profile: profileByID("codex"), path: sessions, archived: false})
		result = append(result, root{profile: profileByID("codex"), path: filepath.Join(codexHome, "archived_sessions"), archived: true})
	}
	if agentHome != "" {
		result = append(result, root{profile: profileByID("claude"), path: filepath.Join(agentHome, ".claude", "projects"), archived: false})
	}
	return result
}

func profileByID(id string) agents.Profile {
	for _, profile := range agents.Builtin() {
		if profile.ID == id {
			return profile
		}
	}
	return agents.Profile{ID: id, Name: id}
}

// Read walks every root without following links and classifies each file the
// way the Rust catalog does, counting what it refuses to guess.
func Read(roots []root) Catalog {
	return new(Store).Read(roots)
}

func (s *Store) Read(roots []root) Catalog {
	s.mu.Lock()
	defer s.mu.Unlock()
	gaps := Gaps{}
	entries := map[string]entry{}
	for _, item := range roots {
		info, err := os.Lstat(item.path)
		if errors.Is(err, os.ErrNotExist) {
			gaps.MissingRoots++
			continue
		}
		if err != nil || !info.IsDir() {
			gaps.Unreadable++
			continue
		}
		depth := maxDepth
		if item.profile.ID == "claude" {
			depth = 2
		}
		walk(item, item.path, info, 0, depth, &gaps, entries)
	}
	items := make([]Item, 0, len(entries))
	for _, entry := range entries {
		items = append(items, entry.item)
	}
	sort.Slice(items, func(i, j int) bool {
		left, right := items[i].ModifiedMS, items[j].ModifiedMS
		switch {
		case left == nil && right == nil:
			return items[i].Source.SessionID < items[j].Source.SessionID
		case left == nil:
			return false
		case right == nil:
			return true
		case *left != *right:
			return *left > *right
		default:
			return items[i].Source.SessionID < items[j].Source.SessionID
		}
	})
	s.generation, s.entries = newGeneration(), entries
	return Catalog{Generation: s.generation, Items: items, Gaps: gaps}
}

func walk(item root, path string, rootInfo os.FileInfo, currentDepth, limit int, gaps *Gaps, entries map[string]entry) {
	if currentDepth >= limit {
		return
	}
	entriesRead, err := os.ReadDir(path)
	if err != nil {
		gaps.Unreadable++
		return
	}
	for _, childEntry := range entriesRead {
		child := filepath.Join(path, childEntry.Name())
		if item.profile.ID == "claude" && currentDepth == 0 && childEntry.Type()&os.ModeSymlink != 0 {
			gaps.Unreadable++
			continue
		}
		if childEntry.IsDir() {
			if info, err := os.Lstat(child); err != nil || !info.IsDir() {
				gaps.Unreadable++
				continue
			}
			if currentDepth+1 == limit && item.profile.ID != "claude" {
				gaps.DeepDirectories++
				continue
			}
			walk(item, child, rootInfo, currentDepth+1, limit, gaps, entries)
			continue
		}
		classify(item, child, rootInfo, currentDepth+1, gaps, entries)
	}
}

func classify(item root, path string, rootInfo os.FileInfo, depth int, gaps *Gaps, entries map[string]entry) {
	name := filepath.Base(path)
	stem := strings.TrimSuffix(strings.TrimSuffix(name, ".jsonl.zst"), ".jsonl")
	claudeID := normalizeUUID(stem)
	if item.profile.ID == "claude" && (depth != 2 || claudeID == "") {
		return
	}
	if strings.HasSuffix(name, ".jsonl.zst") {
		gaps.Compressed++
		return
	}
	if filepath.Ext(name) != ".jsonl" {
		return
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		gaps.Unreadable++
		return
	}
	target := agents.Resolve(item.profile, &path)
	if !utf8.ValidString(path) || target == nil || (item.profile.ID == "codex" && !target.ExactSession) {
		gaps.Invalid++
		return
	}
	parents, err := directoryChain(item.path, path)
	if err != nil || !os.SameFile(rootInfo, parents[0]) {
		gaps.Unreadable++
		return
	}
	file, err := openNoFollow(path)
	if err != nil {
		gaps.Unreadable++
		return
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		gaps.Unreadable++
		return
	}
	identifier, err := recordHeader(file, item.profile.ID)
	if err != nil {
		if errors.Is(err, headerUnreadable) {
			gaps.Unreadable++
		} else {
			gaps.Invalid++
		}
		return
	}
	if item.profile.ID == "claude" {
		if claudeID != identifier {
			gaps.Invalid++
			return
		}
	} else if target.URL == nil || *target.URL != "codex://threads/"+identifier {
		gaps.Invalid++
		return
	}
	if !sameDirectories(item.path, path, parents) {
		gaps.Unreadable++
		return
	}
	var modified *int64
	if timestamp := opened.ModTime().UnixMilli(); timestamp >= 0 {
		modified = &timestamp
	}
	threadID := ""
	source := tasks.Source{AgentID: item.profile.ID, SessionID: hashString(path)}
	if item.profile.ID == "codex" {
		threadID = identifier
		source.ThreadID = &threadID
	}
	displayName := "Codex"
	if item.profile.ID == "claude" {
		displayName = "Claude Code"
	}
	entries[source.SessionID] = entry{
		item: Item{
			Source: source, Identifier: identifier, Name: displayName,
			ModifiedMS: modified, Archived: item.archived, Target: *target,
		},
		root: item.path, path: path, file: opened, directories: parents,
	}
}

var headerUnreadable = errors.New("unreadable")
var headerInvalid = errors.New("invalid")

func recordHeader(file *os.File, agent string) (string, error) {
	reader := io.LimitReader(file, maxHeader+1)
	if agent == "claude" {
		return claudeHeader(reader)
	}
	return sessionHeader(reader)
}

func hashString(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func normalizeUUID(text string) string {
	switch {
	case len(text) == 38 && text[0] == '{' && text[37] == '}':
		text = text[1:37]
	case len(text) == 45 && strings.HasPrefix(text, "urn:uuid:"):
		text = text[9:]
	}
	if len(text) == 36 {
		if text[8] != '-' || text[13] != '-' || text[18] != '-' || text[23] != '-' {
			return ""
		}
		text = strings.ReplaceAll(text, "-", "")
	}
	var decoded [16]byte
	if len(text) != hex.EncodedLen(len(decoded)) {
		return ""
	}
	if _, err := hex.Decode(decoded[:], []byte(text)); err != nil {
		return ""
	}
	return formatUUID(decoded)
}

func formatUUID(id [16]byte) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func sessionHeader(reader io.Reader) (string, error) {
	buffered := bufio.NewReader(reader)
	line, err := buffered.ReadBytes('\n')
	if err != nil && err != io.EOF {
		return "", headerUnreadable
	}
	if len(line) > maxHeader {
		return "", headerInvalid
	}
	var payload struct {
		Kind    string `json:"type"`
		Payload struct {
			ID string `json:"id"`
		} `json:"payload"`
	}
	if !utf8.Valid(line) || json.Unmarshal(line, &payload) != nil || payload.Kind != "session_meta" {
		return "", headerInvalid
	}
	if id := normalizeUUID(payload.Payload.ID); id != "" {
		return id, nil
	}
	return "", headerInvalid
}

func claudeHeader(reader io.Reader) (string, error) {
	buffered := bufio.NewReader(reader)
	consumed := 0
	for attempt := 0; attempt < 64; attempt++ {
		line, err := buffered.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return "", headerUnreadable
		}
		if len(line) == 0 {
			return "", headerInvalid
		}
		consumed += len(line)
		if consumed > maxHeader {
			return "", headerInvalid
		}
		var record struct {
			Kind      *string `json:"type"`
			SessionID *string `json:"sessionId"`
			Sidechain *bool   `json:"isSidechain"`
			UUID      *string `json:"uuid"`
		}
		if !utf8.Valid(line) || json.Unmarshal(line, &record) != nil {
			continue
		}
		if record.Kind == nil || (*record.Kind != "user" && *record.Kind != "assistant") || record.Sidechain == nil || *record.Sidechain {
			continue
		}
		if record.UUID == nil || normalizeUUID(*record.UUID) == "" || record.SessionID == nil {
			return "", headerInvalid
		}
		if id := normalizeUUID(*record.SessionID); id != "" {
			return id, nil
		}
		return "", headerInvalid
	}
	return "", headerInvalid
}

func newGeneration() string {
	var id [16]byte
	rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return formatUUID(id)
}
