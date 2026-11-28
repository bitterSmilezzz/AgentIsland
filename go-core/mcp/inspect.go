package mcp

import (
	"errors"
	"io"
	"os"
	"unicode/utf8"

	"agentisland.local/core/capabilities"
	"agentisland.local/core/internal/mcpconfig"
	"agentisland.local/core/provider"
)

const MaxConfigBytes = 2_000_000
const maxEntries = 200

// Transport and Draft keep the public MCP wire types available here.
type Transport = mcpconfig.Transport
type Draft = mcpconfig.Draft

// Entry is one configured server with everything the UI may safely show.
type Entry struct {
	Name    string  `json:"name"`
	Enabled *bool   `json:"enabled"`
	Draft   *Draft  `json:"draft"`
	Reason  *string `json:"reason"`
}

// Snapshot is the read-only view of the MCP section.
type Snapshot struct {
	Revision string  `json:"revision"`
	Entries  []Entry `json:"entries"`
	Writable bool    `json:"writable"`
	Notice   string  `json:"notice"`
}

// Inspect reads the MCP section without touching any server or credential.
func Inspect(configPath string) (Snapshot, error) {
	text, err := ReadConfig(configPath)
	if err != nil {
		return Snapshot{}, err
	}
	document, err := parse(text)
	if err != nil {
		return Snapshot{}, err
	}
	writable := mcpconfig.CanBackup(document, text)
	entries := []Entry{}
	if servers := document.Get("mcp_servers"); servers != nil && servers.Table() != nil {
		table := servers.Table()
		if len(table.Keys()) > maxEntries {
			return Snapshot{}, errors.New("MCP 配置超过 200 项，停止管理")
		}
		for _, name := range table.Keys() {
			item := table.Get(name)
			draft := mcpconfig.DraftFrom(name, item)
			displayName := name
			if !mcpconfig.NameOK(name) {
				displayName = "名称不在安全展示范围"
			}
			entries = append(entries, Entry{
				Name:    displayName,
				Enabled: entryEnabled(item),
				Draft:   draft,
				Reason:  reasonFor(draft),
			})
		}
	}
	notice := "仅管理 Codex 用户级配置；未验证服务器连接。客户端重新读取后生效。"
	if !writable {
		notice = "配置含静态环境值、私有字段或未支持的 MCP 形式；保留只读，请先在客户端核对并改用环境变量引用。"
	}
	return Snapshot{Revision: hashString(text), Entries: entries, Writable: writable, Notice: notice}, nil
}

func reasonFor(draft *Draft) *string {
	if draft != nil {
		return nil
	}
	message := "配置包含未支持字段或传输形式；未展示原值"
	return &message
}

// entryEnabled mirrors Rust: an explicit bool wins; a table without the key
// means enabled; anything else is unknown (null), not a guess.
func entryEnabled(item *capabilities.Value) *bool {
	table := item.Table()
	if table == nil {
		return nil
	}
	if value, ok := table.Get("enabled").AsBool(); ok {
		return &value
	}
	if table.Get("enabled") == nil {
		enabled := true
		return &enabled
	}
	return nil
}

// ReadConfig reads a bounded UTF-8 configuration and treats a missing file
// as an empty document, as the Rust planner does.
func ReadConfig(path string) (string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("Codex 配置不可读")
	}
	if !info.Mode().IsRegular() || info.Size() > MaxConfigBytes {
		return "", errors.New("Codex 配置须为限额内的普通文件")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", errors.New("Codex 配置不可读")
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return "", errors.New("Codex 配置不可读")
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxConfigBytes+1))
	if err != nil {
		return "", errors.New("Codex 配置不可读")
	}
	if len(data) > MaxConfigBytes {
		return "", errors.New("Codex 配置超出读取限额")
	}
	if !utf8.Valid(data) {
		return "", errors.New("Codex 配置编码不可读")
	}
	return string(data), nil
}

func parse(text string) (*capabilities.Table, error) {
	document, err := capabilities.ParseTOML(text)
	if err != nil {
		return nil, errors.New("Codex 配置格式不可读，原文件保留")
	}
	if servers := document.Get("mcp_servers"); servers != nil && servers.Table() == nil {
		return nil, errors.New("MCP 配置结构不受支持，原文件保留")
	}
	if servers := document.Get("mcp_servers"); servers != nil && servers.Table() != nil && len(servers.Table().Keys()) > maxEntries {
		return nil, errors.New("MCP 配置超过 200 项，停止管理")
	}
	return document, nil
}

func hashString(text string) string {
	return provider.ConfigRevision(text)
}

// ConfigWritable reports whether the configuration can be copied to a backup
// under the MCP and Skills write policy.
func ConfigWritable(text string) bool {
	document, err := parse(text)
	return err == nil && mcpconfig.CanBackup(document, text)
}
