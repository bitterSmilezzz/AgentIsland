//go:build windows

package plan

import (
	"os"
	"path/filepath"
	"strings"
)

// executableExtensions mirrors the suffixes Windows treats as launchable.
// PATHEXT is user-configurable, so this is the built-in default set rather
// than a read of the environment: the check exists to reject a path that is
// not a program at all, not to mirror one machine's shell configuration.
var executableExtensions = []string{".exe", ".com", ".bat", ".cmd", ".ps1"}

// binaryIsExecutable cannot use permission bits on Windows: os.FileMode there
// carries only 0444 or 0666, never 0111, so `Mode()&0o111 != 0` is always
// false and every configuration plan would report an invalid hook command.
// The platform's actual notion of executable is the file extension, checked
// by hookBinaryHasExecutableExtension on the caller's path.
func binaryIsExecutable(info os.FileInfo) bool {
	return info.Mode().IsRegular()
}

// hookBinaryHasExecutableExtension reports whether path ends in a suffix
// Windows can launch.
func hookBinaryHasExecutableExtension(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	for _, want := range executableExtensions {
		if ext == want {
			return true
		}
	}
	return false
}

// fileModeIsPrivate and dirModeIsPrivate have no Windows equivalent: the mode
// is 0444 (read-only attribute set) or 0666 (clear), and 0666 always contains
// both 0o022 and 0o077, so the POSIX checks would refuse every writable file
// and directory. Windows expresses this through ACLs, and no ACL check covers
// the settings file yet — that gap is recorded in GW-11 rather than pretended
// away here. Returning true keeps the store usable; it does not assert privacy.
func fileModeIsPrivate(os.FileInfo) bool {
	return true
}

func dirModeIsPrivate(os.FileInfo) bool {
	return true
}
