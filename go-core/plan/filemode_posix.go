//go:build !windows

package plan

import "os"

// binaryIsExecutable reports whether the hook binary can actually be executed.
//
// On every non-Windows target the permission bits carry that answer, so the
// POSIX check is kept verbatim. Windows has no execute bit (see
// filemode_windows.go for what it checks instead).
func binaryIsExecutable(info os.FileInfo) bool {
	return info.Mode()&0o111 != 0
}

// hookBinaryHasExecutableExtension is a Windows-only corroboration: on POSIX
// the execute bit already says the file is runnable, and a bare name such as
// /usr/local/bin/agentisland has no suffix at all.
func hookBinaryHasExecutableExtension(string) bool {
	return true
}

// fileModeIsPrivate reports a settings file whose mode grants nothing to
// group or other. Windows cannot express this (see filemode_windows.go).
//
// The path is accepted but unused: POSIX answers from the mode alone, while
// Windows needs the path to open a handle and read the DACL.
func fileModeIsPrivate(info os.FileInfo, _ string) bool {
	return info.Mode().Perm()&0o022 == 0
}

// dirModeIsPrivate reports a directory whose mode grants nothing to group or
// other. It is a separate predicate from fileModeIsPrivate because the two
// checks quote different masks (0o022 for files, 0o077 for directories), so
// collapsing them would silently widen one of the two rules.
func dirModeIsPrivate(info os.FileInfo, _ string) bool {
	return info.Mode().Perm()&0o077 == 0
}
