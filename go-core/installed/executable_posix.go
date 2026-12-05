//go:build !windows

package installed

import "os"

// executableInPath reports whether this file is a program the shell would run.
//
// POSIX answers with the execute bit. Windows cannot: os.FileMode there carries
// only the read-only attribute, so the bit is always clear and every installed
// CLI would look absent. That platform answers with its own rule in
// executable_windows.go.
func executableInPath(info os.FileInfo, name string) bool {
	return info.Mode()&0o111 != 0
}

// candidateNames is the list of file names to try for one command name. On POSIX
// a command is the file itself, so there is exactly one candidate.
func candidateNames(name string) []string {
	return []string{name}
}
