package provider

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"agentisland.local/core/capabilities"
)

// ApplyResult tells the UI what happened and what is still unknown.
type ApplyResult struct {
	ConfigPath    string  `json:"config_path"`
	BackupName    string  `json:"backup_name"`
	RecordWarning *string `json:"record_warning"`
	Limitations   string  `json:"limitations"`
}

// IsCodexConfigTarget refuses anything that is not a config.toml directly
// inside ~/.codex or the directory named by CODEX_HOME.
func IsCodexConfigTarget(path string) bool {
	if filepath.Base(path) != "config.toml" {
		return false
	}
	if home := strings.TrimSpace(os.Getenv("CODEX_HOME")); home != "" {
		if cleanPath(path) == cleanPath(filepath.Join(home, "config.toml")) {
			return true
		}
	}
	return filepath.Base(filepath.Dir(cleanPath(path))) == ".codex"
}

func cleanPath(path string) string {
	cleaned, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	return cleaned
}

var envKeyPattern = regexp.MustCompile(`^[A-Z0-9_]+$`)

// ConfigSummary renders only fields that are safe to show: no headers, no
// tokens, no free-form provider name that could be a credential.
func ConfigSummary(text string) ([]string, error) {
	document, err := capabilities.ParseTOML(text)
	if err != nil {
		return nil, errors.New("配置格式不可读，无法预览")
	}
	clean := func(value string) string {
		if label, ok := SafeLabel(value); ok {
			return label
		}
		return "未明确指定 / 不在安全预览范围"
	}
	model := clean(stringOr(document.Get("model").AsString()))
	provider, hasProvider := document.Get("model_provider").AsString()
	base := "未明确指定 / 不在安全预览范围"
	environment := "未明确指定"
	wire := "未明确指定"
	if hasProvider {
		if providers := document.Get("model_providers").Table(); providers != nil {
			if entry := providers.Get(provider).Table(); entry != nil {
				if value, ok := entry.Get("base_url").AsString(); ok && validateBaseURL(value) == nil {
					base = value
				}
				if value, ok := entry.Get("env_key").AsString(); ok && value != "" && len(value) <= 160 && envKeyPattern.MatchString(value) {
					environment = value
				}
				if value, ok := entry.Get("wire_api").AsString(); ok && (value == "chat" || value == "responses") {
					wire = value
				}
			}
		}
	}
	return []string{model, clean(provider), base, environment, wire}, nil
}

func stringOr(value string, _ bool) string { return value }

// ReadBackup accepts only the names our own tool writes, never a symlink,
// and never a file large enough to make preview unbounded.
func ReadBackup(dir, name string) (string, error) {
	if _, ok := ParseBackupName(name); !ok {
		return "", errors.New("备份名不合格")
	}
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil {
		return "", errors.New("备份不存在")
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("不读取备份软链")
	}
	info, err = os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("备份不可读")
	}
	if info.Size() > 2_000_000 {
		return "", errors.New("备份超过预览大小限制")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("备份不可读")
	}
	return string(data), nil
}

