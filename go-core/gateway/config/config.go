// Package config owns the gateway configuration file: schema validation,
// a change preview, atomic publication, and a one-way migration chain.
// Credentials are referenced (auth_ref), never stored here.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"agentisland.local/core/gateway"
	"agentisland.local/core/redact"
)

const SchemaVersion = 1

var ErrUnsupportedSchema = errors.New("config: unsupported schema_version")
var ErrInvalid = errors.New("config: invalid")

type Invalid struct{ Path, Reason string }

func (i Invalid) Error() string { return "config: " + i.Path + ": " + i.Reason }

type Config struct {
	SchemaVersion int        `yaml:"schema_version"`
	Listen        Listen     `yaml:"listen"`
	Upstreams     []Upstream `yaml:"upstreams"`
	Tokens        []Token    `yaml:"tokens"`
	Routes        []Route    `yaml:"routes"`
	Redaction     Redaction  `yaml:"redaction"`
}

type Listen struct {
	Host string `yaml:"host"`
	Port int    `yaml:"port"`
}

type Upstream struct {
	Name     string           `yaml:"name"`
	BaseURL  string           `yaml:"base_url"`
	AuthRef  string           `yaml:"auth_ref"`
	Models   []string         `yaml:"models"`
	ModelsAt string           `yaml:"models_from"`
	Protocol gateway.Protocol `yaml:"protocol,omitempty"`
}

// ProtocolOf returns the upstream wire protocol. An omitted protocol means
// Chat so configurations written before the field existed keep their meaning.
func ProtocolOf(u Upstream) gateway.Protocol {
	if u.Protocol == "" {
		return gateway.ProtocolChat
	}
	return u.Protocol
}

type Token struct {
	ID          string   `yaml:"id"`
	Hash        string   `yaml:"hash"`
	AllowModels []string `yaml:"allow_models"`
}

type Route struct {
	Model      string              `yaml:"model"`
	Strategy   gateway.Strategy    `yaml:"strategy"`
	Members    []string            `yaml:"members"`
	Conditions []gateway.Condition `yaml:"conditions"`
}

type Redaction struct {
	Enabled  bool                          `yaml:"enabled"`
	Policies map[redact.Kind]redact.Policy `yaml:"policies"`
}

func Default() Config {
	return Config{
		SchemaVersion: SchemaVersion,
		Listen:        Listen{Host: "127.0.0.1", Port: 3425},
		Redaction:     Redaction{Enabled: true, Policies: redact.DefaultPolicies()},
	}
}

// Decode parses strictly: unknown fields are rejected, and validation
// collects all problems at once.
func Decode(data []byte) (Config, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var cfg Config
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("config: decode: %w", err)
	}
	if err := Validate(cfg, nil); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Describe returns a short human label for a config (no secrets).
func Describe(cfg Config) string {
	return fmt.Sprintf("schema=%d listen=%s:%d upstreams=%d tokens=%d routes=%d redaction=%t",
		cfg.SchemaVersion, cfg.Listen.Host, cfg.Listen.Port,
		len(cfg.Upstreams), len(cfg.Tokens), len(cfg.Routes), cfg.Redaction.Enabled)
}

// Summary is the non-sensitive state used in previews and health replies.
func Summary(cfg Config) string {
	return strings.TrimSpace(Describe(cfg))
}
