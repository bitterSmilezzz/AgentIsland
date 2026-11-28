package capabilities

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	maxConfigBytes   = 2_000_000
	maxListedEntries = 200
)

// Item is a read-only capability entry: metadata only, never a command, URL,
// environment value or file body.
type Item struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Source string `json:"source"`
	Status string `json:"status"`
}

type Inventory struct {
	Items   []Item   `json:"items"`
	Notices []string `json:"notices"`
}

func displayName(name string) string {
	if len([]rune(name)) > 160 || strings.ContainsAny(name, "\x00") ||
		strings.ContainsAny(name, "\r\n\t") ||
		strings.Contains(name, "sk-") || strings.Contains(name, "AIza") {
		return "名称不在安全展示范围"
	}
	return name
}

// InventoryAt reads the Codex MCP inventory and the three skills roots. It
// exports metadata only: no command line, URL, environment value or skill body
// ever leaves this function.
func InventoryAt(home, codex, source string) Inventory {
	out := Inventory{Items: []Item{}, Notices: []string{}}
	config := filepath.Join(codex, "config.toml")
	if info, err := os.Lstat(config); err == nil && info.Mode().IsRegular() && info.Size() <= maxConfigBytes {
		body, err := os.ReadFile(config)
		if err != nil {
			out.Notices = append(out.Notices, "Codex MCP 配置不可读；不代表没有配置")
		} else if servers, parseErr := parseMCPServers(string(body)); parseErr != nil {
			if parseErr == errNotATable {
				out.Notices = append(out.Notices, "Codex MCP 配置结构不可读")
			} else {
				out.Notices = append(out.Notices, "Codex MCP 配置不可读；不代表没有配置")
			}
		} else {
			if len(servers) > maxListedEntries {
				out.Notices = append(out.Notices, "MCP 清单仅展示前 200 项")
			}
			for _, server := range servers[:minInt(len(servers), maxListedEntries)] {
				status := "缺少 command / url"
				if server.Disabled {
					status = "配置为禁用"
				} else if server.Valid {
					status = "已配置 · 未验证连接"
				}
				out.Items = append(out.Items, Item{
					Name: displayName(server.Name), Kind: "MCP", Target: "Codex",
					Source: source + "/config.toml", Status: status,
				})
			}
		}
	}

	type skillRoot struct{ path, target, source string }
	roots := []skillRoot{
		{filepath.Join(codex, "skills"), "Codex", source + "/skills"},
		{filepath.Join(home, ".claude", "skills"), "Claude Code", "~/.claude/skills"},
		{filepath.Join(home, ".agents", "skills"), "共享目录", "~/.agents/skills"},
	}
	for _, root := range roots {
		info, err := os.Lstat(root.path)
		if err != nil || !info.IsDir() {
			continue
		}
		entries, err := os.ReadDir(root.path)
		if err != nil {
			out.Notices = append(out.Notices, root.source+" 不可读")
			continue
		}
		if len(entries) > maxListedEntries {
			out.Notices = append(out.Notices, root.source+" 仅检查前 200 项")
		}
		sort.Slice(entries, func(a, b int) bool { return entries[a].Name() < entries[b].Name() })
		for _, entry := range entries[:minInt(len(entries), maxListedEntries)] {
			if !entry.IsDir() {
				continue
			}
			linked := entry.Type()&fs.ModeSymlink != 0
			valid := isFile(filepath.Join(root.path, entry.Name(), "SKILL.md"))
			status := "本地目录 · 未验证加载"
			if !valid {
				status = "缺少 SKILL.md"
			} else if linked {
				status = "链接目录 · 未验证加载"
			}
			out.Items = append(out.Items, Item{
				Name: displayName(entry.Name()), Kind: "Skill", Target: root.target,
				Source: root.source, Status: status,
			})
		}
	}
	return out
}

func isFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
