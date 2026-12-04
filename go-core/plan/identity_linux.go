//go:build linux

package plan

import (
	"os"
	"syscall"
)

// Linux supplies device and inode through stat, so this build can verify a
// capture source instead of refusing it. That is the difference from
// identity_other.go, which covers the platforms that cannot.
func deviceOf(info os.FileInfo, _ string) uint64 {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(stat.Dev)
	}
	return 0
}

func inodeOf(info os.FileInfo, _ string) uint64 {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(stat.Ino)
	}
	return 0
}

// createdAt reports zero on Linux: stat exposes no birth time there, and mtime
// cannot stand in — an append is exactly what moves it, while the hook ingests
// before the transcript grows. A zero here does not weaken the identity check:
// device and inode still separate two files, and verifiable() only depends on
// them.
func createdAt(os.FileInfo, string) (int64, uint32) { return 0, 0 }

// SourceIdentityAvailable reports whether this build can read the device and
// inode a capture source identity needs.
func SourceIdentityAvailable() bool { return true }
