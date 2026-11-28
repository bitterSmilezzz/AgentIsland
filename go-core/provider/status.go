package provider

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"agentisland.local/core/capabilities"
	"agentisland.local/core/internal/mcpconfig"
)

// ProviderLimitations is shown verbatim with every tier switch. It lives here
// so the UI cannot render a shortened version of the warning.
const ProviderLimitations = "只修改本机 Codex 配置，不验证账号或模型可用性；目标接口需要兼容 Codex 的 API 协议。" +
	"API key 不由本应用保存，档位只记环境变量名。配置目标不等于运行中的会话模型；" +
	"切换后请开启新会话，必要时重启 Codex。原生 profile 的覆盖配置暂不支持切换。"

// Status is what the settings page reads. Null means "unknown", never a guess.
type Status struct {
	Installed          bool          `json:"installed"`
	ConfigPath         *string       `json:"config_path"`
	ActiveProviderID   *string       `json:"active_provider_id"`
	ActiveProfileID    *string       `json:"active_profile_id"`
	ProfileCount       int           `json:"profile_count"`
	ConfiguredModel    *string       `json:"configured_model"`
	ConfiguredProvider *string       `json:"configured_provider"`
	CurrentDraft       *CodexProfile `json:"current_draft"`
	CaptureNotice      string        `json:"capture_notice"`
	ConfigError        *string       `json:"config_error"`
	Revision           *string       `json:"revision"`
	LastApplied        *CodexProfile `json:"last_applied"`
	Drifted            bool          `json:"drifted"`
	RecordError        *string       `json:"record_error"`
	Limitations        string        `json:"limitations"`
}

