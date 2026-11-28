package provider

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// CodexProfile is one tier: which provider and which model. It stores only
// the name of an environment variable, never a credential (ADR 0009).
type CodexProfile struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	Model           string  `json:"model"`
	ProviderID      string  `json:"provider_id"`
	ProviderName    string  `json:"provider_name"`
	BaseURL         string  `json:"base_url"`
	EnvKey          string  `json:"env_key"`
	WireAPI         string  `json:"wire_api"`
	CatalogID       *string `json:"catalog_id,omitempty"`
	ReasoningEffort *string `json:"reasoning_effort,omitempty"`
}

// SafeLabel accepts conservative model identifiers and refuses credential
// shapes. False means the value cannot be displayed as a label.
func SafeLabel(value string) (string, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || len(trimmed) > 160 || strings.Contains(trimmed, "sk-") || strings.Contains(trimmed, "AIza") {
		return "", false
	}
	for _, c := range trimmed {
		if unicode.IsLetter(c) || unicode.IsDigit(c) || strings.ContainsRune("-_./:[]@", c) {
			continue
		}
		return "", false
	}
	return trimmed, true
}

func validateBaseURL(text string) error {
	parsed, err := url.Parse(text)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return errors.New("API 地址必须是有效的 http(s) 地址")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		strings.Contains(text, "sk-") || strings.Contains(text, "AIza") {
		return errors.New("API 地址不能包含认证信息、查询参数或片段；密钥请通过环境变量提供")
	}
	return nil
}

// Normalized validates a profile and trims it the way the Rust store does,
// so a name with spaces can never become a TOML key that does not match.
// EnsureWritableProtocol keeps legacy chat tiers readable but never writable:
// applying them would rewrite the user config into something Codex rejects.
func (p CodexProfile) EnsureWritableProtocol() error {
	if p.WireAPI != "responses" {
		return errors.New("当前 Codex 仅支持 Responses；旧 Chat 档位需核对接口并改为 Responses 后再保存和应用")
	}
	return nil
}

func (p CodexProfile) Normalized() (CodexProfile, error) {
	if p.ReasoningEffort != nil && *p.ReasoningEffort == "" {
		p.ReasoningEffort = nil
	}
	if p.CatalogID != nil && *p.CatalogID == "" {
		p.CatalogID = nil
	}
	required := map[string]string{
		"id": p.ID, "provider_id": p.ProviderID, "model": p.Model,
		"base_url": p.BaseURL, "env_key": p.EnvKey,
	}
	for _, label := range []string{"id", "provider_id", "model", "base_url", "env_key"} {
		if strings.TrimSpace(required[label]) == "" {
			return CodexProfile{}, errors.New(label + " 不能为空")
		}
	}
	if p.CatalogID != nil {
		if _, ok := SafeLabel(*p.CatalogID); !ok {
			return CodexProfile{}, errors.New("目录模型标识只允许字母、数字与 - _ . / : [ ] @，且不能包含密钥")
		}
	}
	if _, ok := SafeLabel(p.Model); !ok {
		return CodexProfile{}, errors.New("模型标识只允许字母、数字与 - _ . / : [ ] @，且不能包含密钥")
	}
	for _, pair := range []struct{ label, value string }{{"id", p.ID}, {"provider_id", p.ProviderID}} {
		for _, c := range pair.value {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
				return CodexProfile{}, errors.New(pair.label + " 只允许字母数字与 - _ .")
			}
		}
	}
	for _, c := range p.EnvKey {
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return CodexProfile{}, errors.New("env_key 只允许大写字母、数字与下划线（它是环境变量名）")
		}
	}
	if p.ReasoningEffort != nil {
		switch *p.ReasoningEffort {
		case "minimal", "low", "medium", "high":
		default:
			return CodexProfile{}, errors.New("推理档位只支持 minimal / low / medium / high")
		}
	}
	if err := validateBaseURL(strings.TrimSpace(p.BaseURL)); err != nil {
		return CodexProfile{}, err
	}
	if p.WireAPI != "chat" && p.WireAPI != "responses" {
		return CodexProfile{}, errors.New("wire_api 只能是 chat 或 responses")
	}
	for _, text := range []string{p.ID, p.Name, p.ProviderID, p.ProviderName, p.EnvKey} {
		if len(text) > 640 || containsControl(text) || strings.Contains(text, "sk-") ||
			strings.Contains(text, "AIza") || strings.Contains(text, "-----BEGIN") {
			return CodexProfile{}, errors.New("档位标识与名称不能包含凭据、控制字符或过长内容")
		}
	}
	p.ID = strings.TrimSpace(p.ID)
	p.Name = strings.TrimSpace(p.Name)
	p.Model = strings.TrimSpace(p.Model)
	p.ProviderID = strings.TrimSpace(p.ProviderID)
	p.ProviderName = strings.TrimSpace(p.ProviderName)
	p.BaseURL = strings.TrimSpace(p.BaseURL)
	p.EnvKey = strings.TrimSpace(p.EnvKey)
	if p.Name == "" {
		p.Name = p.ID
	}
	if p.ProviderName == "" {
		p.ProviderName = p.ProviderID
	}
	return p, nil
}

