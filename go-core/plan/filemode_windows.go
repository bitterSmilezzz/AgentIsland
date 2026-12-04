//go:build windows

package plan

import (
	"os"
)

// hookBinaryHasExecutableExtension refuses every path on Windows for now.
//
// The hook is invoked as one argv0 plus a flag, so whether a given suffix
// works depends on which shell runs that command (cmd.exe does not honour the
// single quotes the POSIX form emits; PowerShell and Git Bash differ again).
// That shell has not been established from Claude Code's own Windows behaviour
// yet, so no suffix list can be asserted without guessing. The POSIX form of
// this check used the execute bit; the Windows equivalent would be a combination
// of suffix and quoting that this repository cannot currently justify.
//
// Refusing here is the honest outcome: the platform support is a recorded gap
// (GW-11), not a claim. Writing a command that cannot run would be worse than
// reporting that Windows plan capture is unavailable.
func hookBinaryHasExecutableExtension(string) bool {
	return false
}

// binaryIsExecutable cannot use permission bits on Windows: os.FileMode there
// carries only 0444 or 0666, never 0111, so `Mode()&0o111 != 0` is always
// false and every configuration plan would report an invalid hook command.
// The platform's actual notion of executable is the file extension, checked
// by hookBinaryHasExecutableExtension, which currently refuses every path.
func binaryIsExecutable(info os.FileInfo) bool {
	return info.Mode().IsRegular()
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
