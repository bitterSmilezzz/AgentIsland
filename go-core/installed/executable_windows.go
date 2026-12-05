//go:build windows

package installed

import (
	"os"
	"path/filepath"
	"strings"
)

// launchableExtensions mirrors the suffixes Windows treats as programs by default.
// PATHEXT is user-configurable, so this is the built-in set rather than a read of
// the environment: the check exists to decide whether a name resolves to a
// program, not to mirror one machine's shell configuration.
var launchableExtensions = []string{".exe", ".com", ".bat", ".cmd", ".ps1"}

// candidateNames lists the file names Windows would try for one command name.
//
// This is the half that was missing: ScanCLIs used to Stat the bare name, so on
// Windows it looked for a file called `codex` while the one on disk is
// `codex.exe` — every installed CLI read as absent, and no test caught it because
// none exercised ScanCLIs on this platform.
func candidateNames(name string) []string {
	if filepath.Ext(name) != "" {
		return []string{name}
	}
	names := make([]string, 0, len(launchableExtensions))
	for _, ext := range launchableExtensions {
		names = append(names, name+ext)
	}
	return names
}

// executableInPath reports whether this file is a program Windows can launch.
//
// The execute bit does not exist here: os.FileMode carries only the read-only
// attribute, so `Mode()&0o111` is always clear and every installed CLI would look
// absent. The platform's own rule is the extension.
func executableInPath(info os.FileInfo, name string) bool {
	if info.IsDir() {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	for _, want := range launchableExtensions {
		if ext == want {
			return true
		}
	}
	return false
}
