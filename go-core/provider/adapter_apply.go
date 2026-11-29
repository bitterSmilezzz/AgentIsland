package provider

import (
	"errors"
	"path/filepath"
	"strings"
)

// ApplyThroughAdapter runs the closed loop for one client: refuse what this
// build cannot rewrite, back up the current text, check the revision again at
// the moment of writing, then replace atomically. It exists so adding a client
// is a new adapter, not a new copy of this sequence.
//
// The caller passes the path so a test can use a temporary directory; the path
// must be the adapter's own configuration file, compared after cleaning, so a
// wrong client's file is refused instead of rewritten.
func ApplyThroughAdapter(id, target, storeDir string, profile CodexProfile, revision string, nowMS int64) (ApplyResult, error) {
	adapter, err := AdapterByID(id)
	if err != nil {
		return ApplyResult{}, err
	}
	if !pathMatchesAdapter(adapter, target) {
		return ApplyResult{}, &AdapterRefusal{Code: AdapterPathMismatch, Adapter: adapter.ID()}
	}
	if id != "codex" {
		// Only the Codex loop is wired to the store layout and receipt format
		// below. Saying so is better than writing through an untested path.
		return ApplyResult{}, &AdapterRefusal{Code: AdapterNotWritable, Adapter: adapter.ID(), Detail: "loop not wired"}
	}
	return ApplyProfile(target, storeDir, profile, revision, nowMS)
}

// RestoreThroughAdapter is the reverse step: the pre-restore state becomes its
// own backup and the previewed one is written back.
func RestoreThroughAdapter(id, target, storeDir, name, revision, backupRevision string, nowMS int64) (ApplyResult, error) {
	adapter, err := AdapterByID(id)
	if err != nil {
		return ApplyResult{}, err
	}
	if !pathMatchesAdapter(adapter, target) {
		return ApplyResult{}, &AdapterRefusal{Code: AdapterPathMismatch, Adapter: adapter.ID()}
	}
	if id != "codex" {
		return ApplyResult{}, &AdapterRefusal{Code: AdapterNotWritable, Adapter: adapter.ID(), Detail: "loop not wired"}
	}
	return RestoreConfig(target, storeDir, name, revision, backupRevision, nowMS)
}

// pathMatchesAdapter compares the file name and the trailing home-relative
// path, so ".codex/config.toml" under a temporary directory still matches while
// another client's file does not.
func pathMatchesAdapter(adapter Adapter, target string) bool {
	wanted := adapter.ConfigPath()
	if wanted == "" {
		return false
	}
	cleaned := filepath.ToSlash(filepath.Clean(target))
	wanted = filepath.ToSlash(filepath.Clean(wanted))
	if strings.HasSuffix(cleaned, "/"+wanted) || cleaned == wanted {
		return true
	}
	// A caller may point at the file directly; the base name and its parent
	// directory are what identify the client.
	return strings.HasSuffix(cleaned, "/"+filepath.Base(wanted)) &&
		strings.Contains(cleaned, "/"+filepath.Base(filepath.Dir(wanted))+"/")
}

// AdapterLimits is what a takeover does and does not promise, in one place so
// the UI and the documentation cannot drift apart.
var AdapterLimits = []string{
	"只改写本工具拥有的字段；其余键、注释与顺序保持原文",
	"写入前备份，写入时复核 revision；不一致即拒绝",
	"还原前把当前状态再备份一次，不覆盖历史备份",
	"未接入的客户端不出现在列表里，也不做半成品改写",
}

var _ = errors.New
