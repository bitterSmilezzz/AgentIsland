package provider

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"agentisland.local/core/capabilities"
)

// PlanCodexApply renders the configuration a tier switch would write.
// Root model/provider values are replaced in place, the tier's provider table
// gains only the four keys this tool owns, and a selected native profile or a
// provider with authentication extras refuses instead of changing meaning.
func PlanCodexApply(original string, profile CodexProfile) (string, error) {
	profile, err := profile.Normalized()
	if err != nil {
		return "", err
	}
	if err := profile.EnsureWritableProtocol(); err != nil {
		return "", err
	}
	document, err := capabilities.ParseTOML(original)
	if err != nil {
		return "", errors.New("Codex 配置不是有效的 TOML")
	}
	if document.Get("profile") != nil {
		return "", errors.New("Codex 正在使用原生 profile；请先在 Codex 中取消该选择，再切换本机档位")
	}
	if providers := document.Get("model_providers"); providers != nil {
		if providers.Table() == nil {
			return "", errors.New("model_providers 不是表")
		}
		if entry := providers.Table().Get(profile.ProviderID); entry != nil {
			if entry.Table() == nil {
				return "", errors.New("provider 项不是表")
			}
			for _, key := range []string{"http_headers", "env_http_headers", "experimental_bearer_token", "query_params"} {
				if entry.Table().Get(key) != nil {
					return "", errors.New("目标 Provider 含有特殊认证字段；本应用不能替换该登录方式，请使用独立 Provider 标识")
				}
			}
			if value, ok := entry.Table().Get("requires_openai_auth").AsBool(); ok && value {
				return "", errors.New("目标 Provider 含有特殊认证字段；本应用不能替换该登录方式，请使用独立 Provider 标识")
			}
		}
	}
	root := []capabilities.Field{
		{Key: "model", Value: strconv.Quote(profile.Model)},
		{Key: "model_provider", Value: strconv.Quote(profile.ProviderID)},
	}
	if profile.ReasoningEffort != nil {
		root = append(root, capabilities.Field{Key: "model_reasoning_effort", Value: strconv.Quote(*profile.ReasoningEffort)})
	}
	updated, err := document.EditRootFields(original, root)
	if err != nil {
		return "", errors.New("Codex 配置不是有效的 TOML")
	}
	updatedDocument, err := capabilities.ParseTOML(updated)
	if err != nil {
		return "", errors.New("Codex 配置不是有效的 TOML")
	}
	return editProviderTable(updatedDocument, updated, profile)
}

// editProviderTable applies the tier's provider table to the document.
func editProviderTable(document *capabilities.Table, original string, profile CodexProfile) (string, error) {
	fields := []capabilities.Field{
		{Key: "name", Value: strconv.Quote(profile.ProviderName)},
		{Key: "base_url", Value: strconv.Quote(profile.BaseURL)},
		{Key: "env_key", Value: strconv.Quote(profile.EnvKey)},
		{Key: "wire_api", Value: strconv.Quote(profile.WireAPI)},
	}
	return document.EditTable(original, []string{"model_providers", profile.ProviderID}, fields, nil)
}

// ApplyProfile switches the local Codex configuration to one tier, backing up
// the current bytes first and re-verifying the observed revision before it
// replaces the target. The applied record is bookkeeping: failing to save it
// is reported, never mistaken for a failed switch.
func ApplyProfile(target, storeDir string, profile CodexProfile, revision string, nowMS int64) (ApplyResult, error) {
	backup, err := applyCodexProfileChecked(target, filepath.Join(storeDir, "backups"), profile, revision, nowMS)
	if err != nil {
		return ApplyResult{}, errors.New("配置切换未完成，请刷新核对配置与备份")
	}
	result := ApplyResult{ConfigPath: target, BackupName: backup, Limitations: ProviderLimitations}
	if err := RememberApplied(storeDir, profile); err != nil {
		warning := "配置已写入，应用记录未保存；请刷新核对，勿重复应用"
		result.RecordWarning = &warning
	}
	return result, nil
}