// ConfigRevision is the handle the UI re-checks before writing anything.
func ConfigRevision(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// LastApplied reads the receipt of the last tier switch. A missing file means
// nothing has been applied yet; a broken one is reported, not ignored.
func LastApplied(dir string) (*CodexProfile, error) {
	data, err := os.ReadFile(filepath.Join(dir, "applied.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("读不到上次应用记录，无法判断配置漂移")
	}
	var profile CodexProfile
	if err := jsonUnmarshalStrict(data, &profile); err != nil {
		return nil, errors.New("上次应用记录损坏，无法判断配置漂移")
	}
	normalized, err := profile.Normalized()
	if err != nil {
		return nil, errors.New("上次应用记录损坏，无法判断配置漂移")
	}
	return &normalized, nil
}

func jsonUnmarshalStrict(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

// CanBackup applies the same full-file backup policy as MCP configuration edits.
func CanBackup(document *capabilities.Table, text string) bool {
	return mcpconfig.CanBackup(document, text)
}

// CaptureCodexProfile builds a draft tier from the live configuration. It
// refuses lossy captures: header or auth fields are displayed but never
// copied into a tier that would rewrite the config differently.
func CaptureCodexProfile(document *capabilities.Table) (CodexProfile, error) {
	if document.Get("profile") != nil {
		return CodexProfile{}, errors.New("原生 profile 含有覆盖配置，暂不能保存为本应用档位")
	}
	model, ok := document.Get("model").AsString()
	if !ok {
		return CodexProfile{}, errors.New("当前配置没有明确的模型，请使用自定义档位")
	}
	providerID, ok := document.Get("model_provider").AsString()
	if !ok {
		return CodexProfile{}, errors.New("当前使用 Codex 原生默认配置，暂不能保存登录方式为档位")
	}
	providers := document.Get("model_providers").Table()
	if providers == nil {
		return CodexProfile{}, errors.New("当前 Provider 没有可保存的接口配置")
	}
	entry := providers.Get(providerID).Table()
	if entry == nil {
		return CodexProfile{}, errors.New("当前 Provider 没有可保存的接口配置")
	}
	allowed := map[string]bool{
		"name": true, "base_url": true, "env_key": true, "wire_api": true,
		"request_max_retries": true, "stream_max_retries": true,
		"stream_idle_timeout_ms": true, "env_key_instructions": true,
	}
	for _, key := range entry.Keys() {
		if !allowed[key] {
			return CodexProfile{}, errors.New("当前 Provider 含有档位未支持的认证或扩展字段，请保留原配置")
		}
	}
	read := func(key string) (string, bool) { return entry.Get(key).AsString() }
	providerName := providerID
	if value, ok := read("name"); ok {
		providerName = value
	}
	baseURL, ok := read("base_url")
	if !ok {
		return CodexProfile{}, errors.New("当前 Provider 未设置 API 地址")
	}
	envKey, ok := read("env_key")
	if !ok || envKey == "" {
		return CodexProfile{}, errors.New("当前 Provider 不使用密钥环境变量，暂不能保存登录方式为档位")
	}
	wireAPI := "responses"
	if value, ok := read("wire_api"); ok {
		wireAPI = value
	}
	var effort *string
	if value, ok := document.Get("model_reasoning_effort").AsString(); ok {
		effort = &value
	}
	profile := CodexProfile{
		ID: "current", Name: "当前配置", Model: model, ProviderID: providerID,
		ProviderName: providerName, BaseURL: baseURL, EnvKey: envKey,
		WireAPI: wireAPI, ReasoningEffort: effort,
	}
	normalized, err := profile.Normalized()
	if err != nil {
		return CodexProfile{}, err
	}
	if err := normalized.EnsureWritableProtocol(); err != nil {
		return CodexProfile{}, err
	}
	return normalized, nil
}

// MatchesCodexProfile reports whether the live configuration still equals this
// tier. Providers carrying header or auth switches never match.
func MatchesCodexProfile(document *capabilities.Table, profile CodexProfile) bool {
	if document.Get("profile") != nil {
		return false
	}
	model, _ := document.Get("model").AsString()
	providerID, _ := document.Get("model_provider").AsString()
	if model != profile.Model || providerID != profile.ProviderID {
		return false
	}
	providers := document.Get("model_providers").Table()
	if providers == nil {
		return false
	}
	entry := providers.Get(profile.ProviderID).Table()
	if entry == nil {
		return false
	}
	for _, key := range []string{"http_headers", "env_http_headers", "experimental_bearer_token", "query_params"} {
		if entry.Get(key) != nil {
			return false
		}
	}
	if enabled, ok := entry.Get("requires_openai_auth").AsBool(); ok && enabled {
		return false
	}
	baseURL, _ := entry.Get("base_url").AsString()
	envKey, _ := entry.Get("env_key").AsString()
	wireAPI := "responses"
	if value, ok := entry.Get("wire_api").AsString(); ok {
		wireAPI = value
	}
	return baseURL == profile.BaseURL && envKey == profile.EnvKey && wireAPI == profile.WireAPI
}

// InspectCodexConfig is the read-only status of the Codex configuration: what
// is configured, which tier it equals, whether the last applied tier drifted,
// and whether the file may be backed up at all.
func InspectCodexConfig(configPath *string, profiles []CodexProfile, storeDir string) Status {
	status := Status{
		Installed:    configPath != nil && fileExists(*configPath),
		ProfileCount: len(profiles),
		Limitations:  ProviderLimitations,
	}
	if configPath != nil {
		path := *configPath
		status.ConfigPath = &path
	}
	lastApplied, err := LastApplied(storeDir)
	if err != nil {
		message := err.Error()
		status.RecordError = &message
	} else {
		status.LastApplied = lastApplied
	}
	if configPath == nil {
		message := "读不到 Codex 配置；请检查文件是否存在及读取权限"
		status.ConfigError = &message
		return status
	}
	data, err := os.ReadFile(*configPath)
	if err != nil {
		message := "读不到 Codex 配置；请检查文件是否存在及读取权限"
		status.ConfigError = &message
		return status
	}
	text := string(data)
	document, err := capabilities.ParseTOML(text)
	if err != nil {
		message := "Codex 配置不是有效的 TOML"
		status.ConfigError = &message
		return status
	}
	if CanBackup(document, text) {
		revision := ConfigRevision(text)
		status.Revision = &revision
	} else {
		message := "配置含私有字段或未支持形式，保持只读；凭据请使用环境变量引用"
		status.ConfigError = &message
	}
	var selected *capabilities.Table
	if profileKey, ok := document.Get("profile").AsString(); ok {
		if profiles := document.Get("profiles"); profiles != nil {
			selected = profiles.Table().Get(profileKey).Table()
		}
	}
	effective := func(key string) (string, bool) {
		if selected != nil {
			if value, ok := selected.Get(key).AsString(); ok {
				return value, true
			}
		}
		return document.Get(key).AsString()
	}
	if value, ok := effective("model"); ok {
		if label, ok := SafeLabel(value); ok {
			status.ConfiguredModel = &label
		}
	}
	if value, ok := effective("model_provider"); ok {
		if label, ok := SafeLabel(value); ok {
			status.ConfiguredProvider = &label
		}
	}
	status.ActiveProviderID = status.ConfiguredProvider
	draft, err := CaptureCodexProfile(document)
	if err != nil {
		status.CaptureNotice = err.Error()
	} else {
		status.CurrentDraft = &draft
	}
	matching := 0
	var matched *string
	for _, profile := range profiles {
		if MatchesCodexProfile(document, profile) {
			matching++
			id := profile.ID
			matched = &id
		}
	}
	if matching == 1 {
		status.ActiveProfileID = matched
	}
	if status.LastApplied != nil {
		status.Drifted = !MatchesCodexProfile(document, *status.LastApplied)
	}
	return status
}

func fileExists(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}
