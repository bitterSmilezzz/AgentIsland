package mcp

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"agentisland.local/core/capabilities"
	"agentisland.local/core/internal/mcpconfig"
	"agentisland.local/core/internal/wirejson"
	"agentisland.local/core/provider"
)

// Operation is the wire representation of a requested MCP edit.
type Operation = mcpconfig.Operation

// Preview is the read-only result of planning an MCP edit.
type Preview struct {
	Revision          string `json:"revision"`
	PlanID            string `json:"plan_id"`
	Name              string `json:"name"`
	Action            string `json:"action"`
	Before            *Draft `json:"before"`
	After             *Draft `json:"after"`
	PreservesAdvanced bool   `json:"preserves_advanced"`
}

// PreviewOperation validates and renders the same patch Apply would commit.
func PreviewOperation(configPath string, operation Operation, expectedRevision string) (Preview, error) {
	text, err := ReadConfig(configPath)
	if err != nil {
		return Preview{}, err
	}
	if provider.ConfigRevision(text) != expectedRevision {
		return Preview{}, errors.New("配置已变化，请刷新后重新预览")
	}
	_, preview, err := patchText(text, operation)
	return preview, err
}

func patchText(text string, operation Operation) (string, Preview, error) {
	document, err := parse(text)
	if err != nil {
		return "", Preview{}, err
	}
	if !mcpconfig.CanBackup(document, text) {
		return "", Preview{}, errors.New("配置含私有字段，拒绝复制凭据或写入")
	}
	name, action, err := operationNameAction(operation)
	if err != nil {
		return "", Preview{}, err
	}
	if !mcpconfig.NameOK(name) {
		return "", Preview{}, errors.New("MCP 名称不在支持范围")
	}
	servers := document.Get("mcp_servers").Table()
	existing := servers.Get(name)
	before := mcpconfig.DraftFrom(name, existing)
	switch {
	case operation.Kind == "save" && operation.Replace != (existing != nil):
		return "", Preview{}, errors.New("MCP 条目已变化，请刷新后重新编辑")
	case operation.Kind == "save" && operation.Replace && before == nil:
		return "", Preview{}, errors.New("此传输形式不支持编辑，原配置保留")
	case operation.Kind != "save" && existing == nil:
		return "", Preview{}, errors.New("MCP 条目已不存在，请刷新")
	case existing == nil && len(servers.Keys()) >= maxEntries:
		return "", Preview{}, errors.New("MCP 配置达到 200 项上限")
	}
	set, remove := changedFields(operation)
	updated, err := document.EditTable(text, []string{"mcp_servers", name}, set, remove)
	if err != nil {
		return "", Preview{}, errors.New("MCP 条目结构不受支持，原配置保留")
	}
	if len(updated) > MaxConfigBytes {
		return "", Preview{}, errors.New("更新后配置超过限额")
	}
	afterDocument, err := parse(updated)
	if err != nil || !mcpconfig.CanBackup(afterDocument, updated) {
		return "", Preview{}, errors.New("目标配置含未支持的私有字段，未写入")
	}
	afterServers := afterDocument.Get("mcp_servers").Table()
	afterEntry := afterServers.Get(name)
	after := mcpconfig.DraftFrom(name, afterEntry)
	if (after == nil) != (operation.Kind == "remove") ||
		!preservesKeys(document, afterDocument, []string{"mcp_servers"}) ||
		!preservesKeys(servers, afterServers, []string{name}) ||
		after != nil && !preservesKeys(existing.Table(), afterEntry.Table(), editedKeys(set, remove)) {
		return "", Preview{}, errors.New("MCP 操作结果不可核实，原配置保留")
	}
	operationJSON, err := wirejson.Encode(operation, "")
	if err != nil {
		return "", Preview{}, errors.New("MCP 操作不可序列化")
	}
	revision := provider.ConfigRevision(text)
	planID := provider.ConfigRevision(revision + "\n" + strings.TrimSuffix(string(operationJSON), "\n"))
	return updated, Preview{
		Revision: revision, PlanID: planID, Name: name, Action: action,
		Before: before, After: after,
		PreservesAdvanced: operation.Kind != "remove" && hasAdvancedKeys(existing.Table()),
	}, nil
}

func changedFields(operation Operation) (set []capabilities.Field, remove []string) {
	switch operation.Kind {
	case "set_enabled":
		return []capabilities.Field{{Key: "enabled", Value: strconv.FormatBool(operation.Enabled)}}, nil
	case "save":
		config := operation.Config
		set = []capabilities.Field{{Key: "enabled", Value: strconv.FormatBool(config.Enabled)}}
		remove = transportFields[:]
		transport := config.Transport
		if transport.Kind == "http" {
			set = append(set, capabilities.Field{Key: "url", Value: strconv.Quote(transport.URL)})
			if transport.BearerTokenEnvVar != nil {
				set = append(set, capabilities.Field{Key: "bearer_token_env_var", Value: strconv.Quote(*transport.BearerTokenEnvVar)})
			}
		} else {
			set = append(set, capabilities.Field{Key: "command", Value: strconv.Quote(transport.Command)},
				capabilities.Field{Key: "args", Value: stringArray(transport.Args)},
				capabilities.Field{Key: "env_vars", Value: stringArray(transport.EnvVars)})
		}
	}
	return set, remove
}

func editedKeys(set []capabilities.Field, remove []string) []string {
	keys := slices.Clone(remove)
	for _, field := range set {
		keys = append(keys, field.Key)
	}
	return keys
}

func preservesKeys(before, after *capabilities.Table, except []string) bool {
	for _, key := range before.Keys() {
		if !slices.Contains(except, key) && before.Get(key).CanonicalString() != after.Get(key).CanonicalString() {
			return false
		}
	}
	for _, key := range after.Keys() {
		if !slices.Contains(except, key) && before.Get(key) == nil {
			return false
		}
	}
	return true
}

func stringArray(items []string) string {
	parts := make([]string, len(items))
	for i, item := range items {
		parts[i] = strconv.Quote(item)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func operationNameAction(operation Operation) (string, string, error) {
	switch operation.Kind {
	case "save":
		if operation.Config == nil {
			return "", "", errors.New("MCP 操作不受支持")
		}
		if err := mcpconfig.Validate(operation.Config); err != nil {
			return "", "", err
		}
		action := "新增"
		if operation.Replace {
			action = "编辑"
		}
		return operation.Config.Name, action, nil
	case "set_enabled":
		action := "停用"
		if operation.Enabled {
			action = "启用"
		}
		return operation.Name, action, nil
	case "remove":
		return operation.Name, "删除", nil
	default:
		return "", "", errors.New("MCP 操作不受支持")
	}
}

var transportFields = [...]string{"command", "args", "env_vars", "url", "bearer_token_env_var"}

func hasAdvancedKeys(table *capabilities.Table) bool {
	for _, key := range table.Keys() {
		if key != "enabled" && !slices.Contains(transportFields[:], key) {
			return true
		}
	}
	return false
}
