package skillspackage

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"sort"
	"strings"
	"sync"
)

const (
	// MaxSkills matches the Rust source inventory cap.
	MaxSkills  = 200
	ToolCodex  = Tool("codex")
	ToolClaude = Tool("claude")
)

type Tool string

func (t Tool) directory() string {
	if t == ToolClaude {
		return ".claude"
	}
	return ".agents"
}

func (t Tool) label() string {
	if t == ToolClaude {
		return "Claude Code"
	}
	return "Codex"
}

func (t Tool) permits(name string) bool {
	if !safeName(name) {
		return false
	}
	return !(t == ToolClaude && (name == "synced" || name == "anthropic-skills"))
}

func safeName(name string) bool {
	if name == "" || len(name) > 64 || name[0] == '-' || name[len(name)-1] == '-' || strings.Contains(name, "--") {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

type SyncEntry struct {
	ID        string `json:"id"`
	Tool      Tool   `json:"tool"`
	Name      string `json:"name"`
	Available bool   `json:"available"`
	Notice    string `json:"notice"`
}

type Inventory struct {
	Generation  string      `json:"generation"`
	Entries     []SyncEntry `json:"entries"`
	Notices     []string    `json:"notices"`
	Unavailable []Tool      `json:"unavailable"`
}

type source struct {
	tool      Tool
	name      string
	directory os.FileInfo
	skill     os.FileInfo
}

// Store keeps the latest inventory sources by id so later preview commands
// can verify the same directory identity before planning a change.
type Store struct {
	mu         sync.Mutex
	home       string
	sources    map[string]source
	generation string
	plans      map[string]*plan
	trashPlans map[string]*trashPlan
	edits      map[string]*editTicket
}

func NewStore(home string) *Store {
	return &Store{home: home, sources: make(map[string]source), plans: make(map[string]*plan), trashPlans: make(map[string]*trashPlan), edits: make(map[string]*editTicket)}
}

func (s *Store) Inventory() (Inventory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	home, err := openDirectory(s.home)
	if err != nil {
		return Inventory{}, refusal(err, "目录不可读或为链接，未修改文件")
	}
	defer home.Close()
	generation, err := newUUID()
	if err != nil {
		return Inventory{}, err
	}
	entries := make([]SyncEntry, 0)
	notices := make([]string, 0)
	unavailable := make([]Tool, 0)
	sources := make(map[string]source)
	for _, tool := range []Tool{ToolCodex, ToolClaude} {
		root, err := skillsRoot(home, tool)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			unavailable = append(unavailable, tool)
			notices = append(notices, tool.label()+" 用户目录不可读；没有推断为空")
			continue
		}
		found, noticesForTool, err := inventoryRoot(root, tool, sources)
		root.Close()
		if err != nil {
			return Inventory{}, err
		}
		if found == nil {
			unavailable = append(unavailable, tool)
		}
		entries = append(entries, found...)
		notices = append(notices, noticesForTool...)
	}
	sort.Strings(notices)
	notices = dedupe(notices)
	s.sources, s.generation = sources, generation
	return Inventory{Generation: generation, Entries: entries, Notices: notices, Unavailable: unavailable}, nil
}

func inventoryRoot(root *os.File, tool Tool, sources map[string]source) ([]SyncEntry, []string, error) {
	names, err := listNames(root, MaxSkills)
	if err != nil {
		return nil, []string{tool.label() + " 用户目录不可完整读取或超过200项"}, nil
	}
	entries := make([]SyncEntry, 0, len(names))
	var notices []string
	for _, name := range names {
		if !tool.permits(name) {
			notices = append(notices, tool.label()+" 有保留或不受支持目录，未纳入同步")
			continue
		}
		entry := SyncEntry{Tool: tool, Name: name}
		directory, skill, err := candidate(root, name)
		if err != nil {
			entry.Notice = "目录链接、缺少SKILL.md或元数据不可核实；未跟随链接"
		} else {
			entry.ID, err = newUUID()
			if err != nil {
				return nil, nil, err
			}
			entry.Available = true
			entry.Notice = "目录候选，完整内容在预览时核对"
			sources[entry.ID] = source{tool: tool, name: name, directory: directory, skill: skill}
		}
		entries = append(entries, entry)
	}
	return entries, notices, nil
}

func candidate(root *os.File, name string) (os.FileInfo, os.FileInfo, error) {
	dir, err := openChild(root, name, true)
	if err != nil {
		return nil, nil, err
	}
	defer dir.Close()
	directory, err := dir.Stat()
	if err != nil {
		return nil, nil, err
	}
	file, err := openChild(dir, "SKILL.md", false)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	skill, err := file.Stat()
	if err != nil || !skill.Mode().IsRegular() || skill.Size() > MaxFile ||
		!stillChild(dir, "SKILL.md", skill) || !stillChild(root, name, directory) {
		return nil, nil, errors.New("技能文件元数据类型或大小不支持")
	}
	return directory, skill, nil
}

func dedupe(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if len(result) == 0 || result[len(result)-1] != value {
			result = append(result, value)
		}
	}
	return result
}

func newUUID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	bytes[6] = bytes[6]&0x0f | 0x40
	bytes[8] = bytes[8]&0x3f | 0x80
	encoded := make([]byte, 36)
	hex.Encode(encoded[0:8], bytes[0:4])
	hex.Encode(encoded[9:13], bytes[4:6])
	hex.Encode(encoded[14:18], bytes[6:8])
	hex.Encode(encoded[19:23], bytes[8:10])
	hex.Encode(encoded[24:36], bytes[10:16])
	encoded[8], encoded[13], encoded[18], encoded[23] = '-', '-', '-', '-'
	return string(encoded), nil
}
