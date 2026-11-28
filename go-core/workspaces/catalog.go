package workspaces

import (
	"slices"

	"agentisland.local/core/provider"
)

// BuiltinTools mirrors the Rust registry's builtin agent list. The Go desktop
// slice has no live registry yet, so the catalog exposes the same 26 identities.
var builtinTools = []Choice{
	{ID: "dim", Name: "DimAgent", Supported: true},
	{ID: "zcode", Name: "ZCode", Supported: true},
	{ID: "claude", Name: "Claude", Supported: true},
	{ID: "codex", Name: "ChatGPT / Codex", Supported: true},
	{ID: "cursor", Name: "Cursor", Supported: true},
	{ID: "vscode", Name: "VS Code", Supported: true},
	{ID: "cline", Name: "Cline", Supported: true},
	{ID: "roo-code", Name: "Roo Code", Supported: true},
	{ID: "opencode", Name: "OpenCode", Supported: true},
	{ID: "minimaxcode", Name: "MiniMax Code", Supported: true},
	{ID: "mimocode", Name: "Xiaomi MiMo", Supported: true},
	{ID: "goose", Name: "Goose", Supported: true},
	{ID: "aider", Name: "Aider", Supported: true},
	{ID: "windsurf", Name: "Windsurf", Supported: true},
	{ID: "trae", Name: "Trae CN", Supported: true},
	{ID: "traework", Name: "TraeWork", Supported: true},
	{ID: "doubaowork", Name: "豆包工作", Supported: true},
	{ID: "qoder", Name: "Qoder", Supported: true},
	{ID: "copilot", Name: "ima.copilot", Supported: true},
	{ID: "workbuddy", Name: "WorkBuddy", Supported: true},
	{ID: "workbuddy-ai", Name: "WorkBuddy AI", Supported: true},
	{ID: "antigravity", Name: "Antigravity", Supported: true},
	{ID: "hermes", Name: "Hermes Agent", Supported: true},
	{ID: "continue", Name: "Continue", Supported: true},
	{ID: "dsh", Name: "DeepSeek Harness", Supported: true},
	{ID: "openviking", Name: "OpenViking", Supported: true},
}

// Tools returns a copy so callers cannot mutate the shared catalog.
func Tools() []Choice {
	out := make([]Choice, len(builtinTools))
	copy(out, builtinTools)
	return out
}

func BuiltinTool(id string) bool {
	for _, choice := range builtinTools {
		if choice.ID == id {
			return true
		}
	}
	return false
}

const profilesUnavailable = "档位来源暂不可用，请在模型页核对。"

// WithProfiles exposes the profile identities from a verified store read.
func (c Catalog) WithProfiles(profiles []provider.CodexProfile) Catalog {
	c.Profiles = make([]Choice, 0, len(profiles))
	for _, profile := range profiles {
		c.Profiles = append(c.Profiles, Choice{ID: profile.ID, Name: profile.Name, Supported: profile.EnsureWritableProtocol() == nil})
	}
	c.Errors = slices.DeleteFunc(c.Errors, func(value string) bool { return value == profilesUnavailable })
	return c
}

// DefaultCatalog assembles what this slice can answer. The other three
// sources are not ported yet, so the same "unavailable" notes the Rust
// command emits are reported honestly instead of pretending they are empty.
func DefaultCatalog() Catalog {
	return Catalog{
		Projects: []Choice{},
		Profiles: []Choice{},
		Layouts:  []Choice{},
		Tools:    Tools(),
		Errors: []string{
			"项目来源无法读取或超过 200 项，请在任务页核对。",
			profilesUnavailable,
			"布局来源暂不可用，请在窗口页核对。",
		},
	}
}
