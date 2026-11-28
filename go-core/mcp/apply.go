package mcp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"agentisland.local/core/internal/mcpconfig"
	"agentisland.local/core/provider"
)

// Applied reports one published MCP write and its verification state.
type Applied struct {
	BackupName string `json:"backup_name"`
	Revision   string `json:"revision"`
	Verified   bool   `json:"verified"`
	Notice     string `json:"notice"`
}

const mcpSuccessNotice = "MCP 配置已写入；客户端重新读取后生效，服务器连接未验证。"

// Apply runs the previewed operation through the guarded commit path.
func Apply(configPath, backupsDir string, operation Operation, revision, planID string, nowMS int64) (Applied, error) {
	if !provider.IsCodexConfigTarget(configPath) {
		return Applied{}, errors.New("拒绝写入非 Codex 配置路径")
	}
	original, err := ReadConfig(configPath)
	if err != nil {
		return Applied{}, err
	}
	if provider.ConfigRevision(original) != revision {
		return Applied{}, errors.New("配置已变化，请刷新后重新预览")
	}
	updated, plan, err := patchText(original, operation)
	if err != nil {
		return Applied{}, err
	}
	if plan.PlanID != planID {
		return Applied{}, errors.New("预览与当前操作不一致，请重新预览")
	}
	return CommitText(configPath, backupsDir, original, updated, revision, nowMS, mcpSuccessNotice)
}

var configWriteMu sync.Mutex

// CommitText mirrors mcp_config::commit_text: backup first, re-check, then
// atomic replace with read-back verification.
func CommitText(target, backupsDir, original, updated, revision string, nowMS int64, successNotice string) (Applied, error) {
	configWriteMu.Lock()
	defer configWriteMu.Unlock()
	if !provider.IsCodexConfigTarget(target) {
		return Applied{}, errors.New("拒绝写入非 Codex 配置路径")
	}
	if len(updated) > MaxConfigBytes {
		return Applied{}, errors.New("配置超出支持范围或含私有字段，未写入")
	}
	originalDoc, err := parse(original)
	if err != nil || !mcpconfig.CanBackup(originalDoc, original) {
		return Applied{}, errors.New("配置超出支持范围或含私有字段，未写入")
	}
	updatedDoc, err := parse(updated)
	if err != nil || !mcpconfig.CanBackup(updatedDoc, updated) {
		return Applied{}, errors.New("目标配置含未支持的私有字段，未写入")
	}
	if provider.ConfigRevision(original) != revision {
		return Applied{}, errors.New("配置已变化，请刷新后重新预览")
	}
	current, err := ReadConfig(target)
	if err != nil || provider.ConfigRevision(current) != revision {
		return Applied{}, errors.New("配置已变化，请刷新后重新预览")
	}
	if original == updated {
		return Applied{}, errors.New("配置无变化，未写入")
	}
	if err := os.MkdirAll(backupsDir, 0o700); err != nil {
		return Applied{}, errors.New("备份目录不可用，未写入")
	}
	backupName := "config-" + fmt.Sprintf("%d", nowMS) + ".toml"
	backupPath := filepath.Join(backupsDir, backupName)
	if _, err := os.Lstat(backupPath); err == nil {
		return Applied{}, errors.New("备份名称已占用，未写入，请重试")
	}
	if err := publishTOML(backupPath, original, true); err != nil {
		if errors.Is(err, os.ErrExist) {
			return Applied{}, errors.New("备份名称已占用，未写入，请重试")
		}
		return Applied{}, errors.New("备份失败，未写入配置")
	}
	current, err = ReadConfig(target)
	if err != nil || provider.ConfigRevision(current) != revision {
		return Applied{}, errors.New("配置已变化，备份已保留，未写入目标")
	}
	if err := publishTOML(target, updated, false); err != nil {
		return Applied{}, errors.New("配置写入失败，备份已保留")
	}
	verified := false
	if body, err := ReadConfig(target); err == nil && body == updated {
		verified = true
	}
	notice := successNotice
	if !verified {
		notice = "配置已经写入，但读回未匹配；请刷新核对，可从备份还原。"
	}
	return Applied{BackupName: backupName, Revision: provider.ConfigRevision(updated), Verified: verified, Notice: notice}, nil
}

// Synced, validated backups become visible in a single exclusive link.
func publishTOML(target, payload string, exclusive bool) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(target), ".codex-*.tmp")
	if err != nil {
		return err
	}
	staged := file.Name()
	defer os.Remove(staged)
	defer file.Close()
	if _, err := file.WriteString(payload); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	readBack, err := ReadConfig(staged)
	if err != nil || readBack != payload || !ConfigWritable(readBack) {
		return errors.New("staged configuration could not be verified")
	}
	if exclusive {
		return os.Link(staged, target)
	}
	info, err := os.Lstat(target)
	if err == nil && !info.Mode().IsRegular() || err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("unsupported configuration file type")
	}
	return os.Rename(staged, target)
}
