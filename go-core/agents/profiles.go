package agents

// AgentProfile mirrors the identity subset of the Rust AgentProfile that process
// matching, rule validation and the engine snapshots need.

type AgentProfile struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Glyph        string   `json:"glyph"`
	Emoji        string   `json:"emoji"`
	Category     string   `json:"category"`
	BundleIDs    []string `json:"bundle_ids"`
	ProcessNames []string `json:"process_names"`
	CmdlineHints []string `json:"cmdline_hints"`
	PathContains []string `json:"path_contains"`
	PathExcludes []string `json:"path_excludes"`
	CPUFloor     *float64 `json:"cpu_floor"`
}

var builtinProfiles = []AgentProfile{
	{
		ID: "dim", Name: "DimAgent", Glyph: "", Emoji: "✨",
		Category:     "assistant",
		BundleIDs:    []string{"com.dimcode.app"},
		ProcessNames: []string{"DimAgent", "DimRemote", "dim"},
		CmdlineHints: []string{},
		PathContains: []string{},
		PathExcludes: []string{},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "zcode", Name: "ZCode", Glyph: "", Emoji: "⚡",
		Category:     "assistant",
		BundleIDs:    []string{"dev.zcode.app"},
		ProcessNames: []string{"ZCode", "zcode"},
		CmdlineHints: []string{},
		PathContains: []string{},
		PathExcludes: []string{},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "claude", Name: "Claude", Glyph: "", Emoji: "🧠",
		Category:     "assistant",
		BundleIDs:    []string{"com.anthropic.claudefordesktop", "com.anthropic.claudecode"},
		ProcessNames: []string{"claude"},
		CmdlineHints: []string{"claude", "@anthropic-ai/claude-code/cli.js"},
		PathContains: []string{},
		PathExcludes: []string{},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "codex", Name: "ChatGPT / Codex", Glyph: "", Emoji: "🤖",
		Category:     "assistant",
		BundleIDs:    []string{"com.openai.codex"},
		ProcessNames: []string{"codex", "ChatGPT"},
		CmdlineHints: []string{"codex"},
		PathContains: []string{},
		PathExcludes: []string{},
		CPUFloor:     nil,
	},
	{
		ID: "cursor", Name: "Cursor", Glyph: "", Emoji: "💻",
		Category:     "codeEditor",
		BundleIDs:    []string{"com.todesktop.230113mital1efw", "com.cursor.cursor"},
		ProcessNames: []string{"Cursor"},
		CmdlineHints: []string{},
		PathContains: []string{},
		PathExcludes: []string{},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "vscode", Name: "VS Code", Glyph: "", Emoji: "⌨️",
		Category:     "codeEditor",
		BundleIDs:    []string{"com.microsoft.VSCode"},
		ProcessNames: []string{"Code"},
		CmdlineHints: []string{},
		PathContains: []string{},
		PathExcludes: []string{},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "cline", Name: "Cline", Glyph: "", Emoji: "🔗",
		Category:     "assistant",
		BundleIDs:    []string{},
		ProcessNames: []string{},
		CmdlineHints: []string{},
		PathContains: []string{},
		PathExcludes: []string{},
		CPUFloor:     nil,
	},
	{
		ID: "roo-code", Name: "Roo Code", Glyph: "", Emoji: "🦘",
		Category:     "assistant",
		BundleIDs:    []string{},
		ProcessNames: []string{},
		CmdlineHints: []string{},
		PathContains: []string{},
		PathExcludes: []string{},
		CPUFloor:     nil,
	},
	{
		ID: "opencode", Name: "OpenCode", Glyph: "", Emoji: "📂",
		Category:     "assistant",
		BundleIDs:    []string{"ai.opencode.desktop"},
		ProcessNames: []string{"opencode"},
		CmdlineHints: []string{},
		PathContains: []string{},
		PathExcludes: []string{},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "minimaxcode", Name: "MiniMax Code", Glyph: "", Emoji: "🤖",
		Category:     "assistant",
		BundleIDs:    []string{"com.minimax.agent.cn"},
		ProcessNames: []string{"MiniMax Code", "mcode", "minimax-code"},
		CmdlineHints: []string{"mcode", "@minimax-ai/code/cli.js", "minimax-code/dist/cli"},
		PathContains: []string{},
		PathExcludes: []string{"frameworks", "helper"},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "mimocode", Name: "Xiaomi MiMo", Glyph: "", Emoji: "📡",
		Category:     "assistant",
		BundleIDs:    []string{"com.xiaomi.mimo.desktop"},
		ProcessNames: []string{"Xiaomi MiMo", "mimocode"},
		CmdlineHints: []string{},
		PathContains: []string{},
		PathExcludes: []string{"frameworks", "helper"},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "goose", Name: "Goose", Glyph: "", Emoji: "🪿",
		Category:     "assistant",
		BundleIDs:    []string{},
		ProcessNames: []string{"goose"},
		CmdlineHints: []string{},
		PathContains: []string{},
		PathExcludes: []string{},
		CPUFloor:     nil,
	},
	{
		ID: "aider", Name: "Aider", Glyph: "", Emoji: "🛠️",
		Category:     "assistant",
		BundleIDs:    []string{},
		ProcessNames: []string{"aider"},
		CmdlineHints: []string{},
		PathContains: []string{},
		PathExcludes: []string{},
		CPUFloor:     nil,
	},
	{
		ID: "windsurf", Name: "Windsurf", Glyph: "", Emoji: "🏄",
		Category:     "codeEditor",
		BundleIDs:    []string{"com.exafunction.windsurf"},
		ProcessNames: []string{"Windsurf"},
		CmdlineHints: []string{},
		PathContains: []string{},
		PathExcludes: []string{},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "trae", Name: "Trae CN", Glyph: "", Emoji: "🛳️",
		Category:     "codeEditor",
		BundleIDs:    []string{"cn.trae.app"},
		ProcessNames: []string{"Trae CN", "Electron"},
		CmdlineHints: []string{},
		PathContains: []string{"/trae cn.app/", "/trae cn.exe", "\\trae cn.exe"},
		PathExcludes: []string{},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "traework", Name: "TraeWork", Glyph: "", Emoji: "🛳️",
		Category:     "assistant",
		BundleIDs:    []string{"cn.trae.solo.app"},
		ProcessNames: []string{"TRAE SOLO CN", "Electron"},
		CmdlineHints: []string{},
		PathContains: []string{"/trae solo cn.app/"},
		PathExcludes: []string{},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "doubaowork", Name: "豆包工作", Glyph: "", Emoji: "🫘",
		Category:     "assistant",
		BundleIDs:    []string{"com.work.pc.doubao"},
		ProcessNames: []string{"DoubaoWork"},
		CmdlineHints: []string{},
		PathContains: []string{"/doubaowork.app/contents/macos/"},
		PathExcludes: []string{},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "qoder", Name: "Qoder", Glyph: "", Emoji: "🖥️",
		Category:     "assistant",
		BundleIDs:    []string{"com.qoder.app"},
		ProcessNames: []string{"qoder"},
		CmdlineHints: []string{},
		PathContains: []string{"/applications/qoder.app"},
		PathExcludes: []string{},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "copilot", Name: "ima.copilot", Glyph: "", Emoji: "🧑‍✈️",
		Category:     "assistant",
		BundleIDs:    []string{"com.tencent.imamac"},
		ProcessNames: []string{"ima.copilot", "Copilot"},
		CmdlineHints: []string{},
		PathContains: []string{},
		PathExcludes: []string{},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "workbuddy", Name: "WorkBuddy", Glyph: "", Emoji: "💼",
		Category:     "assistant",
		BundleIDs:    []string{"com.tencent.workbuddy.mac"},
		ProcessNames: []string{"WorkBuddy", "workbuddy", "Electron"},
		CmdlineHints: []string{},
		PathContains: []string{"/applications/workbuddy.app", ".workbuddy/"},
		PathExcludes: []string{},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "workbuddy-ai", Name: "WorkBuddy AI", Glyph: "", Emoji: "💼",
		Category:     "assistant",
		BundleIDs:    []string{"com.workbuddy.workbuddy-ai"},
		ProcessNames: []string{"Electron", "workbuddy"},
		CmdlineHints: []string{},
		PathContains: []string{"workbuddy ai.app", ".workbuddy-ai"},
		PathExcludes: []string{},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "antigravity", Name: "Antigravity", Glyph: "", Emoji: "⚛️",
		Category:     "codeEditor",
		BundleIDs:    []string{"com.google.antigravity", "com.yuzhiqiang.antigravity.studio"},
		ProcessNames: []string{"Antigravity", "Electron"},
		CmdlineHints: []string{},
		PathContains: []string{"antigravity"},
		PathExcludes: []string{"frameworks", "helper", "language_server"},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "hermes", Name: "Hermes Agent", Glyph: "", Emoji: "🪄",
		Category:     "assistant",
		BundleIDs:    []string{},
		ProcessNames: []string{"hermes-agent", "hermes"},
		CmdlineHints: []string{},
		PathContains: []string{},
		PathExcludes: []string{},
		CPUFloor:     nil,
	},
	{
		ID: "continue", Name: "Continue", Glyph: "", Emoji: "▶️",
		Category:     "codeEditor",
		BundleIDs:    []string{"com.continue.continue"},
		ProcessNames: []string{"Continue", "continue", "continue-core"},
		CmdlineHints: []string{},
		PathContains: []string{},
		PathExcludes: []string{},
		CPUFloor:     floatPtr(20.0),
	},
	{
		ID: "dsh", Name: "DeepSeek Harness", Glyph: "", Emoji: "⚡️",
		Category:     "assistant",
		BundleIDs:    []string{},
		ProcessNames: []string{"dsh"},
		CmdlineHints: []string{},
		PathContains: []string{"deepseek-harness"},
		PathExcludes: []string{".codegraph"},
		CPUFloor:     nil,
	},
	{
		ID: "openviking", Name: "OpenViking", Glyph: "", Emoji: "📦",
		Category:     "assistant",
		BundleIDs:    []string{},
		ProcessNames: []string{"openviking", "openviking-server", "ov", "vikingbot"},
		CmdlineHints: []string{},
		PathContains: []string{"openviking"},
		PathExcludes: []string{},
		CPUFloor:     nil,
	},
}

func floatPtr(value float64) *float64 { return &value }

// BuiltinProfiles returns a copy so callers cannot reorder or mutate the registry.
func BuiltinProfiles() []AgentProfile {
	out := make([]AgentProfile, len(builtinProfiles))
	copy(out, builtinProfiles)
	return out
}

// KnownTool reports a profile that ships a desktop bundle, matching the Rust
// rule-validation check.
func KnownTool(id string) bool {
	for _, profile := range builtinProfiles {
		if profile.ID == id && len(profile.BundleIDs) > 0 {
			return true
		}
	}
	return false
}
