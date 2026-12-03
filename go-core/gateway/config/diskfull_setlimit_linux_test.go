//go:build linux

package config

import "golang.org/x/sys/unix"

// setFileSizeLimit caps how many bytes any file this process writes may reach.
// Same mechanism as the Darwin file; the syscall package spells the limit
// constant and the error differently here, so the two live apart.
func setFileSizeLimit(limit int64) error {
	return unix.Setrlimit(unix.RLIMIT_FSIZE, &unix.Rlimit{Cur: uint64(limit), Max: uint64(limit)})
}

// fileTooLargeErrText is the text a write past the cap produces on Linux.
func fileTooLargeErrText() string {
	return "file too large"
}