// ReapplyProfile renders the last applied tier again against the current
// configuration, refusing when no record exists.
func ReapplyProfile(target, storeDir, revision string, nowMS int64) (ApplyResult, error) {
	profile, err := LastApplied(storeDir)
	if err != nil {
		return ApplyResult{}, err
	}
	if profile == nil {
		return ApplyResult{}, errors.New("没有上次应用记录")
	}
	return ApplyProfile(target, storeDir, *profile, revision, nowMS)
}

func applyCodexProfileChecked(target, backupDir string, profile CodexProfile, revision string, nowMS int64) (string, error) {
	if !IsCodexConfigTarget(target) {
		return "", errors.New("拒绝写入非 Codex 配置路径")
	}
	originalBytes, err := os.ReadFile(target)
	original := ""
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("Codex 配置不可读")
	}
	if err == nil {
		original = string(originalBytes)
	}
	if ConfigRevision(original) != revision {
		return "", errors.New("配置已被其他窗口或工具修改；请刷新后重新确认")
	}
	document, err := capabilities.ParseTOML(original)
	if err != nil {
		return "", errors.New("Codex 配置不是有效的 TOML")
	}
	if !CanBackup(document, original) {
		return "", errors.New("配置含私有字段或未支持形式，保持只读；未创建备份")
	}
	updated, err := PlanCodexApply(original, profile)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return "", errors.New("备份目录不可写")
	}
	backupName := "config-" + strconv.FormatInt(nowMS, 10) + ".toml"
	if err := atomicCreate(filepath.Join(backupDir, backupName), []byte(original)); err != nil {
		return "", errors.New("备份失败或名称已占用，配置未改动")
	}
	current, err := os.ReadFile(target)
	currentText := ""
	if err == nil {
		currentText = string(current)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("读不到 Codex 配置，请刷新后重试")
	}
	if ConfigRevision(currentText) != revision {
		return "", errors.New("配置已被其他窗口或工具修改；请刷新后重新确认")
	}
	if err := atomicReplaceTOML(target, []byte(updated)); err != nil {
		return "", errors.New("配置写入失败，备份已保留")
	}
	return backupName, nil
}

// RememberApplied publishes the applied record only after the staged bytes
// parse back as a profile.
func RememberApplied(storeDir string, profile CodexProfile) error {
	profile, err := profile.Normalized()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(storeDir, 0o700); err != nil {
		return errors.New("无法创建档位记录目录")
	}
	payload, err := marshalJSON(profile, false)
	if err != nil {
		return errors.New("无法生成档位记录")
	}
	path := filepath.Join(storeDir, "applied.json")
	temp, err := os.CreateTemp(storeDir, ".applied-*.tmp")
	if err != nil {
		return errors.New("配置已写入，但无法保存应用记录；请刷新核对")
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(payload); err != nil {
		temp.Close()
		return errors.New("配置已写入，但无法保存应用记录；请刷新核对")
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return errors.New("配置已写入，但无法保存应用记录；请刷新核对")
	}
	if err := temp.Close(); err != nil {
		return errors.New("配置已写入，但无法保存应用记录；请刷新核对")
	}
	staged, err := os.ReadFile(temp.Name())
	if err != nil {
		return errors.New("配置已写入，但无法保存应用记录；请刷新核对")
	}
	var validated CodexProfile
	if err := json.Unmarshal(staged, &validated); err != nil {
		return errors.New("配置已写入，但无法保存应用记录；请刷新核对")
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return errors.New("配置已写入，但无法保存应用记录；请刷新核对")
	}
	return nil
}

// RestoreWithReceipt restores a previewed backup and clears the applied record.
func RestoreWithReceipt(target, storeDir, name, revision, backupRevision string, nowMS int64) (ApplyResult, error) {
	result, err := RestoreConfig(target, storeDir, name, revision, backupRevision, nowMS)
	if err != nil {
		return ApplyResult{}, err
	}
	return result, nil
}