func containsControl(text string) bool {
	for _, c := range text {
		if c < 0x20 || c == 0x7f {
			return true
		}
	}
	return false
}

// ListChecked reads profiles.json. A missing file means no profiles yet;
// anything unreadable or invalid keeps the file and reports why.
func ListChecked(path string) ([]CodexProfile, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return []CodexProfile{}, nil
	}
	if err != nil {
		return nil, errors.New("读不到档位清单，请检查读取权限")
	}
	return decodeProfileList(data)
}

func decodeProfileList(data []byte) ([]CodexProfile, error) {
	var list []CodexProfile
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&list); err != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("档位清单损坏；请保留文件并恢复备份")
	}
	if list == nil {
		list = []CodexProfile{}
	}
	result := make([]CodexProfile, 0, len(list))
	for _, profile := range list {
		normalized, err := profile.Normalized()
		if err != nil {
			return nil, err
		}
		result = append(result, normalized)
	}
	return result, nil
}

// WorkspaceProfiles returns the normalized profiles eligible for workspace
// selection. The workspace catalog bounds the source independently of the
// profile settings page and includes legacy profiles as unavailable choices.
func WorkspaceProfiles(path string) ([]CodexProfile, error) {
	const maxBytes = 1024 * 1024
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return []CodexProfile{}, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return nil, errors.New("档位来源类型或容量不受支持")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("档位来源无法读取")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return nil, errors.New("档位来源无法读取或超出容量")
	}
	profiles, err := decodeProfileList(data)
	if err != nil {
		return nil, err
	}
	if len(profiles) > 200 {
		return nil, errors.New("工作空间最多读取 200 个档位，请在模型页整理")
	}
	return profiles, nil
}

// BackupInfo is one backup the UI may pick from.
type BackupInfo struct {
	Name      string `json:"name"`
	CreatedMS int64  `json:"created_ms"`
	Bytes     int64  `json:"bytes"`
}

// ParseBackupName accepts only names this tool wrote: config-<millis>.toml.
func ParseBackupName(name string) (int64, bool) {
	rest, ok := strings.CutPrefix(name, "config-")
	if !ok {
		return 0, false
	}
	rest, ok = strings.CutSuffix(rest, ".toml")
	if !ok || rest == "" || !isDigits(rest) {
		return 0, false
	}
	value, err := strconv.ParseInt(rest, 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

func isDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, c := range []byte(text) {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// ListBackups lists backups newest first. Files with names we do not own
// are ignored: the restore path only ever accepts names this list produced.
func ListBackups(dir string) ([]BackupInfo, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []BackupInfo{}, nil
	}
	result := []BackupInfo{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		created, ok := ParseBackupName(name)
		if !ok {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		result = append(result, BackupInfo{Name: name, CreatedMS: created, Bytes: info.Size()})
	}
	sort.Slice(result, func(a, b int) bool {
		if result[a].CreatedMS != result[b].CreatedMS {
			return result[a].CreatedMS > result[b].CreatedMS
		}
		return result[a].Name < result[b].Name
	})
	return result, nil
}
