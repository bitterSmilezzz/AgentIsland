//go:build linux

package plan

import (
	"os"
	"syscall"
)

// Linux supplies device and inode through stat, so this build can verify a
// capture source instead of refusing it. That is the difference from
// identity_other.go, which covers the platforms that cannot.
//
// All fields come from one stat of the same entry.
func platformIdentity(info os.FileInfo, path string) (fileIdentity, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileIdentity{}, false
	}
	// createdAt stays zero: Linux stat exposes no birth time, and mtime cannot
	// stand in — an append is exactly what moves it, while the hook ingests before
	// the transcript grows. Device and inode still separate two files, and
	// verifiable() depends only on them.
	return fileIdentity{device: uint64(stat.Dev), inode: uint64(stat.Ino)}, true
}

// SourceIdentityAvailable reports whether this build can read the device and
// inode a capture source identity needs.
func SourceIdentityAvailable() bool { return true }
