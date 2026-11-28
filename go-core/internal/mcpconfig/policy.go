package mcpconfig

import (
	"errors"
	"strings"
	"unicode"

	"agentisland.local/core/capabilities"
	"agentisland.local/core/connections"
)

// DraftFrom returns an editable local MCP server or nil for unsupported entries.
func DraftFrom(name string, item *capabilities.Value) *Draft {
	table := item.Table()
	if table == nil {
		return nil
	}
	enabled := true
	if value, ok := table.Get("enabled").AsBool(); ok {
		enabled = value
	} else if table.Get("enabled") != nil {
		return nil
	}
	command, hasCommand := table.Get("command").AsString()
	url, hasURL := table.Get("url").AsString()
	var transport Transport
	switch {
	case hasCommand && table.Get("url") == nil:
		args, ok := stringSlice(table.Get("args"))
		if !ok {
			return nil
		}
		envVars, ok := stringSlice(table.Get("env_vars"))
		if !ok {
			return nil
		}
		transport = Transport{Kind: "stdio", Command: command, Args: args, EnvVars: envVars}
	case table.Get("command") == nil && hasURL:
		var bearer *string
		if table.Get("bearer_token_env_var") != nil {
			value, ok := table.Get("bearer_token_env_var").AsString()
			if !ok {
				return nil
			}
			bearer = &value
		}
		transport = Transport{Kind: "http", URL: url, BearerTokenEnvVar: bearer}
	default:
		return nil
	}
	draft := &Draft{Name: name, Enabled: enabled, Transport: transport}
	if err := Validate(draft); err != nil {
		return nil
	}
	// Remote placement and private fields are not editable as local transport.
	if table.Get("experimental_environment") != nil {
		value, ok := table.Get("experimental_environment").AsString()
		if !ok || value != "local" {
			return nil
		}
	}
	if privateFields(item) {
		return nil
	}
	return draft
}

func stringSlice(value *capabilities.Value) ([]string, bool) {
	if value == nil {
		return []string{}, true
	}
	return value.StringArray()
}

// Validate checks an MCP draft before it becomes part of a configuration.
func Validate(draft *Draft) error {
	if !NameOK(draft.Name) {
		return errors.New("MCP 名称不在支持范围")
	}
	switch draft.Transport.Kind {
	case "http":
		if _, err := connections.NormalizeURL(draft.Transport.URL); err != nil {
			return err
		}
		if draft.Transport.BearerTokenEnvVar != nil && !variableOK(*draft.Transport.BearerTokenEnvVar) {
			return errors.New("认证引用须为大写环境变量名")
		}
	default:
		command := draft.Transport.Command
		if !safeText(command, 2048) || len(draft.Transport.Args) > 64 || len(draft.Transport.EnvVars) > 64 {
			return errors.New("命令或参数不受支持；凭据请使用环境变量引用")
		}
		for _, arg := range draft.Transport.Args {
			if len(arg) > 2048 || containsControl(arg) || secretText(arg) || credentialArg(arg) {
				return errors.New("命令或参数不受支持；凭据请使用环境变量引用")
			}
		}
		for _, name := range draft.Transport.EnvVars {
			if !variableOK(name) {
				return errors.New("命令或参数不受支持；凭据请使用环境变量引用")
			}
		}
	}
	return nil
}

func NameOK(name string) bool {
	if !safeText(name, 80) || strings.TrimSpace(name) != name {
		return false
	}
	for _, character := range name {
		if (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') || strings.ContainsRune("_- .", character) {
			continue
		}
		return false
	}
	return true
}

func safeText(text string, max int) bool {
	return text != "" && len(text) <= max && !containsControl(text) && !secretText(text)
}

func variableOK(name string) bool {
	if name == "" || len(name) > 80 {
		return false
	}
	for index, character := range name {
		if (character >= 'A' && character <= 'Z') || (index > 0 && character >= '0' && character <= '9') || character == '_' {
			continue
		}
		return false
	}
	return true
}

func containsControl(text string) bool { return strings.ContainsFunc(text, unicode.IsControl) }

func secretText(text string) bool {
	for _, prefix := range []string{"sk-", "AIza", "-----BEGIN", "ghp_", "github_pat_"} {
		if strings.Contains(text, prefix) {
			return true
		}
	}
	return false
}

func privateKeyName(key string) bool {
	switch strings.ToLower(key) {
	case "env", "http_headers", "api_key", "apikey", "bearer_token", "experimental_bearer_token",
		"password", "client_secret", "secret", "token", "access_token", "refresh_token",
		"auth_token", "authorization":
		return true
	default:
		return false
	}
}

func credentialArg(arg string) bool {
	key := strings.TrimLeft(strings.SplitN(arg, "=", 2)[0], "-")
	if !strings.HasPrefix(arg, "-") && !strings.Contains(arg, "=") {
		return false
	}
	key = strings.ToLower(key)
	switch key {
	case "token", "password", "secret", "api-key", "api_key", "apikey", "access-token",
		"bearer-token", "auth-token", "authorization":
		return true
	default:
		return false
	}
}

func privateFields(value *capabilities.Value) bool {
	if table := value.Table(); table != nil {
		for _, key := range table.Keys() {
			if privateEntry(key, table.Get(key)) {
				return true
			}
		}
		return false
	}
	if array := value.Array(); array != nil {
		for _, element := range array {
			if privateFields(element) {
				return true
			}
		}
		return false
	}
	decoded, _ := value.AsString()
	return secretText(value.Raw()) || secretText(decoded)
}

func privateEntry(key string, value *capabilities.Value) bool {
	if privateKeyName(key) {
		return true
	}
	if key == "args" && value != nil {
		for _, argument := range value.Array() {
			if text, ok := argument.AsString(); ok && credentialArg(text) {
				return true
			}
		}
	}
	return privateFields(value)
}

// CanBackup checks whether a parsed Codex configuration can be copied in
// full. MCP and Skills management apply their additional structure and entry
// count limits before calling it.
func CanBackup(document *capabilities.Table, text string) bool {
	if servers := document.Get("mcp_servers"); servers != nil && servers.Table() != nil {
		table := servers.Table()
		for _, name := range table.Keys() {
			if DraftFrom(name, table.Get(name)) == nil {
				return false
			}
		}
	}
	if secretText(text) {
		return false
	}
	for _, key := range document.Keys() {
		if privateKeyName(key) || privateFields(document.Get(key)) {
			return false
		}
	}
	return true
}
