//go:build linux

package config

import (
	"golang.org/x/sys/unix"
	"os/signal"
)

// setFileSizeLimit caps how many bytes any file this process writes may reach.
// Same mechanism as the Darwin file; the syscall package spells the limit
// constant differently here, so the two live apart.
func setFileSizeLimit(limit int64) error {
	return unix.Setrlimit(unix.RLIMIT_FSIZE, &unix.Rlimit{Cur: uint64(limit), Max: uint64(limit)})
}

// ignoreFileSizeSignal turns the over-limit signal into a plain write error,
// which is what makes the child able to report instead of dying.
func ignoreFileSizeSignal() {
	signal.Ignore(unix.SIGXFSZ)
}

// fileTooLargeErrText is derived from the errno, not hardcoded: the wording is
// platform-provided, and a literal chosen on macOS would assert against the
// wrong string here.
func fileTooLargeErrText() string {
	return unix.EFBIG.Error()
}
