package agents

import (
	"path/filepath"
	"strings"
)

// Profile is the subset of the builtin agent registry that navigation needs.
// Only the server-owned table decides which desktop app a source opens; nothing
// here comes from the webview.
type Profile struct {
	ID      string
	Name    string
	Bundles []string
}

// Builtin mirrors registry::builtin for the fields navigation depends on.
func Builtin() []Profile {
	return []Profile{
		{ID: "dim", Name: "DimAgent", Bundles: []string{"com.dimcode.app"}},
		{ID: "zcode", Name: "ZCode", Bundles: []string{"dev.zcode.app"}},
		{ID: "claude", Name: "Claude", Bundles: []string{"com.anthropic.claudefordesktop", "com.anthropic.claudecode"}},
		{ID: "codex", Name: "ChatGPT / Codex", Bundles: []string{"com.openai.codex"}},
		{ID: "cursor", Name: "Cursor", Bundles: []string{"com.todesktop.230113mital1efw", "com.cursor.cursor"}},
		{ID: "vscode", Name: "VS Code", Bundles: []string{"com.microsoft.VSCode"}},
		{ID: "cline", Name: "Cline", Bundles: nil},
		{ID: "roo-code", Name: "Roo Code", Bundles: nil},
		{ID: "opencode", Name: "OpenCode", Bundles: []string{"ai.opencode.desktop"}},
		{ID: "minimaxcode", Name: "MiniMax Code", Bundles: []string{"com.minimax.agent.cn"}},
		{ID: "mimocode", Name: "Xiaomi MiMo", Bundles: []string{"com.xiaomi.mimo.desktop"}},
		{ID: "goose", Name: "Goose", Bundles: nil},
		{ID: "aider", Name: "Aider", Bundles: nil},
		{ID: "windsurf", Name: "Windsurf", Bundles: []string{"com.exafunction.windsurf"}},
		{ID: "trae", Name: "Trae CN", Bundles: []string{"cn.trae.app"}},
		{ID: "traework", Name: "TraeWork", Bundles: []string{"cn.trae.solo.app"}},
		{ID: "doubaowork", Name: "豆包工作", Bundles: []string{"com.work.pc.doubao"}},
		{ID: "qoder", Name: "Qoder", Bundles: []string{"com.qoder.app"}},
		{ID: "copilot", Name: "ima.copilot", Bundles: []string{"com.tencent.imamac"}},
		{ID: "workbuddy", Name: "WorkBuddy", Bundles: []string{"com.tencent.workbuddy.mac"}},
		{ID: "workbuddy-ai", Name: "WorkBuddy AI", Bundles: []string{"com.workbuddy.workbuddy-ai"}},
		{ID: "antigravity", Name: "Antigravity", Bundles: []string{"com.google.antigravity", "com.yuzhiqiang.antigravity.studio"}},
		{ID: "hermes", Name: "Hermes Agent", Bundles: nil},
		{ID: "continue", Name: "Continue", Bundles: []string{"com.continue.continue"}},
		{ID: "dsh", Name: "DeepSeek Harness", Bundles: nil},
		{ID: "openviking", Name: "OpenViking", Bundles: nil},
	}
}

// Find returns the profile with this id, matching registry::builtin lookups.
func Find(id string) (Profile, bool) {
	for _, profile := range Builtin() {
		if profile.ID == id {
			return profile, true
		}
	}
	return Profile{}, false
}

// Target is one desktop jump entry: the app to open and, when the source is
// known exactly, the URL that selects that session.
type Target struct {
	AgentID      string  `json:"agentId"`
	ExactSession bool    `json:"exactSession"`
	Label        string  `json:"label"`
	Hint         string  `json:"hint"`
	BundleID     *string `json:"bundleId"`
	URL          *string `json:"url"`
}

// Resolve mirrors session_navigation::resolve: a CLI-only profile has no
// desktop app, and only Codex can point at one exact session.
func Resolve(profile Profile, sourcePath *string) *Target {
	if len(profile.Bundles) == 0 {
		return nil
	}
	var session *string
	if profile.ID == "codex" && sourcePath != nil {
		if identifier, ok := codexRollout(*sourcePath); ok {
			session = &identifier
		}
	}
	exact := session != nil
	label := "打开工具"
	hint := "此工具暂不支持定位会话，只打开应用"
	if exact {
		label = "打开会话"
		hint = "定位到这条状态对应的会话"
	}
	bundle := profile.Bundles[0]
	var url *string
	if session != nil {
		value := "codex://threads/" + *session
		url = &value
	}
	return &Target{
		AgentID: profile.ID, ExactSession: exact, Label: label, Hint: hint,
		BundleID: &bundle, URL: url,
	}
}

// StoredTarget mirrors task_sources::stored_target: a source with no known
// profile or no desktop app reports why it cannot open.
func StoredTarget(agentID string, threadID *string) (*Target, error) {
	profile, ok := Find(agentID)
	if !ok {
		return nil, errorf("来源工具不受支持")
	}
	var path *string
	if profile.ID == "codex" && threadID != nil {
		if !validUUID(*threadID) {
			return nil, errorf("来源会话标识损坏")
		}
		value := "rollout-" + strings.ToLower(*threadID) + ".jsonl"
		path = &value
	}
	target := Resolve(profile, path)
	if target == nil {
		if profile.ID == "codex" && path != nil {
			return nil, errorf("来源工具不支持跳转")
		}
		return nil, errorf("来源工具没有桌面跳转入口")
	}
	return target, nil
}

// codexRollout accepts only a rollout JSONL stem that ends with a canonical UUID.
func codexRollout(path string) (string, bool) {
	// filepath.Base, not a literal '/': a rollout path arrives from a directory
	// walk, so it carries the host separator. Splitting on '/' only left the whole
	// Windows path in name, HasPrefix("rollout-") then failed, and every Codex
	// session was counted as invalid instead of navigable.
	name := filepath.Base(path)
	if !strings.HasSuffix(name, ".jsonl") {
		return "", false
	}
	stem := strings.TrimSuffix(name, ".jsonl")
	if !strings.HasPrefix(stem, "rollout-") || len(stem) < 36 {
		return "", false
	}
	identifier := stem[len(stem)-36:]
	if !validUUID(identifier) {
		return "", false
	}
	return strings.ToLower(identifier), true
}

func validUUID(id string) bool {
	if len(id) != 36 {
		return false
	}
	digits := 0
	for i := 0; i < len(id); i++ {
		c := id[i]
		if c == '-' {
			if i != 8 && i != 13 && i != 18 && i != 23 {
				return false
			}
			continue
		}
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
		digits++
	}
	return digits == 32
}

type targetError string

func (e targetError) Error() string { return string(e) }

func errorf(message string) error { return targetError(message) }
