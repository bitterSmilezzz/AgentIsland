package provider

import (
	"errors"
	"sort"
	"strings"

	"agentisland.local/core/capabilities"
)

// Adapter is one client's takeover contract: where its configuration lives,
// whether this build may rewrite it, and what the rewrite means.
//
// The contract is deliberately small. Every client has the same four steps —
// read the current file, render a plan, write it atomically with a backup, and
// restore the previous one — so an adapter only supplies the parts that differ.
// A client that is not implemented here is absent from the registry rather than
// present with a stub, so "listed" always means "the closed loop exists".
type Adapter interface {
	// ID is the stable identifier used in configuration and in the ledger.
	ID() string
	// DisplayName is what a person sees; it is never used as a key.
	DisplayName() string
	// ConfigPath is where the client keeps the file this adapter rewrites.
	// relative is the path fragment under the user's home directory.
	ConfigPath() string
	// Render produces the bytes to write from the current text.
	Render(current string, profile CodexProfile) (string, error)
	// Refuse reports why this build must not rewrite the client's file, if it
	// must not. An empty string means the rewrite is supported.
	Refuse(current string) string
}

// The adapter refusal codes. They are stable and name the client.
const (
	AdapterUnknown      = "unknown_adapter"
	AdapterNotWritable  = "client_not_writable"
	AdapterPathMismatch = "config_path_mismatch"
	AdapterDuplicateID  = "duplicate_adapter"
)

// AdapterRefusal is the reason an adapter operation was refused.
type AdapterRefusal struct {
	Code    string
	Adapter string
	// Detail names the field or the reason without echoing file content.
	Detail string
}

func (e *AdapterRefusal) Error() string {
	parts := []string{e.Code}
	if e.Adapter != "" {
		parts = append(parts, e.Adapter)
	}
	out := strings.Join(parts, ": ")
	if e.Detail != "" {
		out += " (" + e.Detail + ")"
	}
	return out
}

// codexAdapter is the first implementation: it exists because the closed loop
// (backup, revision check, atomic replace, restore) was already built for it.
type codexAdapter struct{}

func (codexAdapter) ID() string          { return "codex" }
func (codexAdapter) DisplayName() string { return "Codex" }
func (codexAdapter) ConfigPath() string  { return ".codex/config.toml" }

func (codexAdapter) Refuse(current string) string {
	document, err := capabilities.ParseTOML(current)
	if err != nil {
		return "配置不是有效的 TOML"
	}
	if document.Get("profile") != nil {
		return "客户端正在使用原生 profile；请先在客户端中取消该选择"
	}
	return ""
}

func (codexAdapter) Render(current string, profile CodexProfile) (string, error) {
	return PlanCodexApply(current, profile)
}

// adapters is the registry. Only clients whose loop is implemented appear here.
func adapters() []Adapter {
	return []Adapter{codexAdapter{}}
}

// AdapterByID returns the adapter for a client.
func AdapterByID(id string) (Adapter, error) {
	wanted := strings.TrimSpace(id)
	for _, adapter := range adapters() {
		if adapter.ID() == wanted {
			return adapter, nil
		}
	}
	return nil, &AdapterRefusal{Code: AdapterUnknown, Adapter: wanted}
}

// AdapterIDs lists the clients this build can take over, in a stable order so a
// UI and a test see the same list.
func AdapterIDs() []string {
	list := adapters()
	out := make([]string, 0, len(list))
	for _, adapter := range list {
		out = append(out, adapter.ID())
	}
	sort.Strings(out)
	return out
}

// ValidateAdapters fails closed when two adapters claim one id: a registry with
// duplicates cannot say which client a request means.
func ValidateAdapters() error {
	seen := map[string]bool{}
	for _, adapter := range adapters() {
		id := adapter.ID()
		if strings.TrimSpace(id) == "" {
			return &AdapterRefusal{Code: AdapterUnknown}
		}
		if seen[id] {
			return &AdapterRefusal{Code: AdapterDuplicateID, Adapter: id}
		}
		seen[id] = true
	}
	return nil
}

// ErrAdapterNotWritable reports a client this build refuses to rewrite.
var ErrAdapterNotWritable = errors.New(AdapterNotWritable)
