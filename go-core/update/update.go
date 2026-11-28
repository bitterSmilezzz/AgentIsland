// Package update is the Go port of the Rust updater command surface.
//
// The state machine is ported verbatim: install stays behind a successful
// check and restart behind a successful install, because the webview is not
// the only caller. What is NOT ported is the network updater itself — this
// build refuses to claim "no update available" for a check it never ran.
package update

import (
	"strconv"
	"strings"
)

const (
	CheckTimeoutReason = "连接更新服务超时，请稍后重试"
	// NoUpdaterReason is what this build reports for a check it cannot perform.
	// A silent "no update" would be a claim about the release channel we never asked.
	NoUpdaterReason = "更新服务未接入本构建，无法检查更新"
)

type SemVer struct {
	Major uint64
	Minor uint64
	Patch uint64
}

func ParseSemver(text string) (SemVer, bool) {
	trimmed := strings.TrimSpace(text)
	trimmed = strings.TrimPrefix(trimmed, "v")
	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 {
		return SemVer{}, false
	}
	var out SemVer
	values := []*uint64{&out.Major, &out.Minor, &out.Patch}
	for i, part := range parts {
		value, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return SemVer{}, false
		}
		*values[i] = value
	}
	return out, true
}

func (v SemVer) less(other SemVer) bool {
	if v.Major != other.Major {
		return v.Major < other.Major
	}
	if v.Minor != other.Minor {
		return v.Minor < other.Minor
	}
	return v.Patch < other.Patch
}

func (v SemVer) equal(other SemVer) bool {
	return v.Major == other.Major && v.Minor == other.Minor && v.Patch == other.Patch
}

// ShouldPromptUpdate answers whether a found update must be offered.
func ShouldPromptUpdate(target, current string, skipped *string) bool {
	targetVersion, ok := ParseSemver(target)
	if !ok {
		return false
	}
	currentVersion, ok := ParseSemver(current)
	if !ok {
		return false
	}
	if !currentVersion.less(targetVersion) {
		return false
	}
	if skipped != nil {
		if skippedVersion, ok := ParseSemver(*skipped); ok && skippedVersion.equal(targetVersion) {
			return false
		}
	}
	return true
}

// CanSkipVersion only allows skipping something newer than the running build.
func CanSkipVersion(target, current string) bool {
	targetVersion, ok := ParseSemver(target)
	if !ok {
		return false
	}
	currentVersion, ok := ParseSemver(current)
	if !ok {
		return false
	}
	return currentVersion.less(targetVersion)
}

func IsSkippedVersion(target, current string, skipped *string) bool {
	if !CanSkipVersion(target, current) || skipped == nil {
		return false
	}
	targetVersion, ok := ParseSemver(target)
	if !ok {
		return false
	}
	skippedVersion, ok := ParseSemver(*skipped)
	return ok && skippedVersion.equal(targetVersion)
}

// UpdaterReason collapses a plugin error into one actionable sentence without
// leaking download URLs or local paths into the UI.
func UpdaterReason(raw string) string {
	lower := strings.ToLower(raw)
	switch {
	case strings.Contains(lower, "signature") || strings.Contains(lower, "verify") || strings.Contains(lower, "minisign"):
		return "更新包签名校验失败，已拒绝安装"
	case strings.Contains(lower, "timed out") || strings.Contains(lower, "timeout"):
		return CheckTimeoutReason
	case strings.Contains(lower, "404") || strings.Contains(lower, "not found"):
		return "更新清单不存在（可能尚未发布）"
	case strings.Contains(lower, "network") || strings.Contains(lower, "connect") ||
		strings.Contains(lower, "dns") || strings.Contains(lower, "tls"):
		return "网络不可用，无法连接更新服务"
	default:
		return "更新失败，请稍后重试"
	}
}
