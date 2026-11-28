package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentisland.local/core/capabilities"
	"agentisland.local/core/mcp"
)

const limit = 200

// Entry is one discovered skill and its current activation state.
type Entry struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Linked  bool   `json:"linked"`
	Enabled bool   `json:"enabled"`
}

// Snapshot is the read-only view the settings page renders.
type Snapshot struct {
	Revision string  `json:"revision"`
	Entries  []Entry `json:"entries"`
	Writable bool    `json:"writable"`
	Notice   string  `json:"notice"`
}

// Inspect lists local skills and their Codex activation state. It never reads
// skill contents: only paths, link targets and metadata are touched.
func Inspect(configPath, home string) (Snapshot, error) {
	text, err := mcp.ReadConfig(configPath)
	if err != nil {
		return Snapshot{}, err
	}
	document, err := parseSkills(text)
	if err != nil {
		return Snapshot{}, err
	}
	skills, err := discover(home)
	if err != nil {
		return Snapshot{}, err
	}
	writable := mcp.ConfigWritable(text)
	configured := configArray(document)
	entries := make([]Entry, 0, len(skills))
	for _, skill := range skills {
		entry, err := lookupEntry(configured, skill)
		if err != nil {
			return Snapshot{}, err
		}
		entries = append(entries, Entry{ID: skill.id, Name: skill.name, Linked: skill.linked, Enabled: skillEnabled(entry)})
	}
	notice := "Codex 用户 Skills 配置；写入后重启客户端核对加载，不执行技能。"
	if !writable {
		notice = "配置含私有字段或未支持形式，Skills 保留只读。"
	}
	return Snapshot{
		Revision: revision(text, skills),
		Entries:  entries,
		Writable: writable,
		Notice:   notice,
	}, nil
}

type localSkill struct {
	id        string
	name      string
	logical   string
	canonical string
	linked    bool
	identity  string
}

func safeName(name string) bool {
	if name == "" || len(name) > 160 || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}
	for _, marker := range []string{"sk-", "AIza", "-----BEGIN", "ghp_", "github_pat_"} {
		if strings.Contains(name, marker) {
			return false
		}
	}
	return true
}

func discover(home string) ([]localSkill, error) {
	root := filepath.Join(home, ".agents", "skills")
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("用户 Skills 目录不可读；不代表没有技能")
	}
	if len(entries) > limit {
		return nil, errors.New("Skills 目录超过 200 项，停止管理；未修改文件")
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	result := []localSkill{}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if !safeName(name) {
			return nil, errors.New("Skills 目录含不安全名称，保留只读")
		}
		logical := filepath.Join(root, name, "SKILL.md")
		info, err := os.Stat(logical)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, errors.New("Skill 元数据不可读；未读取技能内容")
		}
		if !info.Mode().IsRegular() {
			continue
		}
		canonical, err := filepath.EvalSymlinks(logical)
		if err != nil {
			return nil, errors.New("Skill 链接目标不可核实")
		}
		if !utf8.ValidString(logical) || !utf8.ValidString(canonical) || strings.ContainsFunc(canonical, unicode.IsControl) {
			return nil, errors.New("Skill 路径不在支持范围")
		}
		if info.ModTime().Unix() < 0 {
			return nil, errors.New("Skill 时间不可核实")
		}
		modified := info.ModTime().UnixNano()
		identity := logical + "\n" + canonical + "\n" + itoa(info.Size()) + "\n" + itoa(modified)
		result = append(result, localSkill{
			id:        hashString(logical),
			name:      name,
			logical:   logical,
			canonical: canonical,
			linked:    logical != canonical,
			identity:  identity,
		})
	}
	return result, nil
}

func parseSkills(text string) (*capabilities.Table, error) {
	document, err := capabilities.ParseTOML(text)
	if err != nil {
		return nil, errors.New("Codex 配置不可读，原文件保留")
	}
	skills := document.Get("skills")
	if skills != nil && skills.Table() == nil {
		return nil, errors.New("Skills 配置结构不受支持，原文件保留")
	}
	if skills == nil || skills.Table() == nil || skills.Table().Get("config") == nil {
		return document, nil
	}
	config := skills.Table().Get("config")
	if !config.IsArrayOfTables() {
		return nil, errors.New("Skills 配置须为 [[skills.config]]，原文件保留")
	}
	array := config.Array()
	if len(array) > limit {
		return nil, errors.New("Skills 配置超过 200 项，停止管理")
	}
	seen := map[string]bool{}
	for _, entry := range array {
		table := entry.Table()
		if table == nil {
			return nil, errors.New("Skills 配置结构不受支持，原文件保留")
		}
		pathValue := table.Get("path")
		path, ok := pathValue.AsString()
		if !ok || !filepath.IsAbs(path) || strings.ContainsFunc(path, unicode.IsControl) || seen[path] {
			return nil, errors.New("Skill 配置路径重复或未明确，原文件保留")
		}
		seen[path] = true
		if _, ok := table.Get("enabled").AsBool(); !ok {
			return nil, errors.New("Skill 启停状态不可读，原文件保留")
		}
	}
	return document, nil
}

func revision(text string, skills []localSkill) string {
	parts := make([]string, 0, len(skills))
	for _, skill := range skills {
		parts = append(parts, skill.identity)
	}
	return hashString(hashString(text) + "\n" + strings.Join(parts, "\n"))
}

func hashString(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func itoa(value int64) string {
	return strconv.FormatInt(value, 10)
}
