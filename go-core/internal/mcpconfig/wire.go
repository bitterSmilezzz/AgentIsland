package mcpconfig

import (
	"bytes"
	"encoding/json"
	"errors"

	"agentisland.local/core/internal/wirejson"
)

func wireKind(data []byte) (string, error) {
	var payload struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return "", errors.New("MCP 参数格式不受支持")
	}
	return payload.Kind, nil
}

func decodeWire(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

func marshalWire(value any) ([]byte, error) {
	data, err := wirejson.Encode(value, "")
	return bytes.TrimSuffix(data, []byte{'\n'}), err
}

func (d *Draft) UnmarshalJSON(data []byte) error {
	var payload struct {
		Name      *string    `json:"name"`
		Enabled   *bool      `json:"enabled"`
		Transport *Transport `json:"transport"`
	}
	if err := decodeWire(data, &payload); err != nil || payload.Name == nil || payload.Enabled == nil || payload.Transport == nil {
		return errors.New("MCP 配置参数不完整或不受支持")
	}
	*d = Draft{Name: *payload.Name, Enabled: *payload.Enabled, Transport: *payload.Transport}
	return nil
}

func (t *Transport) UnmarshalJSON(data []byte) error {
	kind, err := wireKind(data)
	if err != nil {
		return err
	}
	switch kind {
	case "http":
		var payload struct {
			Kind              string  `json:"kind"`
			URL               *string `json:"url"`
			BearerTokenEnvVar *string `json:"bearer_token_env_var"`
		}
		if err := decodeWire(data, &payload); err != nil || payload.URL == nil {
			return errors.New("MCP HTTP 传输参数不完整或不受支持")
		}
		*t = Transport{Kind: kind, URL: *payload.URL, BearerTokenEnvVar: payload.BearerTokenEnvVar}
	case "stdio":
		var payload struct {
			Kind    string   `json:"kind"`
			Command *string  `json:"command"`
			Args    []string `json:"args"`
			EnvVars []string `json:"env_vars"`
		}
		if err := decodeWire(data, &payload); err != nil || payload.Command == nil || payload.Args == nil || payload.EnvVars == nil {
			return errors.New("MCP 标准输入输出传输参数不完整或不受支持")
		}
		*t = Transport{Kind: kind, Command: *payload.Command, Args: payload.Args, EnvVars: payload.EnvVars}
	default:
		return errors.New("MCP 传输形式不受支持")
	}
	return nil
}

// Transport is one MCP server's transport, tagged exactly like the Rust enum:
// internally tagged with kind = stdio | http.
type Transport struct {
	Kind              string
	Command           string
	Args              []string
	EnvVars           []string
	URL               string
	BearerTokenEnvVar *string
}

// MarshalJSON keeps the Rust field order: kind first, then the variant fields,
// with the opposite variant's fields absent entirely.
func (t Transport) MarshalJSON() ([]byte, error) {
	if t.Kind == "http" {
		return marshalWire(struct {
			Kind              string  `json:"kind"`
			URL               string  `json:"url"`
			BearerTokenEnvVar *string `json:"bearer_token_env_var"`
		}{Kind: "http", URL: t.URL, BearerTokenEnvVar: t.BearerTokenEnvVar})
	}
	args := t.Args
	if args == nil {
		args = []string{}
	}
	envVars := t.EnvVars
	if envVars == nil {
		envVars = []string{}
	}
	return marshalWire(struct {
		Kind    string   `json:"kind"`
		Command string   `json:"command"`
		Args    []string `json:"args"`
		EnvVars []string `json:"env_vars"`
	}{Kind: "stdio", Command: t.Command, Args: args, EnvVars: envVars})
}

// Draft is a displayable, non-credential view of one server entry.
type Draft struct {
	Name      string    `json:"name"`
	Enabled   bool      `json:"enabled"`
	Transport Transport `json:"transport"`
}

// Operation is one MCP edit the user asked for, tagged like the Rust enum.
type Operation struct {
	Kind    string
	Config  *Draft
	Replace bool
	Name    string
	Enabled bool
}

func (o *Operation) UnmarshalJSON(data []byte) error {
	kind, err := wireKind(data)
	if err != nil {
		return err
	}
	switch kind {
	case "save":
		var payload struct {
			Kind    string `json:"kind"`
			Config  *Draft `json:"config"`
			Replace *bool  `json:"replace"`
		}
		if err := decodeWire(data, &payload); err != nil || payload.Config == nil || payload.Replace == nil {
			return errors.New("MCP 保存参数不完整或不受支持")
		}
		*o = Operation{Kind: kind, Config: payload.Config, Replace: *payload.Replace}
	case "set_enabled":
		var payload struct {
			Kind    string  `json:"kind"`
			Name    *string `json:"name"`
			Enabled *bool   `json:"enabled"`
		}
		if err := decodeWire(data, &payload); err != nil || payload.Name == nil || payload.Enabled == nil {
			return errors.New("MCP 启停参数不完整或不受支持")
		}
		*o = Operation{Kind: kind, Name: *payload.Name, Enabled: *payload.Enabled}
	case "remove":
		var payload struct {
			Kind string  `json:"kind"`
			Name *string `json:"name"`
		}
		if err := decodeWire(data, &payload); err != nil || payload.Name == nil {
			return errors.New("MCP 删除参数不完整或不受支持")
		}
		*o = Operation{Kind: kind, Name: *payload.Name}
	default:
		return errors.New("MCP 操作不受支持")
	}
	return nil
}

// MarshalJSON reproduces serde's encoding so the plan id matches byte for byte.
func (o Operation) MarshalJSON() ([]byte, error) {
	switch o.Kind {
	case "save":
		return marshalWire(struct {
			Kind    string `json:"kind"`
			Config  Draft  `json:"config"`
			Replace bool   `json:"replace"`
		}{Kind: "save", Config: *o.Config, Replace: o.Replace})
	case "set_enabled":
		return marshalWire(struct {
			Kind    string `json:"kind"`
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		}{Kind: "set_enabled", Name: o.Name, Enabled: o.Enabled})
	default:
		return marshalWire(struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
		}{Kind: "remove", Name: o.Name})
	}
}