// KeepCurrent clears the applied receipt: from now on there is no claim that
// the configuration matches a tier we applied.
func KeepCurrent(dir string) error {
	err := os.Remove(filepath.Join(dir, "applied.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("无法更新应用记录")
	}
	return nil
}

// RestoreConfig rewrites the Codex configuration with a previewed backup.
// Both revisions are re-checked at the moment of write, the pre-restore state
// is published as its own backup, and the target is replaced atomically.
func RestoreConfig(target, storeDir, name, revision, backupRevision string, nowMS int64) (ApplyResult, error) {
	backupsDir := filepath.Join(storeDir, "backups")
	result := ApplyResult{ConfigPath: target, Limitations: ProviderLimitations}
	if !IsCodexConfigTarget(target) {
		return result, errors.New("拒绝写入非 Codex 配置路径")
	}
	originalBytes, err := os.ReadFile(target)
	if err != nil {
		return result, errors.New("当前配置不可读")
	}
	backup, err := ReadBackup(backupsDir, name)
	if err != nil {
		return result, err
	}
	if ConfigRevision(string(originalBytes)) != revision || ConfigRevision(backup) != backupRevision {
		return result, errors.New("配置或备份已变化，请重新预览")
	}
	if _, err := ConfigSummary(backup); err != nil {
		return result, err
	}
	for _, text := range []string{string(originalBytes), backup} {
		document, err := capabilities.ParseTOML(text)
		if err != nil || !CanBackup(document, text) {
			return result, errors.New("当前配置或备份含私有字段或未支持形式，未还原，也未创建新备份")
		}
	}
	if err := os.MkdirAll(backupsDir, 0o700); err != nil {
		return result, errors.New("备份目录不可写")
	}
	backupName := "config-" + strconv.FormatInt(nowMS, 10) + ".toml"
	if err := atomicCreate(filepath.Join(backupsDir, backupName), originalBytes); err != nil {
		return result, errors.New("还原前备份失败或名称已占用，配置未改动")
	}
	current, err := os.ReadFile(target)
	if err != nil || string(current) != string(originalBytes) {
		return result, errors.New("当前配置已变化，请重新预览")
	}
	if err := atomicReplaceTOML(target, []byte(backup)); err != nil {
		return result, errors.New("还原失败，原配置与备份已保留")
	}
	result.BackupName = backupName
	if err := KeepCurrent(storeDir); err != nil {
		message := "配置已还原，应用记录未清除；请刷新核对，勿重复还原"
		result.RecordWarning = &message
	}
	return result, nil
}

// atomicCreate never overwrites an existing name: two windows restoring at
// the same millisecond must not swallow one of the pre-restore states.
func atomicCreate(path string, payload []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(payload); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	staged, err := os.ReadFile(path)
	if err != nil || string(staged) != string(payload) {
		return errors.New("备份回读不一致")
	}
	return nil
}

func atomicReplaceTOML(target string, payload []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(target), ".codex-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(payload); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	staged, err := os.ReadFile(temp.Name())
	if err != nil {
		return err
	}
	if _, err := capabilities.ParseTOML(string(staged)); err != nil {
		return err
	}
	return os.Rename(temp.Name(), target)
}

// BackupPreview is what the UI shows before a restore: what changes, whether
// it is safe to write, and whether the backup is identical to current.
type BackupPreview struct {
	Writable       bool     `json:"writable"`
	McpChanges     []string `json:"mcp_changes"`
	SkillsChanges  []string `json:"skills_changes"`
	Current        []string `json:"current"`
	Backup         []string `json:"backup"`
	Revision       string   `json:"revision"`
	BackupRevision string   `json:"backup_revision"`
	Identical      bool     `json:"identical"`
}

// PreviewBackup computes a full preview of restoring a named backup.
// Both files must be parseable TOML and pass CanBackup.
func PreviewBackup(target, dir, name string) (BackupPreview, error) {
	currentBytes, err := os.ReadFile(target)
	if err != nil {
		return BackupPreview{}, errors.New("当前配置不可读")
	}
	backup, err := ReadBackup(dir, name)
	if err != nil {
		return BackupPreview{}, err
	}
	current := string(currentBytes)
	currentDoc, err := capabilities.ParseTOML(current)
	if err != nil {
		return BackupPreview{}, errors.New("当前配置格式不可读")
	}
	backupDoc, err := capabilities.ParseTOML(backup)
	if err != nil {
		return BackupPreview{}, errors.New("备份配置格式不可读")
	}
	mcpChanges, err := McpBackupChanges(current, backup)
	if err != nil {
		return BackupPreview{}, err
	}
	skillsChanges, err := SkillsBackupChanges(current, backup)
	if err != nil {
		return BackupPreview{}, err
	}
	currentSummary, err := ConfigSummary(current)
	if err != nil {
		return BackupPreview{}, err
	}
	backupSummary, err := ConfigSummary(backup)
	if err != nil {
		return BackupPreview{}, err
	}
	return BackupPreview{
		Writable:       CanBackup(currentDoc, current) && CanBackup(backupDoc, backup),
		McpChanges:     mcpChanges,
		SkillsChanges:  skillsChanges,
		Current:        currentSummary,
		Backup:         backupSummary,
		Revision:       ConfigRevision(current),
		BackupRevision: ConfigRevision(backup),
		Identical:      current == backup,
	}, nil
}

// McpBackupChanges compares the mcp_servers tables between two configs.
// Entries added, removed, or changed are listed; the message caps at 200 names.
func McpBackupChanges(current, backup string) ([]string, error) {
	currentDoc, err := capabilities.ParseTOML(current)
	if err != nil {
		return nil, errors.New("当前配置格式不可读")
	}
	backupDoc, err := capabilities.ParseTOML(backup)
	if err != nil {
		return nil, errors.New("备份配置格式不可读")
	}
	if currentDoc.Get("mcp_servers") != nil && currentDoc.Get("mcp_servers").Table() == nil {
		return []string{"MCP 结构包含未支持形式，完整还原会覆盖此部分。"}, nil
	}
	if backupDoc.Get("mcp_servers") != nil && backupDoc.Get("mcp_servers").Table() == nil {
		return []string{"MCP 结构包含未支持形式，完整还原会覆盖此部分。"}, nil
	}
	currentMap := mcpServerMap(currentDoc)
	backupMap := mcpServerMap(backupDoc)
	names := allKeys(currentMap, backupMap)
	var changes []string
	for _, name := range names {
		if len(changes) >= 200 {
			changes = append(changes, "仅列出前 200 个名称；还原仍覆盖完整 MCP 配置。")
			break
		}
		c, cOk := currentMap[name]
		b, bOk := backupMap[name]
		var action string
		switch {
		case !cOk && bOk:
			action = "恢复条目"
		case cOk && !bOk:
			action = "移除条目"
		case cOk && bOk && c != b:
			action = "还原条目内容"
		default:
			continue
		}
		label, ok := SafeLabel(name)
		if !ok {
			label = "名称不在安全预览范围"
		}
		changes = append(changes, label+" · "+action)
	}
	return changes, nil
}

func mcpServerMap(doc *capabilities.Table) map[string]string {
	result := map[string]string{}
	if doc.Get("mcp_servers") == nil {
		return result
	}
	table := doc.Get("mcp_servers").Table()
	if table == nil {
		return result
	}
	for _, name := range table.Keys() {
		entry := table.Get(name)
		if entry != nil && entry.Table() != nil {
			result[name] = ConfigRevision(entry.Table().CanonicalString())
		}
	}
	return result
}

// SkillsBackupChanges compares skills.config entries between two configs.
// The structure must be an array of tables with path+enabled keys.
func SkillsBackupChanges(current, backup string) ([]string, error) {
	currentDoc, err := capabilities.ParseTOML(current)
	if err != nil {
		return nil, errors.New("当前配置格式不可读")
	}
	backupDoc, err := capabilities.ParseTOML(backup)
	if err != nil {
		return nil, errors.New("备份配置格式不可读")
	}
	currentMap, currentOk := skillsConfigMap(currentDoc)
	backupMap, backupOk := skillsConfigMap(backupDoc)
	if !currentOk || !backupOk {
		return []string{"Skills 结构不在摘要范围，完整还原仍会覆盖该部分。"}, nil
	}
	names := allKeys(currentMap, backupMap)
	var changes []string
	for _, path := range names {
		parts := strings.Split(path, "/")
		name := ""
		if len(parts) >= 2 {
			name = parts[len(parts)-2]
		}
		label, ok := SafeLabel(name)
		if !ok {
			label = "Skill 名称不在预览范围"
		}
		c, cOk := currentMap[path]
		b, bOk := backupMap[path]
		var action string
		switch {
		case cOk && !bOk:
			action = "移除启停覆盖，恢复默认配置"
		case !cOk && bOk:
			if b {
				action = "恢复配置启用"
			} else {
				action = "恢复配置停用"
			}
		case cOk && bOk && c != b:
			if b {
				action = "还原为配置启用"
			} else {
				action = "还原为配置停用"
			}
		default:
			continue
		}
		changes = append(changes, label+" · "+action)
	}
	return changes, nil
}

func skillsConfigMap(doc *capabilities.Table) (map[string]bool, bool) {
	if doc.Get("skills") == nil {
		return map[string]bool{}, true
	}
	skills := doc.Get("skills").Table()
	if skills == nil {
		return nil, false
	}
	if skills.Get("config") == nil {
		return map[string]bool{}, true
	}
	config := skills.Get("config")
	// skills.config is an array of tables ("[[skills.config]]"), which the
	// accessor reports through Array() and not through Table(). Requiring Table
	// here read every real Skills configuration as an unsupported shape, so the
	// restore preview always fell back to "outside the summary range" and never
	// told the user which skill would be switched on or off.
	if !config.IsArrayOfTables() {
		return nil, false
	}
	// Array of tables: we need to iterate the array elements
	arr := config.Array()
	if arr == nil {
		return nil, false
	}
	if len(arr) > 200 {
		return nil, false
	}
	result := map[string]bool{}
	for _, entry := range arr {
		if entry.Table() == nil {
			return nil, false
		}
		t := entry.Table()
		pathVal := t.Get("path")
		enabledVal := t.Get("enabled")
		if pathVal == nil || enabledVal == nil {
			return nil, false
		}
		path, ok := pathVal.AsString()
		if !ok {
			return nil, false
		}
		enabled, ok := enabledVal.AsBool()
		if !ok {
			return nil, false
		}
		if _, exists := result[path]; exists {
			return nil, false
		}
		result[path] = enabled
	}
	return result, true
}

func allKeys[T any](maps ...map[string]T) []string {
	seen := map[string]bool{}
	for _, m := range maps {
		for k := range m {
			seen[k] = true
		}
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
