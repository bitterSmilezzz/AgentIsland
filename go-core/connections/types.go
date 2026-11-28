package connections

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

const (
	maxBytes   = 256 * 1024
	maxItems   = 40
	maxSafeInt = 9_007_199_254_740_991
	// tokenSpecial is the RFC 7230 tchar set outside alphanumerics.
	tokenSpecial = "!#$%&'*+-.^_`|~"
)

// Kind mirrors the Rust enum with its snake_case wire names.
type Kind string

const (
	KindNewApi         Kind = "new_api"
	KindMagpie         Kind = "magpie"
	KindCCSwitch       Kind = "cc_switch"
	KindCustomEndpoint Kind = "custom_endpoint"
)

// AuthScheme is explicitly declared and never inferred: inference is how a
// URL edit silently changes what credentials get sent.
type AuthScheme struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
}

func NoneAuth() AuthScheme              { return AuthScheme{Kind: "none"} }
func BearerAuth() AuthScheme            { return AuthScheme{Kind: "bearer"} }
func HeaderAuth(name string) AuthScheme { return AuthScheme{Kind: "header", Name: name} }

func (a AuthScheme) IsNone() bool { return a.Kind == "none" }

// ValidHeaderName rejects CR, LF and spaces: those allow header injection.
func (a AuthScheme) ValidHeaderName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, c := range []byte(name) {
		if isAlphaNum(c) || strings.ContainsRune(tokenSpecial, rune(c)) {
			continue
		}
		return false
	}
	return true
}

type Refresh struct {
	TokenURL        string `json:"token_url"`
	ClientID        string `json:"client_id"`
	RefreshTokenEnv string `json:"refresh_token_env"`
}

type QuotaConfig struct {
	Endpoint    string  `json:"endpoint"`
	BalancePath string  `json:"balance_path"`
	Unit        *string `json:"unit"`
	PlanPath    *string `json:"plan_path"`
}

// CredentialRef names only where a secret is read from; the value never lands
// in this file.
type CredentialRef struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

type Connection struct {
	ID            string         `json:"id"`
	Kind          Kind           `json:"kind"`
	Name          string         `json:"name"`
	BaseURL       string         `json:"base_url"`
	CredentialRef *CredentialRef `json:"credential_ref"`
	Auth          AuthScheme     `json:"auth"`
	Refresh       *Refresh       `json:"refresh"`
	Quota         *QuotaConfig   `json:"quota"`
	Enabled       bool           `json:"enabled"`
	CreatedMS     uint64         `json:"created_ms"`
	UpdatedMS     uint64         `json:"updated_ms"`
}

type Draft struct {
	ID            *string        `json:"id"`
	Kind          Kind           `json:"kind"`
	Name          string         `json:"name"`
	BaseURL       string         `json:"base_url"`
	CredentialRef *CredentialRef `json:"credential_ref"`
	Auth          AuthScheme     `json:"auth"`
	Refresh       *Refresh       `json:"refresh"`
	Quota         *QuotaConfig   `json:"quota"`
	Enabled       bool           `json:"enabled"`
}

type Snapshot struct {
	SchemaVersion uint32       `json:"schema_version"`
	Revision      uint64       `json:"revision"`
	Items         []Connection `json:"items"`
}

func Default() Snapshot {
	return Snapshot{SchemaVersion: 1, Revision: 0, Items: []Connection{}}
}

// strict rejects unknown fields the way the Rust derives do.
func strict(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

func isAlphaNum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

var errNotObject = errors.New("连接配置损坏或格式不支持，原文件已保留")
