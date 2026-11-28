package chiefresource

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"agentisland.local/core/prompts"
)

const (
	maxBytes     = 256 * 1024
	maxProfiles  = 100
	maxItems     = 64
	maxTextBytes = 256
	maxJSInteger = 9_007_199_254_740_991
)

// RoleSpec declares what a role requires and what memory it may touch.
type RoleSpec struct {
	Name                 string   `json:"name"`
	RequiredCapabilities []string `json:"required_capabilities"`
	GrantedScopes        []string `json:"granted_scopes"`
}

// RuntimeSpec is the execution environment a role runs in.
type RuntimeSpec struct {
	Name           string   `json:"name"`
	Capabilities   []string `json:"capabilities"`
	MaxConcurrency int      `json:"max_concurrency"`
}

// ModelSpec is the model a role talks to.
type ModelSpec struct {
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
}

// Profile is one persisted declaration. It neither authorizes nor starts
// execution: these are declarations only.
type Profile struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Role        RoleSpec    `json:"role"`
	Runtime     RuntimeSpec `json:"runtime"`
	Model       ModelSpec   `json:"model"`
	MemoryScope string      `json:"memory_scope"`
}

// Snapshot is the whole store file.
type Snapshot struct {
	SchemaVersion int       `json:"schema_version"`
	Revision      uint64    `json:"revision"`
	Profiles      []Profile `json:"profiles"`
}

// Error carries a stable machine-readable code next to the message.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e Error) Error() string { return e.Message }

func storeError(code, message string) error { return Error{Code: code, Message: message} }

// Default is the empty store: schema 1, revision 0, no profiles.
func Default() Snapshot {
	return Snapshot{SchemaVersion: 1, Revision: 0, Profiles: []Profile{}}
}

// Load reads the store without touching anything else. A missing file is an
// empty store; a symlinked, oversized or unparseable file is refused with the
// original bytes left in place.
func Load(path string) (Snapshot, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Snapshot{}, storeError("io_error", "资源配置不可读，原文件已保留")
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > maxBytes {
		return Snapshot{}, storeError("read_only", "资源配置类型或容量不受支持，原文件已保留")
	}
	file, err := os.Open(path)
	if err != nil {
		return Snapshot{}, storeError("io_error", "资源配置不可读，原文件已保留")
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return Snapshot{}, storeError("io_error", "资源配置不可读，原文件已保留")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return Snapshot{}, storeError("io_error", "资源配置不可读，原文件已保留")
	}
	if len(data) > maxBytes {
		return Snapshot{}, storeError("read_only", "资源配置超出容量，原文件已保留")
	}
	var doc struct {
		Snapshot
		Revision *uint64 `json:"revision"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if !utf8.Valid(data) || decoder.Decode(&doc) != nil || decoder.Decode(new(any)) != io.EOF || doc.Revision == nil {
		return Snapshot{}, invalidSnapshot()
	}
	doc.Snapshot.Revision = *doc.Revision
	if err := doc.Snapshot.validate(); err != nil {
		return Snapshot{}, err
	}
	return doc.Snapshot, nil
}

func invalidSnapshot() error {
	return storeError("read_only", "资源配置损坏或版本不兼容，原文件已保留")
}

func (s Snapshot) validate() error {
	if s.SchemaVersion != 1 || s.Revision > maxJSInteger || s.Profiles == nil || len(s.Profiles) > maxProfiles {
		return invalidSnapshot()
	}
	seen := make(map[string]bool, len(s.Profiles))
	for _, profile := range s.Profiles {
		if !isUUID(profile.ID) || seen[profile.ID] || profile.validate() != nil {
			return invalidSnapshot()
		}
		seen[profile.ID] = true
	}
	return nil
}

func (p Profile) validate() error {
	validNames := validText(p.Name) && validText(p.Role.Name) && validText(p.Runtime.Name) &&
		validText(p.Model.Name) && validText(p.MemoryScope)
	if !validNames || !validList(p.Role.RequiredCapabilities) || !validList(p.Role.GrantedScopes) ||
		!validList(p.Runtime.Capabilities) || !validList(p.Model.Capabilities) ||
		p.Runtime.MaxConcurrency < 1 || p.Runtime.MaxConcurrency > 1024 {
		return storeError("invalid_input", "请检查名称、声明、范围和并发上限；不能包含已知凭据格式")
	}
	if !p.compatible() {
		return storeError("incompatible", "角色声明与运行时、模型或记忆范围不相容")
	}
	return nil
}

func (p Profile) compatible() bool {
	for _, capability := range p.Role.RequiredCapabilities {
		if !slices.Contains(p.Runtime.Capabilities, capability) || !slices.Contains(p.Model.Capabilities, capability) {
			return false
		}
	}
	return slices.Contains(p.Role.GrantedScopes, p.MemoryScope)
}

func validText(text string) bool {
	return text != "" && len(text) <= maxTextBytes && strings.TrimSpace(text) == text &&
		!strings.ContainsFunc(text, unicode.IsControl) && !prompts.KnownPrivate(text)
}

func validList(items []string) bool {
	if items == nil || len(items) > maxItems {
		return false
	}
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		if !validText(item) || seen[item] {
			return false
		}
		seen[item] = true
	}
	return true
}

func isUUID(text string) bool {
	switch {
	case len(text) == 38 && text[0] == '{' && text[37] == '}':
		text = text[1:37]
	case len(text) == 45 && strings.HasPrefix(text, "urn:uuid:"):
		text = text[9:]
	}
	if len(text) == 36 {
		if text[8] != '-' || text[13] != '-' || text[18] != '-' || text[23] != '-' {
			return false
		}
		text = strings.ReplaceAll(text, "-", "")
	}
	var decoded [16]byte
	if len(text) != hex.EncodedLen(len(decoded)) {
		return false
	}
	_, err := hex.Decode(decoded[:], []byte(text))
	return err == nil
}
